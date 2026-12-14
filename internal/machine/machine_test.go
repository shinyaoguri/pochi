package machine

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/shinyaoguri/pochi/internal/config"
)

func sample() Machine {
	return Machine{
		ID:         "mac-mini-1",
		Org:        "mylab",
		AppID:      123456,
		AppSlug:    "pochi-mylab-mac-mini-1",
		ConfigRepo: Repo{Owner: "mylab", Name: "pochi-config-mac-mini-1", Branch: "main"},
	}
}

func TestSaveAndLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "machine.json")
	want := sample()
	if err := Save(path, want); err != nil {
		t.Fatal(err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("読み直した値が違う:\n got: %+v\nwant: %+v", got, want)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o644 {
		t.Errorf("権限が %04o", info.Mode().Perm())
	}
	// 一時ファイルを残さない
	entries, _ := os.ReadDir(filepath.Dir(path))
	if len(entries) != 1 {
		t.Errorf("置き場に余分なファイルがある: %v", entries)
	}

	// 置き換えられる (slug の無い形も読める)
	want.AppSlug, want.ConfigRepo.Branch = "", "release/config"
	if err := Save(path, want); err != nil {
		t.Fatal(err)
	}
	if got, err = Load(path); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("置き換えたあと: %+v, %v", got, err)
	}
}

// ディスク上の形を固定する。秘密になりうる項目 (鍵・トークン・インストール ID) を足さないこと。
func TestFileFormat(t *testing.T) {
	path := filepath.Join(t.TempDir(), "machine.json")
	if err := Save(path, sample()); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := `{
  "version": 1,
  "id": "mac-mini-1",
  "org": "mylab",
  "app": {
    "id": 123456,
    "slug": "pochi-mylab-mac-mini-1"
  },
  "config_repo": {
    "owner": "mylab",
    "repo": "pochi-config-mac-mini-1",
    "branch": "main"
  }
}
`
	if string(data) != want {
		t.Errorf("書式が変わった:\n%s", data)
	}
	if problems := config.ScanSecrets("machine.json", data); problems != nil {
		t.Errorf("秘密情報の検査に掛かった: %v", problems)
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(data, &top); err != nil {
		t.Fatal(err)
	}
	var keys []string
	for key := range top {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	if !reflect.DeepEqual(keys, []string{"app", "config_repo", "id", "org", "version"}) {
		t.Errorf("最上位のキーが変わった: %v", keys)
	}
}

// LAN からの閲覧の設定は往復で変わらない。公開していないときはキーを書かない
// (TestFileFormat。知らないキーを誤りにする、前の版の pochi でも読めるようにするため)。
func TestLANPort(t *testing.T) {
	path := filepath.Join(t.TempDir(), "machine.json")
	want := sample()
	want.LANPort = 27625
	if err := Save(path, want); err != nil {
		t.Fatal(err)
	}
	if got, err := Load(path); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("読み直した値 = %+v, %v", got, err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "\"lan\": {\n    \"port\": 27625\n  }") {
		t.Errorf("書式が変わった:\n%s", data)
	}
	for _, port := range []int{-1, 80, 1023, 65536} {
		m := sample()
		m.LANPort = port
		if err := Save(path, m); err == nil {
			t.Errorf("ポート %d を書いた", port)
		}
	}
}

func TestLoadNotInitialized(t *testing.T) {
	_, err := Load(filepath.Join(t.TempDir(), "machine.json"))
	if !errors.Is(err, ErrNotInitialized) {
		t.Errorf("ErrNotInitialized にならない: %v", err)
	}
}

func TestLoadRejects(t *testing.T) {
	valid := `{"version":1,"id":"mac-mini-1","org":"mylab","app":{"id":1},"config_repo":{"owner":"mylab","repo":"r","branch":"main"}}`
	tests := map[string]struct{ body, want string }{
		"JSON でない":          {"version: 1\n", "解釈できない"},
		"知らない版":             {strings.Replace(valid, `"version":1`, `"version":2`, 1), "版 2"},
		"版が無い":              {strings.Replace(valid, `"version":1,`, ``, 1), "版 0"},
		"知らないキー":            {strings.Replace(valid, `"org"`, `"installation_id":5,"org"`, 1), "installation_id"},
		"秘密鍵を入れようとした":       {strings.Replace(valid, `"id":1`, `"id":1,"private_key":"x"`, 1), "private_key"},
		"余分な内容":             {valid + valid, "余分な内容"},
		"App ID が無い":        {strings.Replace(valid, `"id":1`, `"id":0`, 1), "App ID"},
		"マシン ID が大文字":       {strings.Replace(valid, `mac-mini-1`, `Mac-Mini`, 1), "マシン ID"},
		"org が正しくない":        {strings.Replace(valid, `"org":"mylab"`, `"org":"my lab"`, 1), "organization"},
		"リポジトリ名に /":         {strings.Replace(valid, `"repo":"r"`, `"repo":"a/b"`, 1), "設定リポジトリ"},
		"ブランチが無い":           {strings.Replace(valid, `"branch":"main"`, `"branch":""`, 1), "設定リポジトリ"},
		"slug が正しくない":       {strings.Replace(valid, `"id":1`, `"id":1,"slug":"a/b"`, 1), "slug"},
		"LAN のポートが 0":       {strings.Replace(valid, `"org"`, `"lan":{"port":0},"org"`, 1), "ポート 0"},
		"LAN のポートが範囲外":      {strings.Replace(valid, `"org"`, `"lan":{"port":80},"org"`, 1), "ポート 80"},
		"LAN にトークンを入れようとした": {strings.Replace(valid, `"org"`, `"lan":{"port":27625,"token":"x"},"org"`, 1), "token"},
		"大きすぎる":             {valid + strings.Repeat(" ", maxFileSize), "大きすぎる"},
		"道具の ID が正しくない":     {strings.Replace(valid, `"org"`, `"tools":["FFmpeg"],"org"`, 1), "選んだ道具"},
		"道具が重なる":            {strings.Replace(valid, `"org"`, `"tools":["tex","tex"],"org"`, 1), "選んだ道具"},
		"道具が文字列でない":         {strings.Replace(valid, `"org"`, `"tools":"tex","org"`, 1), "解釈できない"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "machine.json")
			if err := os.WriteFile(path, []byte(tt.body), 0o644); err != nil {
				t.Fatal(err)
			}
			_, err := Load(path)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("エラー %v が %q を含まない", err, tt.want)
			}
			if errors.Is(err, ErrNotInitialized) {
				t.Errorf("壊れたファイルを「まだ無い」として扱っている: %v", err)
			}
		})
	}
	// 上の valid そのものは読める (壊し方が効いていることの裏付け)
	path := filepath.Join(t.TempDir(), "machine.json")
	if err := os.WriteFile(path, []byte(valid), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err != nil {
		t.Errorf("正しいファイルを読めない: %v", err)
	}
}

func TestLoadRejectsSymlink(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "real.json")
	if err := Save(real, sample()); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "machine.json")
	if err := os.Symlink(real, link); err != nil {
		t.Skip(err)
	}
	if _, err := Load(link); err == nil || !strings.Contains(err.Error(), "通常のファイルでない") {
		t.Errorf("シンボリックリンクを読んだ: %v", err)
	}
}

// 値の正しくない設定は書かない。置き場が無いときも、勝手には作らない。
func TestSaveRejects(t *testing.T) {
	dir := t.TempDir()
	m := sample()
	m.AppID = 0
	path := filepath.Join(dir, "machine.json")
	if err := Save(path, m); err == nil {
		t.Error("App ID の無い設定を書いた")
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Errorf("ファイルができている: %v", err)
	}
	if err := Save(filepath.Join(dir, "missing", "machine.json"), sample()); err == nil {
		t.Error("無いディレクトリへ書けた")
	}
}

func TestCheckConfig(t *testing.T) {
	m := sample()
	cfg := &config.Config{
		Version: config.Version, ID: m.ID,
		Sync:   config.Sync{Interval: time.Minute},
		GitHub: config.GitHub{AppID: m.AppID},
	}
	if err := m.CheckConfig(cfg); err != nil {
		t.Errorf("自分の設定を弾いた: %v", err)
	}
	// 雛形のまま (id も App ID も書き換えていない)
	other := *cfg
	other.ID, other.GitHub.AppID = "my-mac", 1
	err := m.CheckConfig(&other)
	if !errors.Is(err, ErrOtherMachine) {
		t.Fatalf("ErrOtherMachine にならない: %v", err)
	}
	for _, want := range []string{`"my-mac"`, `"mac-mini-1"`, "github.app_id が 1", "123456"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("エラー %q が %q を含まない", err, want)
		}
	}
	// 片方だけ違っても弾く
	onlyApp := *cfg
	onlyApp.GitHub.AppID = 9
	if err := m.CheckConfig(&onlyApp); !errors.Is(err, ErrOtherMachine) || strings.Contains(err.Error(), " の id が") {
		t.Errorf("App ID だけ違う設定: %v", err)
	}
	onlyID := *cfg
	onlyID.ID = "mac-mini-2"
	if err := m.CheckConfig(&onlyID); !errors.Is(err, ErrOtherMachine) {
		t.Errorf("id だけ違う設定: %v", err)
	}
}

func TestIDFromHostname(t *testing.T) {
	tests := []struct {
		host, want string
		ok         bool
	}{
		{"mac-mini-1", "mac-mini-1", true},
		{"Shinyas-Mac-mini.local", "shinyas-mac-mini", true},
		{"lab_mac 01.example.com", "lab-mac-01", true},
		{"--x__y--", "x-y", true},
		{"研究室の Mac", "mac", true},
		{"a", "a", true},
		// 24 文字で切り、切り口のハイフンは落とす
		{"abcdefghijklmnopqrstuvwxyz", "abcdefghijklmnopqrstuvwx", true},
		{"abcdefghijklmnopqrstuvw-xyz", "abcdefghijklmnopqrstuvw", true},
		{"", "", false},
		{"   ", "", false},
		{".local", "", false},
		{"研究室", "", false},
	}
	for _, tt := range tests {
		got, ok := IDFromHostname(tt.host)
		if got != tt.want || ok != tt.ok {
			t.Errorf("IDFromHostname(%q) = %q, %v; want %q, %v", tt.host, got, ok, tt.want, tt.ok)
		}
		if ok && CheckID(got) != nil {
			t.Errorf("IDFromHostname(%q) = %q が規則に合わない", tt.host, got)
		}
	}
}

func TestCheckID(t *testing.T) {
	for _, id := range []string{"mac-mini-1", "a", "0", strings.Repeat("a", config.MaxIDLength)} {
		if err := CheckID(id); err != nil {
			t.Errorf("CheckID(%q) = %v", id, err)
		}
	}
	for _, id := range []string{"", "Mac", "-a", "a-", "a_b", "a.b", strings.Repeat("a", config.MaxIDLength+1)} {
		if err := CheckID(id); err == nil {
			t.Errorf("CheckID(%q) が通った", id)
		}
	}
}

func TestDefaultConfigRepo(t *testing.T) {
	got := DefaultConfigRepo("mylab", "mac-mini-1")
	if want := (Repo{Owner: "mylab", Name: "pochi-config-mac-mini-1", Branch: "main"}); got != want {
		t.Errorf("got %+v", got)
	}
}

// 選んだ道具は往復で変わらない。選んでいなければキーを書かない (前の版の pochi でも読めるようにするため)。
func TestTools(t *testing.T) {
	path := filepath.Join(t.TempDir(), "machine.json")
	want := sample()
	want.Tools = []string{"ffmpeg", "tex"}
	if err := Save(path, want); err != nil {
		t.Fatal(err)
	}
	if got, err := Load(path); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("読み直した値 = %+v, %v", got, err)
	}
	want.Tools = nil
	if err := Save(path, want); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "tools") {
		t.Errorf("選んでいないのに tools を書いた: %s", data)
	}
}

// 表示専用ユーザーを使うかは往復で変わらない。使っていなければキーを書かない (前の版の pochi でも読めるようにするため)。
func TestDisplayUser(t *testing.T) {
	path := filepath.Join(t.TempDir(), "machine.json")
	want := sample()
	want.DisplayUser = true
	if err := Save(path, want); err != nil {
		t.Fatal(err)
	}
	if got, err := Load(path); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("読み直した値 = %+v, %v", got, err)
	}
	want.DisplayUser = false
	if err := Save(path, want); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "display_user") {
		t.Errorf("使っていないのに display_user を書いた: %s", data)
	}
}
