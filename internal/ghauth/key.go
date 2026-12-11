// Package ghauth は GitHub API を呼ぶための認証を扱う。
//
// そのマシンの GitHub App の秘密鍵を保管し、秘密鍵から JWT を作ってインストールトークンを取得・更新する
// (docs/decisions/0015)。API を呼ぶ側は TokenSource だけに依存し、取得元をテストで差し替える。
// 認証は GitHub App だけで、PAT には対応しない (docs/decisions/0009)。
package ghauth

import (
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

// DefaultPrivateKeyPath は秘密鍵の既定の置き場。ディレクトリの正本は internal/service の Layout.SecretsDir
// (`/var/pochi/secrets`。`_pochi` の所有で 700。docs/decisions/0017) で、ここはその下のファイル名を足しただけ。
// import ではつながないので、置き場を変えるときは両方を直す。
const DefaultPrivateKeyPath = "/var/pochi/secrets/app-private-key.pem"

// ErrInsecureKeyFile は、秘密鍵ファイルの種類・権限・所有者が想定と違うときに LoadPrivateKey が返す。
var ErrInsecureKeyFile = errors.New("ghauth: 秘密鍵ファイルの権限が想定と違う")

const (
	keyFileMode = 0o600
	keyDirMode  = 0o700
	// maxKeyFileSize は読み込む秘密鍵の上限。RSA 4096 ビットの PEM でも 4 KB に満たない。
	maxKeyFileSize = 64 << 10
)

// SavePrivateKey は PEM 形式の RSA 秘密鍵を path に権限 600 で保存する。既にあれば置き換える。
// 親ディレクトリが無ければ 700 で作る。RSA の秘密鍵として読めない内容は保存しない。
// 所有者は呼んだプロセスの実効ユーザーになる。別のユーザーが保存したときに `_pochi` へ渡すのは呼ぶ側の仕事。
func SavePrivateKey(path string, pemBytes []byte) error {
	if _, err := parsePrivateKey(pemBytes); err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, keyDirMode); err != nil {
		return fmt.Errorf("ghauth: 秘密鍵の置き場を作れない: %w", err)
	}
	// 同じディレクトリの一時ファイルに書いてから rename し、書きかけの鍵が path に見えないようにする。
	// CreateTemp は 600 で作るので、中身が他人に読める瞬間は無い
	tmp, err := os.CreateTemp(dir, ".app-private-key-*")
	if err != nil {
		return fmt.Errorf("ghauth: 秘密鍵を保存できない: %w", err)
	}
	defer os.Remove(tmp.Name()) // rename が済んでいれば何も消さない
	if err := writeAndClose(tmp, pemBytes); err != nil {
		return fmt.Errorf("ghauth: 秘密鍵を保存できない: %w", err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("ghauth: 秘密鍵を保存できない: %w", err)
	}
	return nil
}

func writeAndClose(f *os.File, data []byte) error {
	err := f.Chmod(keyFileMode)
	if err == nil {
		_, err = f.Write(data)
	}
	if err == nil {
		err = f.Sync()
	}
	return errors.Join(err, f.Close())
}

// LoadPrivateKey は path の秘密鍵を読む。次のどれかに当たれば、中身を読まずに ErrInsecureKeyFile を返す。
//
//   - 通常のファイルでない (シンボリックリンクを含む)
//   - 所有者以外に何かの権限がある (600 より緩い)
//   - 所有者が、呼んだプロセスの実効ユーザーでない
func LoadPrivateKey(path string) (*rsa.PrivateKey, error) {
	return loadPrivateKey(path, os.Geteuid())
}

// CheckPrivateKeyFile は、path の秘密鍵を開かずに、LoadPrivateKey と同じ条件 (種類・権限・所有者) を確かめる。
// wantUID は所有者であるべきユーザー。条件に合わなければ ErrInsecureKeyFile を返す。
// 鍵を読む当人でないプロセス (`pochi doctor`) が使う。
func CheckPrivateKeyFile(path string, wantUID int) error {
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("ghauth: 秘密鍵を調べられない: %w", err)
	}
	if err := checkKeyFile(info, wantUID); err != nil {
		return fmt.Errorf("%w: %s: %w", ErrInsecureKeyFile, path, err)
	}
	return nil
}

// loadPrivateKey は LoadPrivateKey の本体。所有者の検査をテストできるよう、期待する uid を引数で受け取る。
func loadPrivateKey(path string, wantUID int) (*rsa.PrivateKey, error) {
	// リンクをたどらずに調べる。リンク先が誰のどんなファイルかを、置き場の権限だけでは保証できないため
	linfo, err := os.Lstat(path)
	if err != nil {
		return nil, fmt.Errorf("ghauth: 秘密鍵を読めない: %w", err)
	}
	if err := checkKeyFile(linfo, wantUID); err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrInsecureKeyFile, path, err)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("ghauth: 秘密鍵を読めない: %w", err)
	}
	defer f.Close()
	// 調べたあとで差し替えられていないことを、開いたファイルで確かめ直す
	info, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("ghauth: 秘密鍵を読めない: %w", err)
	}
	if !os.SameFile(linfo, info) {
		return nil, fmt.Errorf("%w: %s: 調べている間に差し替えられた", ErrInsecureKeyFile, path)
	}
	if err := checkKeyFile(info, wantUID); err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrInsecureKeyFile, path, err)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxKeyFileSize))
	if err != nil {
		return nil, fmt.Errorf("ghauth: 秘密鍵を読めない: %w", err)
	}
	return parsePrivateKey(data)
}

// checkKeyFile は秘密鍵ファイルの種類・権限・所有者を調べる。
func checkKeyFile(info fs.FileInfo, wantUID int) error {
	if !info.Mode().IsRegular() {
		return fmt.Errorf("通常のファイルでない (%s)", info.Mode().Type())
	}
	if perm := info.Mode().Perm(); perm&0o077 != 0 {
		return fmt.Errorf("権限が %04o (600 より緩い)", perm)
	}
	if uid, ok := ownerUID(info); ok && uid != wantUID {
		return fmt.Errorf("所有者が uid %d (想定は %d)", uid, wantUID)
	}
	return nil
}

// parsePrivateKey は PEM 形式の RSA 秘密鍵を読む。GitHub が配る PKCS#1 と、PKCS#8 に対応する。
// エラーには鍵の中身を載せない。
func parsePrivateKey(pemBytes []byte) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode(pemBytes)
	if block == nil {
		return nil, errors.New("ghauth: 秘密鍵が PEM 形式でない")
	}
	switch block.Type {
	case "RSA PRIVATE KEY":
		key, err := x509.ParsePKCS1PrivateKey(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("ghauth: 秘密鍵を解釈できない: %w", err)
		}
		return key, nil
	case "PRIVATE KEY":
		parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("ghauth: 秘密鍵を解釈できない: %w", err)
		}
		key, ok := parsed.(*rsa.PrivateKey)
		if !ok {
			return nil, errors.New("ghauth: 秘密鍵が RSA でない")
		}
		return key, nil
	default:
		return nil, fmt.Errorf("ghauth: 秘密鍵の PEM の種類 %q には対応していない", block.Type)
	}
}
