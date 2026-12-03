package config

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"
)

// テストに使う秘密情報らしき文字列。実在の形式そのままの文字列をリポジトリに置かないよう、ここで組み立てる
// (中身は同じ文字の繰り返しで、明らかなダミー)。
func fakeToken(prefix string) string { return prefix + "_" + strings.Repeat("0", 36) }

func fakePEM(label string) string {
	dashes := strings.Repeat("-", 5)
	return dashes + "BEGIN " + label + dashes + "\nAAAA\n" + dashes + "END " + label + dashes + "\n"
}

func TestScanSecrets(t *testing.T) {
	tests := []struct {
		name     string
		data     string
		wantLine int
		wantMsg  string
	}{
		{"個人用トークン", "a: 1\ntoken: " + fakeToken("ghp") + "\n", 2, "GitHub のトークン"},
		{"インストールトークン", "x " + fakeToken("ghs"), 1, "GitHub のトークン"},
		{"OAuth トークン", fakeToken("gho"), 1, "GitHub のトークン"},
		{"user-to-server トークン", fakeToken("ghu"), 1, "GitHub のトークン"},
		{"リフレッシュトークン", fakeToken("ghr"), 1, "GitHub のトークン"},
		{"fine-grained トークン", "\n\n" + fakeToken("github_pat"), 3, "fine-grained"},
		{"コメントの中のトークン", "# " + fakeToken("ghp") + "\n", 1, "GitHub のトークン"},
		{"RSA の秘密鍵", "key: x\n" + fakePEM("RSA PRIVATE KEY"), 2, "PEM"},
		{"PKCS#8 の秘密鍵", fakePEM("PRIVATE KEY"), 1, "PEM"},
		{"OpenSSH の秘密鍵", fakePEM("OPENSSH PRIVATE KEY"), 1, "PEM"},
		{"証明書", fakePEM("CERTIFICATE"), 1, "PEM"},
		// 接頭辞のあとがちょうど 20 文字 (検出する下限)
		{"下限の長さ", "ghp_" + strings.Repeat("0", 20), 1, "GitHub のトークン"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			problems := ScanSecrets("display/x.json", []byte(tt.data))
			if len(problems) != 1 {
				t.Fatalf("問題は 1 件のはず: %v", problems)
			}
			p := problems[0]
			if p.File != "display/x.json" || p.Line != tt.wantLine || !strings.Contains(p.Message, tt.wantMsg) {
				t.Errorf("got %v, want %d 行目・%q", p, tt.wantLine, tt.wantMsg)
			}
			// 見つけた文字列そのものは出さない
			if strings.Contains(p.Message, strings.Repeat("0", 20)) {
				t.Errorf("メッセージに秘密情報が写っている: %q", p.Message)
			}
		})
	}
}

func TestScanSecretsIgnores(t *testing.T) {
	tests := []struct {
		name string
		data string
	}{
		{"何も無い", full},
		{"接頭辞だけ", "接頭辞 ghp_ や github_pat_ で始まる文字列を弾く"},
		{"接頭辞のあとが短い (19 文字)", "ghp_" + strings.Repeat("0", 19)},
		{"接頭辞に似たラベル", "labels: [ghp_runner, ghs_fast]"},
		{"BEGIN を含む普通の文", "----- BEGIN -----\n-----BEGIN-----\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if problems := ScanSecrets(FileName, []byte(tt.data)); problems != nil {
				t.Errorf("問題は無いはず: %v", problems)
			}
		})
	}
}

// バイナリ (UTF-8 でない) の中でも見つける。行は数えられないので 0。
func TestScanSecretsBinary(t *testing.T) {
	data := append([]byte{0x89, 'P', 'N', 'G', 0xff, 0x00, '\n'}, fakeToken("ghp")...)
	problems := ScanSecrets("display/a.png", data)
	if len(problems) != 1 || problems[0].Line != 0 {
		t.Errorf("行の無い問題 1 件のはず: %v", problems)
	}
}

func file(data string) *fstest.MapFile { return &fstest.MapFile{Data: []byte(data)} }

func TestLoad(t *testing.T) {
	fsys := fstest.MapFS{
		"pochi.yaml":           file(full),
		"README.md":            file(fakeToken("ghp")), // display/ の外は検査しない
		"display/display.json": file(`{"version": 1, "character": "shiba"}`),
		"display/characters/shiba/character.json":  file(`{"version": 1, "name": "shiba"}`),
		"display/characters/shiba/idle.png":        {Data: []byte{0x89, 'P', 'N', 'G', 0xff}},
		"display/characters/shiba/not-checked.txt": file("display/ の書式は検査しない {{{"),
	}
	cfg, err := Load(fsys)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.ID != "mac-mini-1" || len(cfg.Runners) != 2 {
		t.Errorf("読めた設定がおかしい: %+v", cfg)
	}
}

func TestLoadWithoutDisplay(t *testing.T) {
	if _, err := Load(fstest.MapFS{"pochi.yaml": file(minimal)}); err != nil {
		t.Errorf("display/ は無くてもよい: %v", err)
	}
}

func TestLoadProblems(t *testing.T) {
	tests := []struct {
		name string
		fsys fstest.MapFS
		want []string // 問題の「ファイル:行」(行が無ければファイルだけ)
	}{
		{"pochi.yaml が無い", fstest.MapFS{"display/display.json": file("{}")}, []string{"pochi.yaml"}},
		{"pochi.yaml がディレクトリ", fstest.MapFS{"pochi.yaml/x": file("")}, []string{"pochi.yaml"}},
		{"pochi.yaml がシンボリックリンク", fstest.MapFS{
			"pochi.yaml": {Data: []byte("other.yaml"), Mode: fs.ModeSymlink},
			"other.yaml": file(minimal),
		}, []string{"pochi.yaml"}},
		{"pochi.yaml のコメントに秘密情報", fstest.MapFS{
			"pochi.yaml": file(minimal + "# " + fakeToken("ghs") + "\n"),
		}, []string{"pochi.yaml:6"}},
		{"スキーマの問題と秘密情報の両方", fstest.MapFS{
			"pochi.yaml": file(strings.Replace(minimal, "id: m", "id: "+fakeToken("ghp"), 1)),
		}, []string{"pochi.yaml:2", "pochi.yaml:2"}},
		{"構文が壊れていても秘密情報は探す", fstest.MapFS{
			"pochi.yaml": file("key: |\n  " + fakePEM("PRIVATE KEY")),
		}, []string{"pochi.yaml:2", "pochi.yaml:1"}},
		{"display/ の深い場所の秘密情報", fstest.MapFS{
			"pochi.yaml":           file(minimal),
			"display/display.json": file("{}"),
			"display/characters/shiba/character.json": file("{\n\"lines\": \"" + fakeToken("github_pat") + "\"\n}"),
			"display/characters/shiba/key.pem":        file(fakePEM("RSA PRIVATE KEY")),
		}, []string{"display/characters/shiba/character.json:2", "display/characters/shiba/key.pem:1"}},
		{"display/ のシンボリックリンク", fstest.MapFS{
			"pochi.yaml":      file(minimal),
			"display/outside": {Data: []byte("../../etc/passwd"), Mode: fs.ModeSymlink},
		}, []string{"display/outside"}},
		{"display がファイル", fstest.MapFS{
			"pochi.yaml": file(minimal),
			"display":    file("x"),
		}, []string{"display"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := Load(tt.fsys)
			var problems Problems
			if !errors.As(err, &problems) {
				t.Fatalf("Problems が返るはず: cfg=%+v err=%v", cfg, err)
			}
			if cfg != nil {
				t.Errorf("問題があるのに Config が返った")
			}
			var got []string
			for _, p := range problems {
				where := p.String()
				// 「ファイル:行」か「ファイル」だけを取り出す (そのあとは ": " で始まる)
				got = append(got, where[:strings.Index(where, ": ")])
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("問題の場所 = %v, want %v\n%v", got, tt.want, problems)
			}
		})
	}
}

func TestLoadDir(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, FileName), []byte(full), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, DisplayDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadDir(dir); err != nil {
		t.Fatalf("LoadDir: %v", err)
	}

	// 実際のファイルシステムでも、display/ のシンボリックリンクはたどらずに弾く
	outside := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(outside, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, DisplayDir, "link")); err != nil {
		t.Fatal(err)
	}
	var problems Problems
	if _, err := LoadDir(dir); !errors.As(err, &problems) || len(problems) != 1 || problems[0].File != "display/link" {
		t.Errorf("display/link の問題 1 件のはず: %v", err)
	}
}

// ディレクトリが無いのは設定の問題ではなく、読み込みの失敗。
func TestLoadDirMissing(t *testing.T) {
	_, err := LoadDir(filepath.Join(t.TempDir(), "nope"))
	var problems Problems
	if err == nil || errors.As(err, &problems) || !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("fs.ErrNotExist が返るはず: %v", err)
	}
}

// docs/design/config-repo.md に載せた pochi.yaml の例は、そのまま読める (文書とスキーマを食い違わせない)。
func TestDocsExampleIsValid(t *testing.T) {
	doc, err := os.ReadFile(filepath.Join("..", "..", "docs", "design", "config-repo.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, after, found := strings.Cut(string(doc), "```yaml\n")
	example, _, closed := strings.Cut(after, "```")
	if !found || !closed {
		t.Fatal("config-repo.md に yaml のコードブロックが無い")
	}
	cfg, problems := Parse([]byte(example))
	if problems != nil {
		t.Fatalf("文書の例が読めない:\n%v", problems)
	}
	if cfg.ID != "mac-mini-1" || len(cfg.Runners) != 1 || cfg.Runners[0].Count != 2 {
		t.Errorf("文書の例から読めた設定がおかしい: %+v", cfg)
	}
}
