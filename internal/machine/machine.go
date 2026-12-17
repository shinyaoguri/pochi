// Package machine は、マシン側の設定 (このマシンがどの organization の・どの GitHub App で・どの設定リポジトリを見るか) を
// 読み書きする (docs/decisions/0025)。
//
// 設定リポジトリの pochi.yaml には「どの設定リポジトリを見るか」を書けないので、その手前の持ち物をマシンの側に置く。
// `pochi init` が書き、`pochi agent` が起動時に読んで、設定の pull (internal/configsync) と
// ジョブ情報の補完 (internal/jobinfo) へ渡す。
//
// 秘密情報は入れない。秘密鍵は別のファイル (internal/ghauth の DefaultPrivateKeyPath) にあり、
// インストール ID は保存せず App の JWT で引く (docs/decisions/0020)。
package machine

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/shinyaoguri/pochi/internal/config"
	"github.com/shinyaoguri/pochi/internal/configsync"
)

const (
	// DefaultPath はマシン側の設定の既定の置き場。場所の正本は internal/service の Layout.MachineFile で、
	// ここは同じ値を持つだけ (import ではつながない。置き場を変えるときは両方を直す)。
	DefaultPath = "/var/pochi/machine.json"

	// Version は対応する書式の版。
	Version = 1

	// ConfigRepoPrefix は、設定リポジトリの既定の名前 (`pochi-config-<マシン ID>`) の前半。
	ConfigRepoPrefix = "pochi-config-"

	// fileMode は保存するファイルの権限。秘密は入っていないので、読むのは誰でもよい
	// (置き場の /var/pochi はほかの人も通り抜けられるので、ジョブ (_pochirunner) からも読める。docs/decisions/0036)。
	fileMode = 0o644
	// maxFileSize は読み込む上限。中身は数百バイト。
	maxFileSize = 64 << 10
)

// ErrNotInitialized は、マシン側の設定がまだ無い (`pochi init` が済んでいない) ときに Load が返す。
var ErrNotInitialized = errors.New("machine: マシン側の設定がまだ無い (pochi init が済んでいない)")

// Machine はマシン側の設定。
type Machine struct {
	// ID はマシン ID。設定リポジトリの pochi.yaml の id と同じ値で、ランナー名 (<ID>-<連番>) の前半になる。
	ID string
	// Org は、ランナーを登録し、GitHub App をインストールした organization。
	Org string
	// AppID はこのマシンの GitHub App の ID。pochi.yaml の github.app_id と同じ値。
	AppID int64
	// AppSlug は App の URL 上の名前。インストール画面や設定画面の URL を示すのに使う。
	// 既にある App を `--app-id` で引き継いだときは空。
	AppSlug string
	// ConfigRepo は、このマシンの設定リポジトリ。
	ConfigRepo Repo
	// LANPort は、別の端末からの閲覧 (docs/decisions/0033) を待ち受けるポート。0 なら LAN には公開しない (既定)。
	// `pochi lan on` が書き、`pochi lan off` が 0 に戻す。閲覧のトークンは秘密なので、ここには入れない (internal/lantoken)。
	LANPort int
	// Tools は、管理者が `pochi setup --tools` で選んだ道具 (internal/runnerenv の ID。docs/decisions/0044)。
	// setup がこれを揃え、ジョブのユーザーで起動を確かめる。どの ID が選べるかは setup が確かめ、ここでは形だけを見る。
	Tools []string
	// DisplayUser は、表示専用ユーザー (docs/decisions/0046) を使うか。`pochi display-user on` が書き、`off` が戻す。
	// pochi setup は、これが true ならアカウントと LaunchAgent を確かめ直す。
	DisplayUser bool
}

// Repo は設定リポジトリの場所。
type Repo struct {
	// Owner と Name はリポジトリ (owner/name)。v1 では Owner は Org と同じ
	// (App を organization にだけインストールするので、ほかの持ち主のリポジトリは読めない)。
	Owner, Name string
	// Branch は見るブランチ。
	Branch string
}

// file はディスク上の形。
type file struct {
	Version    int      `json:"version"`
	ID         string   `json:"id"`
	Org        string   `json:"org"`
	App        fileApp  `json:"app"`
	ConfigRepo fileRepo `json:"config_repo"`
	// LAN は、公開していなければキーごと書かない。知らないキーを誤りにする前の版の pochi に戻しても読めるようにするため。
	LAN *fileLAN `json:"lan,omitempty"`
	// Tools も、選んでいなければキーごと書かない (LAN と同じ理由)。
	Tools []string `json:"tools,omitempty"`
	// DisplayUser も、使っていなければキーごと書かない (LAN と同じ理由)。
	DisplayUser bool `json:"display_user,omitempty"`
}

type fileLAN struct {
	Port int `json:"port"`
}

type fileApp struct {
	ID   int64  `json:"id"`
	Slug string `json:"slug,omitempty"`
}

type fileRepo struct {
	Owner  string `json:"owner"`
	Repo   string `json:"repo"`
	Branch string `json:"branch"`
}

// CheckLANPort は、LAN からの閲覧に使えるポートかを確かめる。1024 未満は、ほかのサービスの決まった番号なので使わせない。
func CheckLANPort(port int) error {
	if port < 1024 || port > 65535 {
		return fmt.Errorf("machine: LAN からの閲覧のポート %d が範囲外 (1024〜65535)", port)
	}
	return nil
}

// DefaultConfigRepo は、マシン ID が id のマシンの、既定の設定リポジトリを返す (`<org>/pochi-config-<id>` の main)。
func DefaultConfigRepo(org, id string) Repo {
	return Repo{Owner: org, Name: ConfigRepoPrefix + id, Branch: configsync.DefaultBranch}
}

// toolPattern は、道具の ID (internal/runnerenv の ID) の形。
var toolPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

var slugPattern = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,98}[A-Za-z0-9])?$`)

// CheckID は、id がマシン ID の規則 (pochi.yaml の id と同じ) に合うかを確かめる。
func CheckID(id string) error {
	// 規則の正本は internal/config にある。id だけを入れた設定を組み立てて、同じ検査に通す
	cfg := config.Config{
		Version: config.Version,
		ID:      id,
		Sync:    config.Sync{Interval: config.DefaultSyncInterval},
		GitHub:  config.GitHub{AppID: 1},
	}
	if problems := cfg.Validate(); len(problems) > 0 {
		return fmt.Errorf("machine: マシン ID: %s", problems[0].Message)
	}
	return nil
}

// Validate は m の値を確かめる。Save は書く前に、Load は読んだあとに呼ぶ。
func (m Machine) Validate() error {
	if err := CheckID(m.ID); err != nil {
		return err
	}
	if _, ok := config.Scope("org:" + m.Org).Org(); !ok {
		return fmt.Errorf("machine: organization の名前 %q が正しくない", m.Org)
	}
	if m.AppID <= 0 {
		return errors.New("machine: App ID が無い")
	}
	if m.AppSlug != "" && !slugPattern.MatchString(m.AppSlug) {
		return fmt.Errorf("machine: App の slug %q が正しくない", m.AppSlug)
	}
	if err := configsync.CheckTarget(m.ConfigRepo.Owner, m.ConfigRepo.Name, m.ConfigRepo.Branch); err != nil {
		return fmt.Errorf("machine: 設定リポジトリ: %w", err)
	}
	seen := map[string]bool{}
	for _, t := range m.Tools {
		if !toolPattern.MatchString(t) || seen[t] {
			return fmt.Errorf("machine: 選んだ道具 %q が正しくない (英小文字・数字・ハイフンの ID を、重ねずに並べる)", t)
		}
		seen[t] = true
	}
	if m.LANPort != 0 {
		return CheckLANPort(m.LANPort)
	}
	return nil
}

// CheckConfig は、設定リポジトリから取った設定 cfg が、このマシンのものかを確かめる。
// pochi.yaml の id と github.app_id がマシン側の設定と合わなければ誤りを返す
// (別のマシンの設定リポジトリを誤って指したときに、その構成を反映しないため)。
func (m Machine) CheckConfig(cfg *config.Config) error {
	var diffs []string
	if cfg.ID != m.ID {
		diffs = append(diffs, fmt.Sprintf("id が %q (このマシンは %q)", cfg.ID, m.ID))
	}
	if cfg.GitHub.AppID != m.AppID {
		diffs = append(diffs, fmt.Sprintf("github.app_id が %d (このマシンは %d)", cfg.GitHub.AppID, m.AppID))
	}
	if len(diffs) > 0 {
		return fmt.Errorf("%w: %s の %s", ErrOtherMachine, config.FileName, strings.Join(diffs, "、"))
	}
	return nil
}

// ErrOtherMachine は、設定リポジトリの pochi.yaml がこのマシンのものでないときに CheckConfig が返す。
var ErrOtherMachine = errors.New("machine: 設定リポジトリの設定がこのマシンのものでない")

// Load は path のマシン側の設定を読む。ファイルが無ければ ErrNotInitialized を返す。
// 知らないキー・知らない版・値の誤りは、黙って読み飛ばさずに誤りにする。
func Load(path string) (Machine, error) {
	// リンクはたどらない。pochi は通常のファイルとして書く
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Machine{}, fmt.Errorf("%w: %s", ErrNotInitialized, path)
	}
	if err != nil {
		return Machine{}, fmt.Errorf("machine: マシン側の設定を読めない: %w", err)
	}
	if !info.Mode().IsRegular() {
		return Machine{}, fmt.Errorf("machine: %s が通常のファイルでない", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return Machine{}, fmt.Errorf("machine: マシン側の設定を読めない: %w", err)
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxFileSize+1))
	if err != nil {
		return Machine{}, fmt.Errorf("machine: マシン側の設定を読めない: %w", err)
	}
	if len(data) > maxFileSize {
		return Machine{}, fmt.Errorf("machine: %s が大きすぎる", path)
	}

	var raw file
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&raw); err != nil {
		return Machine{}, fmt.Errorf("machine: %s を解釈できない: %w", path, err)
	}
	if dec.More() {
		return Machine{}, fmt.Errorf("machine: %s を解釈できない: 余分な内容がある", path)
	}
	if raw.Version != Version {
		return Machine{}, fmt.Errorf("machine: %s の版 %d には対応していない (対応しているのは %d)", path, raw.Version, Version)
	}
	m := Machine{
		ID:          raw.ID,
		Org:         raw.Org,
		AppID:       raw.App.ID,
		AppSlug:     raw.App.Slug,
		ConfigRepo:  Repo{Owner: raw.ConfigRepo.Owner, Name: raw.ConfigRepo.Repo, Branch: raw.ConfigRepo.Branch},
		Tools:       raw.Tools,
		DisplayUser: raw.DisplayUser,
	}
	err = nil
	if raw.LAN != nil {
		// キーがあるのにポートが 0 のものを、「公開しない」と読み替えない
		m.LANPort = raw.LAN.Port
		err = CheckLANPort(m.LANPort)
	}
	if err == nil {
		err = m.Validate()
	}
	if err != nil {
		return Machine{}, fmt.Errorf("%s: %w", path, err)
	}
	return m, nil
}

// Save は m を path に書く (同じディレクトリの一時ファイルに書いてから rename する)。既にあれば置き換える。
// 親ディレクトリは作らない (置き場は `pochi init` が先に用意する)。
func Save(path string, m Machine) error {
	if err := m.Validate(); err != nil {
		return err
	}
	var lan *fileLAN
	if m.LANPort != 0 {
		lan = &fileLAN{Port: m.LANPort}
	}
	data, err := json.MarshalIndent(file{
		Version:     Version,
		ID:          m.ID,
		Org:         m.Org,
		App:         fileApp{ID: m.AppID, Slug: m.AppSlug},
		ConfigRepo:  fileRepo{Owner: m.ConfigRepo.Owner, Repo: m.ConfigRepo.Name, Branch: m.ConfigRepo.Branch},
		LAN:         lan,
		Tools:       m.Tools,
		DisplayUser: m.DisplayUser,
	}, "", "  ")
	if err != nil {
		return fmt.Errorf("machine: マシン側の設定を書けない: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return fmt.Errorf("machine: マシン側の設定を書けない: %w", err)
	}
	defer os.Remove(tmp.Name()) // rename が済んでいれば何も消さない
	_, err = tmp.Write(append(data, '\n'))
	if err == nil {
		err = tmp.Chmod(fileMode)
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		return fmt.Errorf("machine: マシン側の設定を書けない: %w", err)
	}
	return nil
}

// IDFromHostname は、ホスト名からマシン ID の既定値を作る。最初のラベル (`.` の前) を小文字にし、
// 英小文字・数字以外をハイフンに寄せ、config.MaxIDLength 文字に切る。
// 使える文字が残らなければ ok が false になる (`--id` で指定させる)。
func IDFromHostname(hostname string) (id string, ok bool) {
	label, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(hostname)), ".")
	var b strings.Builder
	for _, r := range label {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case b.Len() > 0 && !strings.HasSuffix(b.String(), "-"):
			// 使えない文字の並びは、ハイフン 1 つにまとめる。先頭には置かない
			b.WriteByte('-')
		}
	}
	id = b.String()
	if len(id) > config.MaxIDLength {
		id = id[:config.MaxIDLength]
	}
	id = strings.TrimRight(id, "-")
	if CheckID(id) != nil {
		return "", false
	}
	return id, true
}
