package ghapp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// テスト用の値。本物の鍵ではない。
const (
	testPEM          = "-----BEGIN RSA PRIVATE KEY-----\nTESTKEY\n-----END RSA PRIVATE KEY-----\n"
	testClientSecret = "test-client-secret"
	testHookSecret   = "test-webhook-secret"
)

// fakeGitHub は github.com と api.github.com の代わり。
type fakeGitHub struct {
	*httptest.Server
	// status と body は conversions の応答。
	status int
	body   string

	mu       sync.Mutex
	requests []*http.Request // conversions へのリクエスト
}

func newFakeGitHub(t *testing.T) *fakeGitHub {
	t.Helper()
	g := &fakeGitHub{status: http.StatusCreated}
	body, err := json.Marshal(map[string]any{
		"id":             123456,
		"slug":           "pochi-mylab-mac-mini-1",
		"name":           "pochi-mylab-mac-mini-1",
		"owner":          map[string]any{"login": "mylab"},
		"html_url":       "https://evil.example/apps/x",
		"pem":            testPEM,
		"client_secret":  testClientSecret,
		"webhook_secret": testHookSecret,
	})
	if err != nil {
		t.Fatal(err)
	}
	g.body = string(body)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /app-manifests/{code}/conversions", func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		g.requests = append(g.requests, r)
		g.mu.Unlock()
		w.WriteHeader(g.status)
		io.WriteString(w, g.body)
	})
	g.Server = httptest.NewServer(mux)
	t.Cleanup(g.Close)
	return g
}

func (g *fakeGitHub) conversions() []*http.Request {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]*http.Request(nil), g.requests...)
}

// browser は利用者のブラウザの代わり。Create が開かせる URL から始めて、GitHub がするはずの
// リダイレクトを自分でたどる。
type browser struct {
	t     *testing.T
	base  string // ローカルのサーバー (http://127.0.0.1:port)
	state string
	// action と manifest は、最初のページのフォームから読み取ったもの。
	action   string
	manifest string
}

var (
	actionRe   = regexp.MustCompile(`action="([^"]*)"`)
	manifestRe = regexp.MustCompile(`name="manifest" value="([^"]*)"`)
)

// noRedirect はリダイレクトをたどらないクライアント。
var noRedirect = &http.Client{
	Timeout:       5 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// get はローカルのサーバーへ GET し、ステータス・本文・Location を返す。
func (b *browser) get(pathAndQuery string) (int, string, string) {
	b.t.Helper()
	resp, err := noRedirect.Get(b.base + pathAndQuery)
	if err != nil {
		b.t.Errorf("GET %s: %v", pathAndQuery, err)
		return 0, "", ""
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body), resp.Header.Get("Location")
}

// open は最初のページを開き、フォームの中身を読み取る。
func (b *browser) open(startURL string) {
	b.t.Helper()
	u, err := url.Parse(startURL)
	if err != nil {
		b.t.Errorf("開かせる URL: %v", err)
		return
	}
	b.base = u.Scheme + "://" + u.Host
	status, body, _ := b.get(u.Path)
	if status != http.StatusOK {
		b.t.Errorf("最初のページ = %d", status)
		return
	}
	am := actionRe.FindStringSubmatch(body)
	mm := manifestRe.FindStringSubmatch(body)
	if am == nil || mm == nil {
		b.t.Errorf("フォームが無い: %s", body)
		return
	}
	b.action = html.UnescapeString(am[1])
	b.manifest = html.UnescapeString(mm[1])
	if au, err := url.Parse(b.action); err == nil {
		b.state = au.Query().Get("state")
	}
}

func (b *browser) callback(code, state string) (int, string, string) {
	b.t.Helper()
	return b.get(callbackPath + "?" + url.Values{"code": {code}, "state": {state}}.Encode())
}

func (b *browser) setup(query string) (int, string, string) {
	b.t.Helper()
	return b.get(setupPath + "?" + query)
}

// keyRecorder は SaveKey の代わり。
type keyRecorder struct {
	err   error
	calls int
	app   App
	pem   string
}

func (k *keyRecorder) save(_ context.Context, app App, pem []byte) error {
	k.calls++
	k.app = app
	k.pem = string(pem) // pem は戻ったあと消されるので写す
	return k.err
}

// runCreate は Create を、script をブラウザ役にして動かす。script が終わるのを待ってから戻る。
func runCreate(t *testing.T, ctx context.Context, g *fakeGitHub, keys *keyRecorder, script func(b *browser)) (Result, error, string) {
	t.Helper()
	var out bytes.Buffer
	var wg sync.WaitGroup
	res, err := Create(ctx, Options{
		Org:       "mylab",
		MachineID: "mac-mini-1",
		SaveKey:   keys.save,
		Out:       &out,
		GitHubURL: g.URL,
		APIURL:    g.URL,
		OpenBrowser: func(startURL string) error {
			wg.Add(1)
			go func() {
				defer wg.Done()
				b := &browser{t: t}
				b.open(startURL)
				script(b)
			}()
			return nil
		},
	})
	wg.Wait()
	return res, err, out.String()
}

func TestCreate(t *testing.T) {
	g := newFakeGitHub(t)
	keys := &keyRecorder{}
	var b *browser
	res, err, out := runCreate(t, context.Background(), g, keys, func(br *browser) {
		b = br
		status, _, location := br.callback("the-code", br.state)
		if status != http.StatusFound {
			t.Errorf("callback = %d, want 302", status)
		}
		// インストール画面へ送る。応答の html_url (evil.example) ではなく、接続先から組み立てた URL
		if want := g.URL + "/apps/pochi-mylab-mac-mini-1/installations/new"; location != want {
			t.Errorf("Location = %q, want %q", location, want)
		}
		if status, _, _ := br.setup("installation_id=789&setup_action=install"); status != http.StatusOK {
			t.Errorf("setup = %d, want 200", status)
		}
	})
	if err != nil {
		t.Fatal(err)
	}

	want := Result{
		App: App{
			ID:          123456,
			Slug:        "pochi-mylab-mac-mini-1",
			Name:        "pochi-mylab-mac-mini-1",
			Owner:       "mylab",
			InstallURL:  g.URL + "/apps/pochi-mylab-mac-mini-1/installations/new",
			SettingsURL: g.URL + "/organizations/mylab/settings/apps/pochi-mylab-mac-mini-1",
		},
		InstallationID: 789,
	}
	if res != want {
		t.Errorf("Result = %+v\nwant %+v", res, want)
	}

	// フォームは organization の App 作成画面へ、state を付けて POST する
	if wantPrefix := g.URL + "/organizations/mylab/settings/apps/new?state="; !strings.HasPrefix(b.action, wantPrefix) {
		t.Errorf("フォームの action = %q, %q で始まるはず", b.action, wantPrefix)
	}
	if len(b.state) < 32 {
		t.Errorf("state %q が短い", b.state)
	}
	// フォームの manifest は NewManifest そのもので、戻り先はこのサーバー
	var m Manifest
	if err := json.Unmarshal([]byte(b.manifest), &m); err != nil {
		t.Fatalf("フォームの manifest: %v", err)
	}
	wantManifest, _ := json.Marshal(NewManifest("pochi-mylab-mac-mini-1", b.base+"/callback", b.base+"/setup"))
	if b.manifest != string(wantManifest) {
		t.Errorf("フォームの manifest = %s\nwant %s", b.manifest, wantManifest)
	}
	if !strings.HasPrefix(b.base, "http://127.0.0.1:") {
		t.Errorf("待ち受け = %q, ループバックのはず", b.base)
	}

	// code の交換は 1 回だけで、認証を付けない (管理者の認証情報を使わない)
	reqs := g.conversions()
	if len(reqs) != 1 {
		t.Fatalf("conversions の呼び出し = %d 回, want 1", len(reqs))
	}
	if got := reqs[0].PathValue("code"); got != "the-code" {
		t.Errorf("code = %q", got)
	}
	if auth := reqs[0].Header.Get("Authorization"); auth != "" {
		t.Errorf("Authorization を送っている: %q", auth)
	}

	// 秘密鍵は SaveKey にだけ渡り、出力には出ない
	if keys.calls != 1 || keys.pem != testPEM || keys.app != want.App {
		t.Errorf("SaveKey: calls=%d app=%+v pem=%q", keys.calls, keys.app, keys.pem)
	}
	for _, secret := range []string{"TESTKEY", "PRIVATE KEY", testClientSecret, testHookSecret} {
		if strings.Contains(out, secret) {
			t.Errorf("出力に秘密情報 %q が出ている: %s", secret, out)
		}
	}
	if !strings.Contains(out, b.base+"/") {
		t.Errorf("出力に手で開く URL が無い: %s", out)
	}
}

// 途中の不正なリクエストは手順を壊さず、正しいリクエストが来れば先へ進む。
func TestCreateRejectsBadRequests(t *testing.T) {
	g := newFakeGitHub(t)
	keys := &keyRecorder{}
	res, err, _ := runCreate(t, context.Background(), g, keys, func(b *browser) {
		// App を作る前の setup
		if status, _, _ := b.setup("installation_id=1"); status != http.StatusConflict {
			t.Errorf("作成前の setup = %d, want 409", status)
		}
		if status, _, _ := b.callback("the-code", "wrong-state"); status != http.StatusBadRequest {
			t.Errorf("state 違いの callback = %d, want 400", status)
		}
		if status, _, _ := b.callback("the-code", ""); status != http.StatusBadRequest {
			t.Errorf("state なしの callback = %d, want 400", status)
		}
		if status, _, _ := b.callback("", b.state); status != http.StatusBadRequest {
			t.Errorf("code なしの callback = %d, want 400", status)
		}
		if n := len(g.conversions()); n != 0 {
			t.Errorf("不正な callback で code を交換している (%d 回)", n)
		}
		// 別の名前 (Host) で届いたリクエスト
		req, _ := http.NewRequest(http.MethodGet, b.base+"/", nil)
		req.Host = "attacker.example"
		if resp, err := noRedirect.Do(req); err != nil {
			t.Error(err)
		} else {
			resp.Body.Close()
			if resp.StatusCode != http.StatusForbidden {
				t.Errorf("Host 違い = %d, want 403", resp.StatusCode)
			}
		}

		if status, _, _ := b.callback("the-code", b.state); status != http.StatusFound {
			t.Errorf("callback = %d, want 302", status)
		}
		// 同じ callback の繰り返しは受けない
		if status, _, _ := b.callback("the-code", b.state); status != http.StatusConflict {
			t.Errorf("2 回目の callback = %d, want 409", status)
		}
		for _, q := range []string{"", "installation_id=abc", "installation_id=0", "installation_id=-5"} {
			if status, _, _ := b.setup(q); status != http.StatusBadRequest {
				t.Errorf("setup?%s = %d, want 400", q, status)
			}
		}
		if status, _, _ := b.setup("installation_id=789"); status != http.StatusOK {
			t.Errorf("setup = %d, want 200", status)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.InstallationID != 789 || keys.calls != 1 || len(g.conversions()) != 1 {
		t.Errorf("InstallationID=%d SaveKey=%d 回 conversions=%d 回", res.InstallationID, keys.calls, len(g.conversions()))
	}
}

func TestCreateExchangeFails(t *testing.T) {
	tests := []struct {
		name    string
		status  int
		body    string
		wantErr string
	}{
		{"code が無効", http.StatusNotFound, `{"message":"Not Found"}`, "404 を返した (Not Found)"},
		{"応答が JSON でない", http.StatusCreated, `<html>`, "解釈できない"},
		{"応答に pem が無い", http.StatusCreated, `{"id":1,"slug":"x"}`, "pem"},
		{"応答に id が無い", http.StatusCreated, `{"slug":"x","pem":"p"}`, "id"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := newFakeGitHub(t)
			g.status, g.body = tt.status, tt.body
			keys := &keyRecorder{}
			res, err, _ := runCreate(t, context.Background(), g, keys, func(b *browser) {
				if status, _, _ := b.callback("the-code", b.state); status != http.StatusBadGateway {
					t.Errorf("callback = %d, want 502", status)
				}
			})
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("err = %v, %q を含むはず", err, tt.wantErr)
			}
			if strings.Contains(err.Error(), "the-code") {
				t.Errorf("エラーに code が出ている: %v", err)
			}
			if res != (Result{}) || keys.calls != 0 {
				t.Errorf("Result = %+v, SaveKey = %d 回", res, keys.calls)
			}
		})
	}
}

// 秘密鍵を保存できなかったら、App の情報を付けて ErrKeyNotSaved を返す (App は GitHub に残っている)。
func TestCreateKeyNotSaved(t *testing.T) {
	g := newFakeGitHub(t)
	keys := &keyRecorder{err: errors.New("disk full")}
	res, err, out := runCreate(t, context.Background(), g, keys, func(b *browser) {
		if status, _, location := b.callback("the-code", b.state); status != http.StatusInternalServerError || location != "" {
			t.Errorf("callback = %d (Location %q), want 500", status, location)
		}
	})
	if !errors.Is(err, ErrKeyNotSaved) || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("err = %v, want ErrKeyNotSaved (disk full)", err)
	}
	if res.App.ID != 123456 || res.App.SettingsURL == "" || res.InstallationID != 0 {
		t.Errorf("Result = %+v", res)
	}
	if strings.Contains(out, "TESTKEY") {
		t.Errorf("出力に秘密鍵が出ている: %s", out)
	}
}

// 期限までに App が作られなければ、何も作っていない状態で終わる。
func TestCreateCanceledBeforeCallback(t *testing.T) {
	g := newFakeGitHub(t)
	keys := &keyRecorder{}
	ctx, cancel := context.WithCancel(context.Background())
	res, err, _ := runCreate(t, ctx, g, keys, func(*browser) { cancel() })
	if !errors.Is(err, context.Canceled) || !errors.Is(err, ErrNotCreated) || errors.Is(err, ErrNotInstalled) {
		t.Fatalf("err = %v, want ErrNotCreated と context.Canceled", err)
	}
	if res != (Result{}) || keys.calls != 0 {
		t.Errorf("Result = %+v, SaveKey = %d 回", res, keys.calls)
	}
}

// App を作ったあとインストールされなければ、App の情報を付けて ErrNotInstalled を返す。
func TestCreateNotInstalled(t *testing.T) {
	tests := []struct {
		name   string
		script func(b *browser, cancel context.CancelFunc)
	}{
		{"インストールせずに期限切れ", func(_ *browser, cancel context.CancelFunc) { cancel() }},
		{"owner の承認待ち", func(b *browser, _ context.CancelFunc) {
			if status, _, _ := b.setup("setup_action=request"); status != http.StatusOK {
				t.Errorf("setup = %d, want 200", status)
			}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := newFakeGitHub(t)
			keys := &keyRecorder{}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			res, err, _ := runCreate(t, ctx, g, keys, func(b *browser) {
				if status, _, _ := b.callback("the-code", b.state); status != http.StatusFound {
					t.Errorf("callback = %d, want 302", status)
				}
				tt.script(b, cancel)
			})
			// 作成後の期限切れ・承認待ちは、作成前の期限切れ (ErrNotCreated) と混ぜない。呼ぶ側の案内が違う
			if !errors.Is(err, ErrNotInstalled) || errors.Is(err, ErrNotCreated) {
				t.Fatalf("err = %v, want ErrNotInstalled だけ", err)
			}
			if res.App.ID != 123456 || res.App.InstallURL == "" || res.InstallationID != 0 || keys.calls != 1 {
				t.Errorf("Result = %+v, SaveKey = %d 回", res, keys.calls)
			}
		})
	}
}

func TestCreateInvalidInput(t *testing.T) {
	save := (&keyRecorder{}).save
	tests := []struct {
		name string
		opts Options
	}{
		{"SaveKey が無い", Options{Org: "mylab", MachineID: "mac-mini-1"}},
		{"org が無い", Options{MachineID: "mac-mini-1", SaveKey: save}},
		{"マシン ID が無い", Options{Org: "mylab", SaveKey: save}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.opts.OpenBrowser = func(string) error {
				t.Error("入力が正しくないのにブラウザを開こうとした")
				return nil
			}
			if _, err := Create(context.Background(), tt.opts); !errors.Is(err, ErrInvalidInput) {
				t.Errorf("err = %v, want ErrInvalidInput", err)
			}
		})
	}
}

// ブラウザを開けなくても、出力した URL を手で開けば進める。
func TestCreateBrowserFails(t *testing.T) {
	g := newFakeGitHub(t)
	keys := &keyRecorder{}
	ctx, cancel := context.WithCancel(context.Background())
	var out bytes.Buffer
	_, err := Create(ctx, Options{
		Org: "mylab", MachineID: "mac-mini-1", SaveKey: keys.save, Out: &out,
		GitHubURL: g.URL, APIURL: g.URL,
		OpenBrowser: func(string) error {
			cancel()
			return errors.New("no display")
		},
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if s := out.String(); !strings.Contains(s, "http://127.0.0.1:") || !strings.Contains(s, "no display") {
		t.Errorf("出力 = %q", s)
	}
}
