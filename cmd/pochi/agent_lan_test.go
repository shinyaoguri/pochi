package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shinyaoguri/pochi/internal/lantoken"
	"github.com/shinyaoguri/pochi/internal/machine"
)

// lanClient は、別の端末のブラウザの代わり。リダイレクトは追わない。
type lanClient struct {
	t      *testing.T
	base   string
	cookie *http.Cookie
}

func (c *lanClient) do(method, path, body string) (*http.Response, string) {
	c.t.Helper()
	req, err := http.NewRequest(method, c.base+path, strings.NewReader(body))
	if err != nil {
		c.t.Fatal(err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.cookie != nil {
		req.AddCookie(c.cookie)
	}
	resp, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return resp, string(data)
}

func (c *lanClient) login(token string) int {
	c.t.Helper()
	resp, _ := c.do(http.MethodPost, "/login", `{"token":"`+token+`"}`)
	if cookies := resp.Cookies(); len(cookies) == 1 {
		c.cookie = cookies[0]
	}
	return resp.StatusCode
}

// startLAN は、マシン側の設定で公開することにしたエージェントを動かす。待ち受けは 127.0.0.1 に差し替える。
func startLAN(t *testing.T, token string) (*wiredFixture, *testAgent, []string, *lanClient) {
	t.Helper()
	f := newWiredFixture(t)
	f.machine.LANPort = 27700
	if err := machine.Save(f.layout.MachineFile, f.machine); err != nil {
		t.Fatal(err)
	}
	if token != "" {
		if err := lantoken.Save(lanTokenPath(f.layout), token); err != nil {
			t.Fatal(err)
		}
	}
	var asked []string
	client := &lanClient{t: t}
	f.listenLAN = func(address string) (net.Listener, error) {
		asked = append(asked, address)
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err == nil {
			client.base = "http://" + ln.Addr().String()
		}
		return ln, err
	}
	a := f.start()
	return f, a, asked, client
}

// マシン側の設定で公開すると、トークンを渡した相手にだけ、状態・display/・renderer を見せる。
func TestAgentLAN(t *testing.T) {
	token := lantoken.New()
	f, a, asked, c := startLAN(t, token)
	if !slices.Equal(asked, []string{":27700"}) {
		t.Fatalf("待ち受けたアドレス = %v", asked)
	}
	for _, path := range []string{"/v1/state", "/v1/events", "/v1/display/display.json", "/main.js"} {
		if resp, body := c.do(http.MethodGet, path, ""); resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("トークンなしの GET %s = %d %q", path, resp.StatusCode, body)
		}
	}
	if code := c.login(lantoken.New()); code != http.StatusUnauthorized || c.cookie != nil {
		t.Fatalf("違うトークン = %d", code)
	}
	if code := c.login(token); code != http.StatusNoContent {
		t.Fatalf("正しいトークン = %d", code)
	}
	if resp, body := c.do(http.MethodGet, "/v1/state", ""); resp.StatusCode != http.StatusOK || !strings.Contains(body, `"mac-mini-1"`) {
		t.Errorf("GET /v1/state = %d %q", resp.StatusCode, body)
	}
	if resp, body := c.do(http.MethodGet, "/?agent=%2F", ""); resp.StatusCode != http.StatusOK || !strings.Contains(body, `src="main.js"`) {
		t.Errorf("GET / = %d %q", resp.StatusCode, body)
	}
	if resp, _ := c.do(http.MethodGet, "/plugins/registry.js", ""); resp.StatusCode != http.StatusOK {
		t.Errorf("renderer のプラグイン = %d", resp.StatusCode)
	}

	if resp, _ := c.do(http.MethodGet, "/local/main.js", ""); resp.StatusCode != http.StatusNotFound {
		t.Errorf("LAN でローカル専用のパスが見える: %d", resp.StatusCode)
	}

	// この Mac の中からは、今までどおりトークン無しで読める。renderer は /local/ に限り、ログインの入口は配らない
	for path, want := range map[string]int{"/v1/state": http.StatusOK, "/": http.StatusOK, "/local/main.js": http.StatusOK, "/main.js": http.StatusNotFound, "/login": http.StatusNotFound} {
		resp, err := http.Get(a.url + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != want {
			t.Errorf("この Mac の中からの GET %s = %d、want %d", path, resp.StatusCode, want)
		}
	}

	// 作り直すと、起こし直さなくても古い Cookie とトークンは効かない
	renewed := lantoken.New()
	if err := lantoken.Save(lanTokenPath(f.layout), renewed); err != nil {
		t.Fatal(err)
	}
	if resp, _ := c.do(http.MethodGet, "/v1/state", ""); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("作り直したあとの古い Cookie = %d", resp.StatusCode)
	}
	if code := c.login(token); code != http.StatusUnauthorized {
		t.Errorf("古いトークン = %d", code)
	}
	if code := c.login(renewed); code != http.StatusNoContent {
		t.Errorf("新しいトークン = %d", code)
	}
	// 消すと誰も通さず、理由を記録する
	if err := lantoken.Remove(lanTokenPath(f.layout)); err != nil {
		t.Fatal(err)
	}
	if resp, _ := c.do(http.MethodGet, "/v1/state", ""); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("消したあとの Cookie = %d", resp.StatusCode)
	}
	logs := a.stderr.String()
	check(t, "stderr", logs, "別の端末からの閲覧を断っています")
	for _, secret := range []string{token, renewed} {
		if strings.Contains(logs, secret) {
			t.Errorf("ログにトークンが出ている: %s", logs)
		}
	}

	a.stop()
	if got := <-a.code; got != exitOK {
		t.Errorf("終了コード = %d", got)
	}
	if _, err := net.DialTimeout("tcp", strings.TrimPrefix(c.base, "http://"), time.Second); err == nil {
		t.Error("終わったのに、別の端末から見せるための待ち受けが残っている")
	}
}

// 公開することになっていても、トークンが無ければ待ち受けない。この Mac の中への配信は続ける。
func TestAgentLANWithoutTokenStaysLocal(t *testing.T) {
	_, a, asked, _ := startLAN(t, "")
	if len(asked) != 0 {
		t.Fatalf("トークンが無いのに %v で待ち受けた", asked)
	}
	if _, err := a.events().next(); err != nil {
		t.Fatal(err)
	}
	check(t, "stderr", a.stderr.String(), "別の端末からの閲覧を始められません")
}

// ポートがふさがっていても、この Mac の中への配信は続ける。
func TestAgentLANPortInUse(t *testing.T) {
	f := newWiredFixture(t)
	f.machine.LANPort = 27700
	if err := machine.Save(f.layout.MachineFile, f.machine); err != nil {
		t.Fatal(err)
	}
	if err := lantoken.Save(lanTokenPath(f.layout), lantoken.New()); err != nil {
		t.Fatal(err)
	}
	f.listenLAN = func(string) (net.Listener, error) { return nil, fmt.Errorf("address already in use") }
	a := f.start()
	if _, err := a.events().next(); err != nil {
		t.Fatal(err)
	}
	check(t, "stderr", a.stderr.String(), ":27700 で待ち受けられません: address already in use")
}

// 公開していないマシンでは、外から届くアドレスで待ち受けようとしない。
func TestAgentWithoutLANSettingNeverListensOutside(t *testing.T) {
	f := newWiredFixture(t)
	if err := lantoken.Save(lanTokenPath(f.layout), lantoken.New()); err != nil {
		t.Fatal(err)
	}
	f.listenLAN = func(address string) (net.Listener, error) {
		t.Errorf("%s で待ち受けようとした", address)
		return nil, io.EOF
	}
	if _, err := f.start().events().next(); err != nil {
		t.Fatal(err)
	}
}

// フラグで外へ広げようとしても、トークンが無ければ起動しない。認証の無い --listen は、どうやっても外へ広げられない。
func TestAgentRefusesToListenOutside(t *testing.T) {
	dir := t.TempDir()
	inbox := filepath.Join(dir, "inbox")
	missing := filepath.Join(dir, "nai")
	tests := []struct {
		name     string
		args     []string
		wantCode int
		want     string
	}{
		{"すべてのアドレス", []string{"--listen", "0.0.0.0:0"}, exitUsage, "sudo pochi lan on"},
		{"すべてのアドレス (IPv6)", []string{"--listen", "[::]:0"}, exitUsage, "sudo pochi lan on"},
		{"アドレスを省く", []string{"--listen", ":0"}, exitUsage, "sudo pochi lan on"},
		{"LAN のアドレス", []string{"--listen", "192.0.2.1:0"}, exitUsage, "sudo pochi lan on"},
		{"トークンを渡しても --listen は広げない", []string{"--listen", "0.0.0.0:0", "--lan-token-file", missing}, exitUsage, "sudo pochi lan on"},
		{"--lan-listen にトークンが無い", []string{"--listen", "127.0.0.1:0", "--lan-listen", ":0", "--lan-token-file", missing}, exitError, "閲覧のトークンが無い"},
		{"--lan-listen の既定のトークンが無い", []string{"--listen", "127.0.0.1:0", "--lan-listen", ":0"}, exitError, "閲覧のトークンが無い"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// 断らなかったときにテストが止まらないよう、期限を切る
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			deps := agentDeps{pollInterval: time.Second, listenLAN: func(address string) (net.Listener, error) {
				t.Errorf("%s で待ち受けようとした", address)
				return nil, io.EOF
			}}
			deps.layout.SecretsDir = dir
			var stdout, stderr bytes.Buffer
			code := agentMain(ctx, deps, append([]string{"--hook-inbox", inbox}, tt.args...), &stdout, &stderr)
			if code != tt.wantCode {
				t.Errorf("終了コード = %d (stderr: %s)", code, stderr.String())
			}
			check(t, "stderr", stderr.String(), tt.want)
			check(t, "stdout", stdout.String(), "")
		})
	}
}

func TestLocalNamesAreCached(t *testing.T) {
	now := time.Unix(0, 0)
	calls := 0
	names := localNames(func() []string { calls++; return []string{fmt.Sprintf("mac-%d.local", calls)} }, func() time.Time { return now })
	for _, step := range []struct {
		after time.Duration
		want  string
	}{{0, "mac-1.local"}, {localNamesTTL - 1, "mac-1.local"}, {1, "mac-2.local"}, {0, "mac-2.local"}} {
		now = now.Add(step.after)
		if got := names(); !slices.Equal(got, []string{step.want}) {
			t.Errorf("%v のあと = %v、want %s", step.after, got, step.want)
		}
	}
}

// 別の端末向けの待ち受けは、この Mac の中の待ち受けより先に開く (仲間の名簿を渡すため。docs/decisions/0065)。
// そのあとで起動をやめるときは、開いた待ち受けも閉じる。
func TestAgentClosesLANWhenLocalFails(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	for _, tc := range []struct {
		name string
		args []string
		code int
	}{
		{"この Mac の中のポートがふさがっている", []string{"--listen", busy.Addr().String()}, exitError},
		{"誤ったオリジン", []string{"--listen", "127.0.0.1:0", "--allow-origin", "*"}, exitUsage},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newWiredFixture(t)
			f.machine.LANPort = 27700
			if err := machine.Save(f.layout.MachineFile, f.machine); err != nil {
				t.Fatal(err)
			}
			if err := lantoken.Save(lanTokenPath(f.layout), lantoken.New()); err != nil {
				t.Fatal(err)
			}
			var lanAddr string
			f.listenLAN = func(string) (net.Listener, error) {
				ln, err := net.Listen("tcp", "127.0.0.1:0")
				if err == nil {
					lanAddr = ln.Addr().String()
				}
				return ln, err
			}
			stderr := &lockedBuffer{}
			args := append([]string{"--hook-inbox", filepath.Join(f.layout.DataDir, "hooks", "inbox")}, tc.args...)
			if code := agentMain(context.Background(), f.deps(), args, io.Discard, stderr); code != tc.code {
				t.Fatalf("終了コード = %d、want %d\n%s", code, tc.code, stderr.String())
			}
			if lanAddr == "" {
				t.Fatalf("別の端末向けの待ち受けを開かなかった\n%s", stderr.String())
			}
			if conn, err := net.Dial("tcp", lanAddr); err == nil {
				conn.Close()
				t.Errorf("別の端末向けの待ち受け %s が開いたまま", lanAddr)
			}
			if strings.Contains(stderr.String(), "受け付けます") {
				t.Errorf("始めなかった閲覧を受け付けると記録した:\n%s", stderr.String())
			}
		})
	}
}
