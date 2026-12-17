// Package lantoken は、別の端末から状態を見るためのトークン (docs/decisions/0033) を作り、保管し、読む。
//
// トークンは 1 台に 1 つで、できるのは見ることだけ。隠しユーザーだけが読める置き場 (service.Layout.SecretsDir) に置き、
// 設定リポジトリ・マシン側の設定・ログには書かない。どう確かめ、どう Cookie に替えるかは internal/server が持つ。
package lantoken

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
)

// FileName は、秘密情報の置き場の中でのファイル名。
const FileName = "lan-token"

const (
	fileMode = 0o600
	// maxFileSize は読み込む上限。中身は 27 バイト。
	maxFileSize = 1 << 10
)

// ErrNotFound は、トークンがまだ無いときに Load が返す。
var ErrNotFound = errors.New("lantoken: 閲覧のトークンが無い")

// pattern は New が作る形。手で書いた短いトークンを受け付けないために、読むときにも確かめる。
// 総当たりへの手当てはこの長さだけで、試す回数は制限していない (docs/decisions/0033)。
var pattern = regexp.MustCompile(`^[A-Z2-7]{26}$`)

// New は新しいトークンを作る。大文字と数字だけの 26 文字で、128 ビット以上の乱数を持つ。
func New() string {
	return rand.Text()
}

// Valid は、token が New の作る形かを返す (`pochi lan on --join` が、仲間のリンクのトークンを確かめるのに使う)。
func Valid(token string) bool {
	return pattern.MatchString(token)
}

// Save は token を path に権限 600 で書く。既にあれば置き換える。親ディレクトリは作らない (置き場は `pochi init` が用意する)。
func Save(path, token string) error {
	if !pattern.MatchString(token) {
		return errors.New("lantoken: トークンの形が正しくない")
	}
	// 一時ファイルに書いてから rename する。CreateTemp は 600 で作るので、ほかの人に読める瞬間は無い。
	// 置き換えるたびに別のファイルになるので、File は変わったことに気付ける
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return fmt.Errorf("lantoken: 閲覧のトークンを書けない: %w", err)
	}
	defer os.Remove(tmp.Name()) // rename が済んでいれば何も消さない
	_, err = io.WriteString(tmp, token+"\n")
	if err := errors.Join(err, tmp.Close()); err != nil {
		return fmt.Errorf("lantoken: 閲覧のトークンを書けない: %w", err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("lantoken: 閲覧のトークンを書けない: %w", err)
	}
	return nil
}

// Remove は path のトークンを消す。無ければ何もしない。
func Remove(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("lantoken: 閲覧のトークンを消せない: %w", err)
	}
	return nil
}

// Load は path のトークンを読む。無ければ ErrNotFound を返す。
// 通常のファイルでない・所有者以外に権限がある・形が正しくないものは、使わずに誤りにする。誤りにトークンは載せない。
func Load(path string) (string, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return "", statError(err, path)
	}
	return load(path, info)
}

func statError(err error, path string) error {
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%w: %s", ErrNotFound, path)
	}
	return fmt.Errorf("lantoken: 閲覧のトークンを読めない: %w", err)
}

func load(path string, info fs.FileInfo) (string, error) {
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("lantoken: %s が通常のファイルでない", path)
	}
	// 所有者は調べない。所有者以外の権限が無いファイルを読めるなら、読んだ自分が所有者 (root を除く)
	if perm := info.Mode().Perm(); perm&0o077 != 0 {
		return "", fmt.Errorf("lantoken: %s の権限が %04o (600 より緩い)", path, perm)
	}
	f, err := os.Open(path)
	if err != nil {
		return "", statError(err, path)
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxFileSize))
	if err != nil {
		return "", fmt.Errorf("lantoken: 閲覧のトークンを読めない: %w", err)
	}
	token := strings.TrimSuffix(string(data), "\n")
	if !pattern.MatchString(token) {
		return "", fmt.Errorf("lantoken: %s の中身がトークンの形でない (作り直す)", path)
	}
	return token, nil
}

// File は、動いている間に作り直されたトークンへ追いつく読み手。複数のゴルーチンから使える。
type File struct {
	path   string
	report func(err error)

	mu    sync.Mutex
	info  fs.FileInfo
	token string
}

// Open は path を読む File を返す。report には、トークンを読めないときの誤りを渡す (読めたら nil。何度も呼ばれる)。
func Open(path string, report func(err error)) *File {
	return &File{path: path, report: report}
}

// Token は、いまのトークンを返す。無い・読めないときは空文字列 (誰も通さない側に倒す)。
// 呼ぶたびにファイルを調べ、変わっていたときだけ読み直すので、作り直しも削除もすぐに効く。
func (f *File) Token() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	info, err := os.Lstat(f.path)
	if err == nil && f.token != "" && sameVersion(info, f.info) {
		return f.token
	}
	token := ""
	if err != nil {
		err = statError(err, f.path)
	} else {
		token, err = load(f.path, info)
	}
	f.info, f.token = info, token
	f.report(err)
	return token
}

func sameVersion(a, b fs.FileInfo) bool {
	return os.SameFile(a, b) && a.ModTime().Equal(b.ModTime()) && a.Size() == b.Size() && a.Mode() == b.Mode()
}
