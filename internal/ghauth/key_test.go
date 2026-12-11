package ghauth

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// testKey はテスト用の RSA 鍵。鍵をリポジトリに置かないよう、テストの中で 1 回だけ作る。
var testKey = sync.OnceValue(func() *rsa.PrivateKey {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return key
})

// pkcs1PEM は GitHub が配るのと同じ形式 (PKCS#1) の PEM を返す。
func pkcs1PEM(key *rsa.PrivateKey) []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
}

func TestSaveAndLoadPrivateKey(t *testing.T) {
	key := testKey()
	// 親ディレクトリが無いところへ保存する
	dir := filepath.Join(t.TempDir(), "pochi")
	path := filepath.Join(dir, "app-private-key.pem")

	if err := SavePrivateKey(path, pkcs1PEM(key)); err != nil {
		t.Fatalf("SavePrivateKey: %v", err)
	}
	assertPerm(t, path, 0o600)
	assertPerm(t, dir, 0o700)

	got, err := LoadPrivateKey(path)
	if err != nil {
		t.Fatalf("LoadPrivateKey: %v", err)
	}
	if !got.Equal(key) {
		t.Error("読んだ鍵が保存した鍵と違う")
	}
}

func TestSavePrivateKeyReplacesExisting(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app-private-key.pem")
	// 緩い権限の古いファイルがあっても、600 の新しい鍵に置き換わる
	if err := os.WriteFile(path, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := SavePrivateKey(path, pkcs1PEM(testKey())); err != nil {
		t.Fatalf("SavePrivateKey: %v", err)
	}
	assertPerm(t, path, 0o600)
	if _, err := LoadPrivateKey(path); err != nil {
		t.Errorf("LoadPrivateKey: %v", err)
	}
	// 一時ファイルを残さない
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Errorf("置き場に %d 個のファイルがある。鍵の 1 個だけのはず", len(entries))
	}
}

func TestSavePrivateKeyAcceptsPKCS8(t *testing.T) {
	key := testKey()
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "app-private-key.pem")
	if err := SavePrivateKey(path, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})); err != nil {
		t.Fatalf("SavePrivateKey: %v", err)
	}
	got, err := LoadPrivateKey(path)
	if err != nil {
		t.Fatalf("LoadPrivateKey: %v", err)
	}
	if !got.Equal(key) {
		t.Error("読んだ鍵が保存した鍵と違う")
	}
}

func TestSavePrivateKeyRejectsInvalidKey(t *testing.T) {
	ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ecDER, err := x509.MarshalPKCS8PrivateKey(ecKey)
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		pem  []byte
	}{
		{"空", nil},
		{"PEM でない", []byte("not a pem")},
		{"中身が壊れている", pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: []byte("broken")})},
		{"RSA でない", pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: ecDER})},
		{"秘密鍵でない", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: []byte("x")})},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "app-private-key.pem")
			if err := SavePrivateKey(path, tt.pem); err == nil {
				t.Error("SavePrivateKey がエラーにならなかった")
			}
			// 読めない内容は置かない
			if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("ファイルが作られた (Lstat のエラー: %v)", err)
			}
		})
	}
}

func TestLoadPrivateKeyRejectsLoosePermissions(t *testing.T) {
	tests := []struct {
		perm    fs.FileMode
		wantErr bool
	}{
		{0o600, false},
		// 所有者だけなら、600 より絞ってあっても読めればよい
		{0o400, false},
		// グループ・他人に 1 ビットでも権限があれば弾く
		{0o640, true},
		{0o604, true},
		{0o620, true},
		{0o601, true},
		{0o644, true},
	}
	for _, tt := range tests {
		t.Run(tt.perm.String(), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "app-private-key.pem")
			if err := SavePrivateKey(path, pkcs1PEM(testKey())); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(path, tt.perm); err != nil {
				t.Fatal(err)
			}
			_, err := LoadPrivateKey(path)
			if tt.wantErr && !errors.Is(err, ErrInsecureKeyFile) {
				t.Errorf("LoadPrivateKey のエラーが %v。ErrInsecureKeyFile のはず", err)
			}
			if !tt.wantErr && err != nil {
				t.Errorf("LoadPrivateKey: %v", err)
			}
		})
	}
}

func TestLoadPrivateKeyRejectsOtherOwner(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app-private-key.pem")
	if err := SavePrivateKey(path, pkcs1PEM(testKey())); err != nil {
		t.Fatal(err)
	}
	// 所有者を実際に変えるには root が要るので、期待する uid のほうをずらす
	_, err := loadPrivateKey(path, os.Geteuid()+1)
	if !errors.Is(err, ErrInsecureKeyFile) {
		t.Errorf("loadPrivateKey のエラーが %v。ErrInsecureKeyFile のはず", err)
	}
}

// CheckPrivateKeyFile は、鍵を読めないプロセスからも、読むときと同じ条件を確かめられる。
func TestCheckPrivateKeyFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app-private-key.pem")
	if err := CheckPrivateKeyFile(path, os.Geteuid()); !errors.Is(err, fs.ErrNotExist) || errors.Is(err, ErrInsecureKeyFile) {
		t.Errorf("無いときの誤り = %v", err)
	}
	// 中身は開かないので、自分では読めない権限でも確かめられる
	if err := os.WriteFile(path, nil, 0o200); err != nil {
		t.Fatal(err)
	}
	if err := CheckPrivateKeyFile(path, os.Geteuid()); err != nil {
		t.Errorf("条件を満たす鍵の誤り = %v", err)
	}
	if err := CheckPrivateKeyFile(path, os.Geteuid()+1); !errors.Is(err, ErrInsecureKeyFile) {
		t.Errorf("所有者が違うときの誤り = %v", err)
	}
	if err := os.Chmod(path, 0o640); err != nil {
		t.Fatal(err)
	}
	if err := CheckPrivateKeyFile(path, os.Geteuid()); !errors.Is(err, ErrInsecureKeyFile) {
		t.Errorf("権限が緩いときの誤り = %v", err)
	}
}

func TestLoadPrivateKeyRejectsSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "real.pem")
	if err := SavePrivateKey(target, pkcs1PEM(testKey())); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "app-private-key.pem")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	// リンク先が 600 の正しい鍵でも、リンクは弾く
	if _, err := LoadPrivateKey(link); !errors.Is(err, ErrInsecureKeyFile) {
		t.Errorf("LoadPrivateKey のエラーが %v。ErrInsecureKeyFile のはず", err)
	}
}

func TestLoadPrivateKeyMissingFile(t *testing.T) {
	_, err := LoadPrivateKey(filepath.Join(t.TempDir(), "app-private-key.pem"))
	if !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("LoadPrivateKey のエラーが %v。fs.ErrNotExist のはず", err)
	}
	// 権限の問題とは区別できる
	if errors.Is(err, ErrInsecureKeyFile) {
		t.Error("ファイルが無いだけなのに ErrInsecureKeyFile になった")
	}
}

func TestLoadPrivateKeyRejectsBrokenContent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app-private-key.pem")
	if err := os.WriteFile(path, []byte("not a pem"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadPrivateKey(path); err == nil {
		t.Error("LoadPrivateKey がエラーにならなかった")
	}
}

func assertPerm(t *testing.T, path string, want fs.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != want {
		t.Errorf("%s の権限が %04o。%04o のはず", path, got, want)
	}
}
