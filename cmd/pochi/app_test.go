package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shinyaoguri/pochi/internal/ghapp"
	"github.com/shinyaoguri/pochi/internal/ghauth"
)

// testPEM はテストのたびに作る RSA の秘密鍵 (PEM)。どの App の鍵でもない。
var testPEM = sync.OnceValue(func() string {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))
})

var testApp = ghapp.App{
	ID:          123456,
	Slug:        "pochi-mylab-mac-mini-1",
	Name:        "pochi-mylab-mac-mini-1",
	Owner:       "mylab",
	InstallURL:  "https://github.com/apps/pochi-mylab-mac-mini-1/installations/new",
	SettingsURL: "https://github.com/organizations/mylab/settings/apps/pochi-mylab-mac-mini-1",
}

// stubAppCreate は appCreate を差し替え、渡された Options を記録する。GitHub にもブラウザにも出ない。
func stubAppCreate(t *testing.T, fn func(ctx context.Context, opts ghapp.Options) (ghapp.Result, error)) *[]ghapp.Options {
	t.Helper()
	var calls []ghapp.Options
	origCreate, origOpen := appCreate, appOpenBrowser
	appCreate = func(ctx context.Context, opts ghapp.Options) (ghapp.Result, error) {
		calls = append(calls, opts)
		return fn(ctx, opts)
	}
	appOpenBrowser = func(string) error {
		t.Error("テストでブラウザを開こうとした")
		return nil
	}
	t.Cleanup(func() { appCreate, appOpenBrowser = origCreate, origOpen })
	return &calls
}

func TestAppCreate(t *testing.T) {
	keyPath := filepath.Join(t.TempDir(), "app.pem")
	calls := stubAppCreate(t, func(ctx context.Context, opts ghapp.Options) (ghapp.Result, error) {
		if _, ok := ctx.Deadline(); !ok {
			t.Error("期限の無い ctx を渡している")
		}
		fmt.Fprintln(opts.Out, "(進み具合)")
		if err := opts.SaveKey(ctx, testApp, []byte(testPEM())); err != nil {
			t.Errorf("SaveKey: %v", err)
		}
		return ghapp.Result{App: testApp, InstallationID: 789}, nil
	})

	var stdout, stderr bytes.Buffer
	code := run([]string{"app", "create", "--org", "mylab", "--id", "mac-mini-1", "--key-out", keyPath}, &stdout, &stderr)
	if code != exitOK {
		t.Fatalf("終了コード = %d (stderr: %s)", code, stderr.String())
	}
	if len(*calls) != 1 {
		t.Fatalf("appCreate の呼び出し = %d 回", len(*calls))
	}
	opts := (*calls)[0]
	if opts.Org != "mylab" || opts.MachineID != "mac-mini-1" || opts.Name != "" || opts.OpenBrowser == nil {
		t.Errorf("Options = %+v", opts)
	}
	// 接続先は既定 (github.com) のまま
	if opts.GitHubURL != "" || opts.APIURL != "" {
		t.Errorf("接続先を変えている: %q %q", opts.GitHubURL, opts.APIURL)
	}

	out := stdout.String()
	for _, want := range []string{
		"(進み具合)",
		"App ID:          123456",
		"インストール ID: 789",
		// pochi.yaml に書く内容
		"  id: mac-mini-1\n  github:\n    app_id: 123456\n",
		"https://github.com/organizations/mylab/settings/installations/789",
		keyPath,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout が %q を含まない:\n%s", want, out)
		}
	}
	// 秘密鍵は表示しない
	if all := out + stderr.String(); strings.Contains(all, "PRIVATE KEY") {
		t.Errorf("出力に秘密鍵が出ている:\n%s", all)
	}

	// 保存した鍵は、エージェントが使う読み方 (ghauth) で読める
	if _, err := ghauth.LoadPrivateKey(keyPath); err != nil {
		t.Errorf("保存した鍵を ghauth が読めない: %v", err)
	}
	// 秘密鍵は所有者だけが読めるファイルに入る
	got, err := os.ReadFile(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != testPEM() {
		t.Errorf("秘密鍵のファイル = %q", got)
	}
	info, err := os.Stat(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("秘密鍵のファイルの権限 = %o, want 600", perm)
	}
}

// 使い方の誤りは、GitHub へ出る前に弾く。
func TestAppCreateUsageErrors(t *testing.T) {
	existing := filepath.Join(t.TempDir(), "exists.pem")
	if err := os.WriteFile(existing, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	fresh := filepath.Join(t.TempDir(), "app.pem")
	tests := []struct {
		name       string
		args       []string
		wantCode   int
		wantStdout string
		wantStderr string
	}{
		{"サブコマンドなし", []string{"app"}, exitUsage, "", "pochi app create --org"},
		{"未知のサブコマンド", []string{"app", "delete"}, exitUsage, "", `未知のサブコマンド "delete"`},
		{"ヘルプ", []string{"app", "--help"}, exitOK, "pochi app create --org", ""},
		{"create のヘルプ", []string{"app", "create", "--help"}, exitOK, "-key-out", ""},
		{"org が無い", []string{"app", "create", "--id", "m1", "--key-out", fresh}, exitUsage, "", "必須"},
		{"id が無い", []string{"app", "create", "--org", "mylab", "--key-out", fresh}, exitUsage, "", "必須"},
		{"key-out が無い", []string{"app", "create", "--org", "mylab", "--id", "m1"}, exitUsage, "", "必須"},
		{"余分な引数", []string{"app", "create", "--org", "mylab", "--id", "m1", "--key-out", fresh, "extra"}, exitUsage, "", "必須"},
		{"未知のフラグ", []string{"app", "create", "--nope"}, exitUsage, "", "nope"},
		{"timeout が 0", []string{"app", "create", "--org", "mylab", "--id", "m1", "--key-out", fresh, "--timeout", "0s"}, exitUsage, "", "timeout"},
		{"key-out がすでにある", []string{"app", "create", "--org", "mylab", "--id", "m1", "--key-out", existing}, exitError, "", "すでにあります"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			calls := stubAppCreate(t, func(context.Context, ghapp.Options) (ghapp.Result, error) {
				return ghapp.Result{}, nil
			})
			var stdout, stderr bytes.Buffer
			code := run(tt.args, &stdout, &stderr)
			if code != tt.wantCode {
				t.Errorf("終了コード = %d, want %d (stderr: %s)", code, tt.wantCode, stderr.String())
			}
			check(t, "stdout", stdout.String(), tt.wantStdout)
			check(t, "stderr", stderr.String(), tt.wantStderr)
			if len(*calls) != 0 {
				t.Errorf("appCreate を呼んでいる")
			}
		})
	}
	if got, _ := os.ReadFile(existing); string(got) != "keep" {
		t.Errorf("すでにあるファイルを書き換えた: %q", got)
	}
}

// App が GitHub に残る失敗では、後始末の手順を出す。
func TestAppCreateFailures(t *testing.T) {
	tests := []struct {
		name       string
		res        ghapp.Result
		err        error
		wantCode   int
		wantStdout []string
		wantStderr []string
	}{
		{
			"入力が正しくない", ghapp.Result{},
			fmt.Errorf("%w: マシン ID", ghapp.ErrInvalidInput),
			exitUsage, nil, []string{"マシン ID"},
		},
		{
			"秘密鍵を保存できない", ghapp.Result{App: testApp},
			fmt.Errorf("%w: disk full", ghapp.ErrKeyNotSaved),
			exitError, nil, []string{"disk full", "App ID: 123456", testApp.SettingsURL, "削除"},
		},
		{
			"インストールを確認できない", ghapp.Result{App: testApp},
			fmt.Errorf("%w: %w", ghapp.ErrNotInstalled, context.DeadlineExceeded),
			exitError, []string{testApp.InstallURL, "app_id: 123456", "やり直さない"}, []string{"インストールを確認できなかった"},
		},
		{
			"App を作る前に期限切れ", ghapp.Result{},
			context.DeadlineExceeded,
			exitError, nil, []string{"deadline exceeded"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stubAppCreate(t, func(context.Context, ghapp.Options) (ghapp.Result, error) {
				return tt.res, tt.err
			})
			keyPath := filepath.Join(t.TempDir(), "app.pem")
			var stdout, stderr bytes.Buffer
			code := run([]string{"app", "create", "--org", "mylab", "--id", "mac-mini-1", "--key-out", keyPath}, &stdout, &stderr)
			if code != tt.wantCode {
				t.Errorf("終了コード = %d, want %d", code, tt.wantCode)
			}
			for _, want := range tt.wantStdout {
				check(t, "stdout", stdout.String(), want)
			}
			if tt.wantStdout == nil {
				check(t, "stdout", stdout.String(), "")
			}
			for _, want := range tt.wantStderr {
				check(t, "stderr", stderr.String(), want)
			}
			// 成功していないのに「インストールしました」と言わない
			if strings.Contains(stdout.String(), "インストールしました") {
				t.Errorf("失敗なのに成功の表示: %s", stdout.String())
			}
		})
	}
}

// --timeout が ctx の期限になる。
func TestAppCreateTimeout(t *testing.T) {
	stubAppCreate(t, func(ctx context.Context, _ ghapp.Options) (ghapp.Result, error) {
		deadline, _ := ctx.Deadline()
		if left := time.Until(deadline); left <= 0 || left > 2*time.Second {
			t.Errorf("期限まで %v, want 2 秒以内", left)
		}
		return ghapp.Result{App: testApp, InstallationID: 1}, nil
	})
	var stdout, stderr bytes.Buffer
	args := []string{"app", "create", "--org", "mylab", "--id", "mac-mini-1", "--key-out", filepath.Join(t.TempDir(), "k"), "--timeout", "2s"}
	if code := run(args, &stdout, &stderr); code != exitOK {
		t.Errorf("終了コード = %d (stderr: %s)", code, stderr.String())
	}
}

func TestKeySaver(t *testing.T) {
	t.Run("すでにあるファイルには書かない", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "app.pem")
		if err := os.WriteFile(path, []byte("keep"), 0o600); err != nil {
			t.Fatal(err)
		}
		err := keySaver(path)(context.Background(), testApp, []byte(testPEM()))
		if !errors.Is(err, os.ErrExist) {
			t.Errorf("err = %v, want os.ErrExist", err)
		}
		if got, _ := os.ReadFile(path); string(got) != "keep" {
			t.Errorf("上書きした: %q", got)
		}
	})
	t.Run("RSA の秘密鍵でなければ保存しない", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "app.pem")
		if err := keySaver(path)(context.Background(), testApp, []byte("not a key")); err == nil {
			t.Error("エラーにならない")
		}
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("鍵でないものを保存した: %v", err)
		}
	})
	t.Run("親ディレクトリが無ければ作る", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "sub", "app.pem")
		if err := keySaver(path)(context.Background(), testApp, []byte(testPEM())); err != nil {
			t.Fatal(err)
		}
		if _, err := ghauth.LoadPrivateKey(path); err != nil {
			t.Errorf("保存した鍵を ghauth が読めない: %v", err)
		}
	})
}
