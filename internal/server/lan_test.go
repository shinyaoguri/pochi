package server

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/shinyaoguri/pochi/internal/protocol"
)

const (
	testToken  = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	otherToken = "ZYXWVUTSRQPONMLKJIHGFEDCBA"
)

// lanFixture は、別の端末から見せるための待ち受けを 127.0.0.1 で動かしたもの
// (守り方は接続元がどこでも同じなので、テストでも実際に LAN へは公開しない)。
type lanFixture struct {
	*running
	mu    sync.Mutex
	token string
	now   time.Time
	logs  []string
}

func (f *lanFixture) setToken(token string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.token = token
}

func (f *lanFixture) advance(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.now = f.now.Add(d)
}

// startLAN は、別の端末向けの待ち受けを動かす。configure で LANOptions を書き換えられる。
func startLAN(t *testing.T, opts Options, configure ...func(*LANOptions)) *lanFixture {
	t.Helper()
	f := &lanFixture{token: testToken, now: t0}
	opts.LAN = &LANOptions{
		Token: func() string { f.mu.Lock(); defer f.mu.Unlock(); return f.token },
		Now:   func() time.Time { f.mu.Lock(); defer f.mu.Unlock(); return f.now },
		Names: func() []string { return []string{"Mac-Mini-1.local"} },
		Renderer: fstest.MapFS{
			"index.html":      {Data: []byte("<title>renderer</title>")},
			"peers.html":      {Data: []byte("<title>peers</title>")},
			"runtime/host.js": {Data: []byte("export {}")},
			"builtin/a.png":   {Data: []byte("png")},
		},
	}
	for _, c := range configure {
		c(opts.LAN)
	}
	opts.Logf = func(format string, args ...any) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.logs = append(f.logs, fmt.Sprintf(format, args...))
	}
	f.running = start(t, opts)
	return f
}

// login は POST /login を送る。headers は既定の Content-Type と Origin を上書きする (空文字列なら付けない)。
func (f *lanFixture) login(body string, headers map[string]string) *http.Response {
	f.t.Helper()
	all := map[string]string{"Content-Type": "application/json", "Origin": "http://" + f.addr}
	for k, v := range headers {
		all[k] = v
	}
	req, err := http.NewRequest(http.MethodPost, "http://"+f.addr+"/login", strings.NewReader(body))
	if err != nil {
		f.t.Fatal(err)
	}
	for k, v := range all {
		if v != "" {
			req.Header.Set(k, v)
		}
	}
	resp, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		f.t.Fatal(err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	return resp
}

// cookie は、正しいトークンを渡して受け取った Cookie を、Cookie ヘッダーの形で返す。
func (f *lanFixture) cookie() string {
	f.t.Helper()
	f.mu.Lock()
	token := f.token
	f.mu.Unlock()
	resp := f.login(`{"token":"`+token+`"}`, nil)
	if resp.StatusCode != http.StatusNoContent || len(resp.Cookies()) != 1 {
		f.t.Fatalf("POST /login = %d、Cookie %v", resp.StatusCode, resp.Cookies())
	}
	c := resp.Cookies()[0]
	return c.Name + "=" + c.Value
}

// 認証の無い相手には、トークンを Cookie に替えるページのほかは何も見せない。
func TestLANRequiresCookie(t *testing.T) {
	display := filepath.Join(displayTree(t), "display")
	f := startLAN(t, Options{DisplayDir: func() string { return display }})
	protected := []string{"/v1/state", "/v1/events", "/v1/display/display.json", "/v1/display/nai.json",
		"/runtime/host.js", "/builtin/a.png", "/nai", "/?debug", "/peers.html",
		protocol.PeersPath, protocol.PeerEventsPath, "/peers/mac-mini-2/v1/display/display.json"}
	bad := map[string]string{
		"Cookie なし":   "",
		"でたらめ":        cookieName + "=abc",
		"トークンそのもの":    cookieName + "=" + testToken,
		"署名が空":        cookieName + "=" + fmt.Sprint(t0.Unix()) + ".",
		"別のトークンの署名":   cookieName + "=" + fmt.Sprint(t0.Unix()) + "." + cookieSignature(otherToken, fmt.Sprint(t0.Unix())),
		"空のトークンの署名":   cookieName + "=" + fmt.Sprint(t0.Unix()) + "." + cookieSignature("", fmt.Sprint(t0.Unix())),
		"時刻だけ書き換えた":   cookieName + "=" + fmt.Sprint(t0.Unix()+1) + "." + cookieSignature(testToken, fmt.Sprint(t0.Unix())),
		"署名は正しいが数でない": cookieName + "=abc." + cookieSignature(testToken, "abc"),
	}
	for name, cookie := range bad {
		for _, path := range protected {
			headers := map[string]string{}
			if cookie != "" {
				headers["Cookie"] = cookie
			}
			resp, body := f.get(path, headers)
			want := http.StatusUnauthorized
			if path == "/?debug" || path == "/peers.html" {
				want = http.StatusSeeOther
			}
			if resp.StatusCode != want || strings.Contains(body, "machine") || strings.Contains(body, "shiba") {
				t.Errorf("%s: GET %s = %d %q", name, path, resp.StatusCode, body)
			}
			if resp.Header.Get("Cache-Control") != "no-store" {
				t.Errorf("%s: GET %s の Cache-Control = %q", name, path, resp.Header.Get("Cache-Control"))
			}
			if want == http.StatusSeeOther && resp.Header.Get("Location") != "/login" {
				t.Errorf("%s: 行き先 = %q", name, resp.Header.Get("Location"))
			}
		}
	}

	cookie := map[string]string{"Cookie": f.cookie()}
	for _, path := range []string{"/v1/state", "/runtime/host.js", "/builtin/a.png", "/?agent=%2F"} {
		if resp, _ := f.get(path, cookie); resp.StatusCode != http.StatusOK {
			t.Errorf("Cookie あり: GET %s = %d", path, resp.StatusCode)
		}
	}
	// display/ の HTML は、renderer と同じオリジンから配っても動かさせない
	if resp, _ := f.get("/v1/display/page.html", cookie); !strings.HasPrefix(resp.Header.Get("Content-Security-Policy"), "sandbox") {
		t.Errorf("display/ の HTML の CSP = %q", resp.Header.Get("Content-Security-Policy"))
	}
	if resp, _ := f.get("/v1/display/../../secret.txt", cookie); resp.StatusCode != http.StatusNotFound {
		t.Errorf("display/ の外 = %d", resp.StatusCode)
	}
	if resp, body := f.get("/v1/display/display.json", cookie); resp.StatusCode != http.StatusOK || !strings.Contains(body, "shiba") {
		t.Errorf("Cookie あり: display.json = %d %q", resp.StatusCode, body)
	}
}

// トークンが無ければ (消された・読めない)、何を渡されても通さない。
func TestLANWithoutTokenLetsNobodyIn(t *testing.T) {
	f := startLAN(t, Options{})
	old := f.cookie()
	f.setToken("")
	for _, body := range []string{`{"token":""}`, `{}`, `{"token":"` + testToken + `"}`} {
		if resp := f.login(body, nil); resp.StatusCode != http.StatusUnauthorized || len(resp.Cookies()) != 0 {
			t.Errorf("POST /login %s = %d、Cookie %v", body, resp.StatusCode, resp.Cookies())
		}
	}
	issued := fmt.Sprint(t0.Unix())
	for _, cookie := range []string{old, cookieName + "=" + issued + "." + cookieSignature("", issued)} {
		if resp, _ := f.get("/v1/state", map[string]string{"Cookie": cookie}); resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("GET /v1/state = %d", resp.StatusCode)
		}
	}
}

func TestLANLogin(t *testing.T) {
	f := startLAN(t, Options{})
	good := `{"token":"` + testToken + `"}`
	tests := []struct {
		name, body string
		headers    map[string]string
		want       int
	}{
		{"正しい", good, nil, http.StatusNoContent},
		{"charset 付き", good, map[string]string{"Content-Type": "application/json; charset=utf-8"}, http.StatusNoContent},
		{"Origin を送らない (curl)", good, map[string]string{"Origin": ""}, http.StatusNoContent},
		{"違うトークン", `{"token":"` + otherToken + `"}`, nil, http.StatusUnauthorized},
		{"途中まで", `{"token":"` + testToken[:25] + `"}`, nil, http.StatusUnauthorized},
		{"余分が付いている", `{"token":"` + testToken + `A"}`, nil, http.StatusUnauthorized},
		{"JSON でない", testToken, nil, http.StatusBadRequest},
		{"型が違う", `{"token":1}`, nil, http.StatusBadRequest},
		{"大きすぎる", `{"token":"` + strings.Repeat("A", maxLoginBody) + `"}`, nil, http.StatusRequestEntityTooLarge},
		{"フォーム", "token=" + testToken, map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, http.StatusUnsupportedMediaType},
		{"text/plain のフォーム", good, map[string]string{"Content-Type": "text/plain"}, http.StatusUnsupportedMediaType},
		{"Content-Type なし", good, map[string]string{"Content-Type": ""}, http.StatusUnsupportedMediaType},
		{"よそのサイトから", good, map[string]string{"Origin": "http://evil.example"}, http.StatusForbidden},
		{"sandbox の iframe から", good, map[string]string{"Origin": "null"}, http.StatusForbidden},
		{"同じホストの別のポートから", good, map[string]string{"Origin": "http://127.0.0.1:8080"}, http.StatusForbidden},
		{"別のオリジン", good, map[string]string{"Origin": "http://localhost:8080"}, http.StatusForbidden},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp := f.login(tt.body, tt.headers)
			if resp.StatusCode != tt.want {
				t.Fatalf("POST /login = %d、want %d", resp.StatusCode, tt.want)
			}
			if ok := len(resp.Cookies()) == 1; ok != (tt.want == http.StatusNoContent) {
				t.Errorf("Cookie = %v", resp.Cookies())
			}
			if resp.Header.Get("Access-Control-Allow-Origin") != "" {
				t.Error("CORS のヘッダーを返した")
			}
		})
	}
	f.mu.Lock()
	logs := strings.Join(f.logs, "\n")
	f.mu.Unlock()
	if strings.Count(logs, "合わないトークン") != 1 || strings.Contains(logs, otherToken) || strings.Contains(logs, testToken) {
		t.Errorf("記録 (続けて失敗しても 1 回だけで、トークンは書かない) = %q", logs)
	}
}

func TestLANCookieAttributes(t *testing.T) {
	f := startLAN(t, Options{})
	c := f.login(`{"token":"`+testToken+`"}`, nil).Cookies()[0]
	if !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || c.Path != "/" || c.Domain != "" || c.MaxAge != int(cookieLife/time.Second) {
		t.Errorf("Cookie の属性 = %+v", c)
	}
	if strings.Contains(c.Value, testToken) {
		t.Error("Cookie にトークンそのものが入っている")
	}
}

// Cookie は期限で切れ、使っている間は延びる。
func TestLANCookieExpiryAndRenewal(t *testing.T) {
	f := startLAN(t, Options{})
	cookie := map[string]string{"Cookie": f.cookie()}
	if resp, _ := f.get("/", cookie); len(resp.Cookies()) != 0 {
		t.Error("出したばかりの Cookie を出し直した")
	}
	f.advance(cookieLife - time.Second)
	if resp, _ := f.get("/runtime/host.js", cookie); resp.StatusCode != http.StatusOK || len(resp.Cookies()) != 0 {
		t.Errorf("期限の直前 = %d、Cookie %v", resp.StatusCode, resp.Cookies())
	}
	resp, _ := f.get("/", cookie)
	if len(resp.Cookies()) != 1 {
		t.Fatalf("開いたときに Cookie を出し直さない (%d)", resp.StatusCode)
	}
	renewed := map[string]string{"Cookie": cookieName + "=" + resp.Cookies()[0].Value}
	if s := f.events(cookie); len(s.resp.Cookies()) != 1 {
		t.Error("SSE をつないだときに Cookie を出し直さない")
	}
	f.advance(time.Second)
	if resp, _ := f.get("/v1/state", cookie); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("期限の切れた Cookie = %d", resp.StatusCode)
	}
	if resp, _ := f.get("/v1/state", renewed); resp.StatusCode != http.StatusOK {
		t.Errorf("出し直した Cookie = %d", resp.StatusCode)
	}
}

// トークンを作り直すと、古い Cookie も、開いたままの SSE も、起こし直さずに効かなくなる。
func TestLANRenewedTokenRevokesEverything(t *testing.T) {
	for name, next := range map[string]string{"作り直した": otherToken, "消した": ""} {
		t.Run(name, func(t *testing.T) {
			f := startLAN(t, Options{})
			old := map[string]string{"Cookie": f.cookie()}
			s := f.events(old)
			s.snapshot()
			f.model.SetMachine("before", "")
			if got := s.snapshot().Machine.ID; got != "before" {
				t.Fatalf("machine.id = %q", got)
			}

			f.setToken(next)
			f.model.SetMachine("after", "")
			if _, data, _, err := s.next(); err == nil {
				t.Errorf("古い接続に送った: %s", data)
			}
			if resp, _ := f.get("/v1/state", old); resp.StatusCode != http.StatusUnauthorized {
				t.Errorf("古い Cookie = %d", resp.StatusCode)
			}
			if next == "" {
				return
			}
			if resp, _ := f.get("/v1/state", map[string]string{"Cookie": f.cookie()}); resp.StatusCode != http.StatusOK {
				t.Errorf("新しい Cookie = %d", resp.StatusCode)
			}
		})
	}
}

// 何も変わらないままでも、keep-alive のたびに確かめて切る。
func TestLANRevokedStreamClosesOnKeepAlive(t *testing.T) {
	ticks := make(chan time.Time)
	f := startLAN(t, Options{NewTicker: func(time.Duration) (<-chan time.Time, func()) { return ticks, func() {} }})
	s := f.events(map[string]string{"Cookie": f.cookie()})
	s.snapshot()
	f.setToken(otherToken)
	ticks <- t0
	if _, _, comment, err := s.next(); err == nil {
		t.Errorf("古い接続に送った: %q", comment)
	}
}

// よそのオリジンのページからは、Cookie が付いていても読ませない。同じオリジンは、名乗られても断らない。
func TestLANOrigin(t *testing.T) {
	f := startLAN(t, Options{AllowedOrigins: []string{"http://localhost:8080", "http://localhost:5173"}})
	cookie := f.cookie()
	for origin, want := range map[string]int{
		"http://" + f.addr:      http.StatusOK,
		"https://" + f.addr:     http.StatusForbidden,
		"http://127.0.0.1:8080": http.StatusForbidden,
		"http://localhost:5173": http.StatusForbidden,
		"http://localhost:8080": http.StatusForbidden,
		"null":                  http.StatusForbidden,
	} {
		resp, _ := f.get("/v1/state", map[string]string{"Cookie": cookie, "Origin": origin})
		if resp.StatusCode != want || resp.Header.Get("Access-Control-Allow-Origin") != "" {
			t.Errorf("Origin %s = %d、ACAO %q", origin, resp.StatusCode, resp.Header.Get("Access-Control-Allow-Origin"))
		}
	}
}

func TestLANHost(t *testing.T) {
	f := startLAN(t, Options{})
	cookie := f.cookie()
	_, port, _ := net.SplitHostPort(f.addr)
	tests := []struct {
		host string
		want bool
	}{
		{"127.0.0.1:" + port, true}, {"localhost:" + port, true},
		{"mac-mini-1.local:" + port, true}, {"MAC-MINI-1.LOCAL:" + port, true},
		{"evil.example:" + port, false}, {"mac-mini-1.local.evil.example:" + port, false}, {"mac-mini-2.local:" + port, false},
		{"192.0.2.1:" + port, false}, // この接続が届いたアドレスではない
		{"mac-mini-1.local", false}, {"mac-mini-1.local:1", false}, {"", false},
	}
	for _, tt := range tests {
		for _, path := range []string{"/login", "/v1/state"} {
			resp, _ := f.get(path, map[string]string{"Host": tt.host, "Cookie": cookie})
			if got := resp.StatusCode == http.StatusOK; got != tt.want || (!got && resp.StatusCode/100 != 4) {
				t.Errorf("Host %q で GET %s = %d", tt.host, path, resp.StatusCode)
			}
		}
	}
}

// 待ち受けが LAN のアドレスで受けた接続の Host。実際には公開せずに、届いたアドレスだけを差し替えて確かめる。
func TestLANHostByLocalAddress(t *testing.T) {
	l := &lan{LANOptions: LANOptions{Names: func() []string { return []string{"mac-mini-1.local", ""} }}}
	tests := []struct {
		name  string
		local net.TCPAddr
		host  string
		want  bool
	}{
		{"IPv4", net.TCPAddr{IP: net.IPv4(192, 168, 1, 5), Port: 27625}, "192.168.1.5:27625", true},
		{"別のインターフェースのアドレス", net.TCPAddr{IP: net.IPv4(192, 168, 1, 5), Port: 27625}, "10.0.0.5:27625", false},
		{"LAN で受けた接続に localhost", net.TCPAddr{IP: net.IPv4(192, 168, 1, 5), Port: 27625}, "localhost:27625", false},
		{"名前", net.TCPAddr{IP: net.IPv4(192, 168, 1, 5), Port: 27625}, "mac-mini-1.local:27625", true},
		{"名前が空", net.TCPAddr{IP: net.IPv4(192, 168, 1, 5), Port: 27625}, ":27625", false},
		{"IPv6", net.TCPAddr{IP: net.ParseIP("2001:db8::5"), Port: 27625}, "[2001:db8::5]:27625", true},
		{"リンクローカル (ゾーンなし)", net.TCPAddr{IP: net.ParseIP("fe80::5"), Port: 27625, Zone: "en0"}, "[fe80::5]:27625", true},
		{"リンクローカル (ゾーンあり)", net.TCPAddr{IP: net.ParseIP("fe80::5"), Port: 27625, Zone: "en0"}, "[fe80::5%25en0]:27625", true},
		{"80 番はポートを省ける", net.TCPAddr{IP: net.ParseIP("2001:db8::5"), Port: 80}, "[2001:db8::5]", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r.Host = tt.host
			if l.hostAllowed(r) {
				t.Error("どこに届いた接続かが分からないのに通した")
			}
			r = r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, &tt.local))
			if got := l.hostAllowed(r); got != tt.want {
				t.Errorf("Host %q = %v", tt.host, got)
			}
		})
	}
}

func TestLANMethods(t *testing.T) {
	f := startLAN(t, Options{})
	cookie := f.cookie()
	for _, tt := range []struct{ method, path, allow string }{
		{"POST", "/", "GET, HEAD"}, {"POST", "/v1/state", "GET, HEAD"}, {"DELETE", "/v1/state", "GET, HEAD"},
		{"OPTIONS", "/v1/state", "GET, HEAD"}, {"PUT", "/login", "GET, HEAD, POST"}, {"OPTIONS", "/login", "GET, HEAD, POST"},
	} {
		resp := f.request(tt.method, tt.path, map[string]string{"Cookie": cookie})
		if resp.StatusCode != http.StatusMethodNotAllowed || resp.Header.Get("Allow") != tt.allow {
			t.Errorf("%s %s = %d、Allow %q", tt.method, tt.path, resp.StatusCode, resp.Header.Get("Allow"))
		}
	}
}

func TestLANLoginPage(t *testing.T) {
	f := startLAN(t, Options{})
	for path, contentType := range map[string]string{
		"/login": "text/html; charset=utf-8", "/login.js": "text/javascript; charset=utf-8", "/login.css": "text/css; charset=utf-8",
	} {
		resp, body := f.get(path, nil)
		if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != contentType || body == "" {
			t.Errorf("GET %s = %d %s", path, resp.StatusCode, resp.Header.Get("Content-Type"))
		}
		if resp.Header.Get("Content-Security-Policy") != loginCSP || resp.Header.Get("Referrer-Policy") != "no-referrer" {
			t.Errorf("GET %s のヘッダー = %v", path, resp.Header)
		}
	}
}

func TestLANRenderer(t *testing.T) {
	f := startLAN(t, Options{})
	cookie := f.cookie()
	get := func(path string, extra ...string) (*http.Response, string) {
		headers := map[string]string{"Cookie": cookie}
		for i := 0; i+1 < len(extra); i += 2 {
			headers[extra[i]] = extra[i+1]
		}
		return f.get(path, headers)
	}

	// 読み先の指定が無い入口は、この Mac と仲間を並べる一覧のページへ送る (docs/decisions/0064)
	for _, path := range []string{"/", "/index.html", "/?debug=1"} {
		resp, _ := get(path)
		if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/peers.html" || resp.Header.Get("Cache-Control") != "no-store" {
			t.Errorf("GET %s = %d → %q", path, resp.StatusCode, resp.Header.Get("Location"))
		}
	}
	// 読み先を付ければ、今までどおり 1 台分の renderer
	for _, path := range []string{"/?agent=%2F", "/index.html?agent=%2F&source=parent"} {
		resp, body := get(path)
		if resp.StatusCode != http.StatusOK || body != "<title>renderer</title>" || resp.Header.Get("Content-Type") != "text/html; charset=utf-8" {
			t.Errorf("GET %s = %d %q %q", path, resp.StatusCode, resp.Header.Get("Content-Type"), body)
		}
	}
	resp, body := get("/peers.html")
	if resp.StatusCode != http.StatusOK || body != "<title>peers</title>" {
		t.Errorf("GET /peers.html = %d %q", resp.StatusCode, body)
	}
	// 一覧のページが、同じオリジンの renderer を iframe に並べられる。よそのページの中には入れさせない
	csp := resp.Header.Get("Content-Security-Policy")
	if csp != rendererCSP || !strings.Contains(csp, "frame-ancestors 'self'") || !strings.Contains(csp, "frame-src 'self'") {
		t.Errorf("CSP = %q", csp)
	}

	resp, _ = get("/runtime/host.js")
	if resp.Header.Get("Content-Type") != "text/javascript; charset=utf-8" || resp.Header.Get("X-Content-Type-Options") != "nosniff" ||
		resp.Header.Get("Cache-Control") != "private, no-cache" {
		t.Errorf("host.js のヘッダー = %v", resp.Header)
	}
	if resp, _ := get("/runtime/host.js", "If-None-Match", resp.Header.Get("ETag")); resp.StatusCode != http.StatusNotModified {
		t.Errorf("変わっていないファイル = %d", resp.StatusCode)
	}

	// 配るのは、渡したファイルだけ
	for _, path := range []string{"/../index.html", "/runtime/../index.html", "/runtime/%2e%2e/index.html", "/runtime%2f..%2f..%2fetc/passwd",
		"/../../../../etc/passwd", "//index.html", "/runtime", "/runtime/", "/runtime\\host.js", "/nai.js", "/v1/", "/v1/display/../../index.html"} {
		if resp, body := get(path); resp.StatusCode != http.StatusNotFound {
			t.Errorf("GET %s = %d %q", path, resp.StatusCode, body)
		}
	}
}

// LAN の側で SSE の枠を使い切っても、この Mac の中の表示には影響しない (数えるのは待ち受けごと)。
func TestLANStreamsAreCountedSeparately(t *testing.T) {
	f := startLAN(t, Options{MaxEventClients: 1})
	local := start(t, Options{MaxEventClients: 1})
	cookie := map[string]string{"Cookie": f.cookie()}
	f.events(cookie).snapshot()
	if resp, _ := f.get("/v1/events", cookie); resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("2 本目 = %d", resp.StatusCode)
	}
	local.events(nil).snapshot()
}

func TestLimitConns(t *testing.T) {
	inner, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ln := limitConns(inner, 1)
	defer ln.Close()
	accepted := make(chan net.Conn, 4)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			accepted <- conn
		}
	}()
	dial := func() net.Conn {
		conn, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.Close() })
		return conn
	}
	dial()
	first := <-accepted
	// 枠を超えた接続は、何も返さずに閉じられる
	over := dial()
	over.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := over.Read(make([]byte, 1)); err == nil || isTimeout(err) {
		t.Errorf("枠を超えた接続を閉じない: %v", err)
	}
	// 2 回閉じても、空く枠は 1 つ
	first.Close()
	first.Close()
	dial()
	<-accepted
	over = dial()
	over.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := over.Read(make([]byte, 1)); err == nil || isTimeout(err) {
		t.Errorf("枠を超えた接続を閉じない: %v", err)
	}
}

// LAN の待ち受けは、接続の数を抑えて動く。
func TestLANServeLimitsConns(t *testing.T) {
	srv, err := New(Options{Source: noSource{}, LAN: &LANOptions{
		Token: func() string { return testToken }, Renderer: fstest.MapFS{"index.html": {}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	srv.lan.maxConns = 0
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ctx, ln) }()
	if resp, err := http.Get("http://" + ln.Addr().String() + "/login"); err == nil {
		resp.Body.Close()
		t.Errorf("枠が無いのに答えた: %d", resp.StatusCode)
	}
	stop()
	if err := <-done; err != nil {
		t.Error(err)
	}
}

func isTimeout(err error) bool {
	ne, ok := err.(net.Error)
	return ok && ne.Timeout()
}

func TestNewRejectsBadLANOptions(t *testing.T) {
	token := func() string { return testToken }
	for name, opts := range map[string]LANOptions{
		"トークンの出どころが無い":   {Renderer: fstest.MapFS{"index.html": {}}},
		"renderer が無い":   {Token: token},
		"index.html が無い": {Token: token, Renderer: fstest.MapFS{"main.js": {}}},
		"renderer を読めない": {Token: token, Renderer: brokenFS{}},
	} {
		if _, err := New(Options{Source: noSource{}, LAN: &opts}); err == nil {
			t.Errorf("%s: 誤りにならない", name)
		}
	}
}

type brokenFS struct{}

func (brokenFS) Open(string) (fs.File, error) { return nil, fs.ErrPermission }

type noSource struct{}

func (noSource) Snapshot() protocol.Snapshot          { return protocol.Snapshot{} }
func (noSource) Subscribe() (<-chan struct{}, func()) { return nil, func() {} }

// Cookie を確かめてから延ばすまでの間にトークンが作り直されても、新しいトークンの Cookie を古い相手に渡さない。
func TestLANRenewalDoesNotOutliveTokenChange(t *testing.T) {
	issued := fmt.Sprint(t0.Unix())
	for _, path := range []string{"/", eventsPath} {
		t.Run(path, func(t *testing.T) {
			calls := 0
			srv, err := New(Options{Source: noSource{}, LAN: &LANOptions{
				// 最初に読んだあとで作り直された
				Token: func() string {
					if calls++; calls == 1 {
						return testToken
					}
					return otherToken
				},
				Now:      func() time.Time { return t0.Add(2 * cookieRenewAfter) },
				Renderer: fstest.MapFS{"index.html": {}},
			}})
			if err != nil {
				t.Fatal(err)
			}
			local := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 27625}
			r := httptest.NewRequest(http.MethodHead, path, nil)
			r.Host = local.String()
			r.AddCookie(&http.Cookie{Name: cookieName, Value: issued + "." + cookieSignature(testToken, issued)})
			w := httptest.NewRecorder()
			srv.Handler(local).ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, local)))

			cookies := w.Result().Cookies()
			if len(cookies) != 1 {
				t.Fatalf("応答 %d、Cookie %v", w.Code, cookies)
			}
			at, signature, _ := strings.Cut(cookies[0].Value, ".")
			if signature != cookieSignature(testToken, at) {
				t.Error("確かめたのとは別のトークンで Cookie を作った")
			}
		})
	}
}

// 判定 (#248) は、この Mac の中の pochi setup のためのもので、別の端末には見せない。
func TestLANDoesNotServeActivity(t *testing.T) {
	f := startLAN(t, Options{Activity: func(string) string { return "busy" }})
	cookie := map[string]string{"Cookie": f.cookie()}
	if resp, body := f.get(ActivityPath+"?runner=a", cookie); resp.StatusCode != http.StatusNotFound || strings.Contains(body, "busy") {
		t.Errorf("Cookie あり: GET %s = %d %q", ActivityPath, resp.StatusCode, body)
	}
}

// おやつをあげられるのは、入っている相手の、このページからだけ。
func TestLANTreat(t *testing.T) {
	var wait time.Duration
	given := 0
	f := startLAN(t, Options{Treat: func() time.Duration { given++; return wait }})
	post := func(headers map[string]string) *http.Response {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, "http://"+f.addr+TreatPath, nil)
		if err != nil {
			t.Fatal(err)
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp
	}
	cookie := f.cookie()
	for name, headers := range map[string]map[string]string{
		"Cookie が無い": {},
		"違う Cookie":  {"Cookie": cookieName + "=1.x"},
		"よそのページから":   {"Cookie": cookie, "Origin": "http://evil.example"},
	} {
		if resp := post(headers); resp.StatusCode != http.StatusUnauthorized && resp.StatusCode != http.StatusForbidden {
			t.Errorf("%s = %d", name, resp.StatusCode)
		}
	}
	if given != 0 {
		t.Fatal("断った相手のおやつを受け付けた")
	}
	ok := map[string]string{"Cookie": cookie, "Origin": "http://" + f.addr}
	if resp := post(ok); resp.StatusCode != http.StatusNoContent || given != 1 {
		t.Errorf("おやつ = %d (%d 回)", resp.StatusCode, given)
	}
	wait = 1500 * time.Millisecond
	if resp := post(ok); resp.StatusCode != http.StatusTooManyRequests || resp.Header.Get("Retry-After") != "2" {
		t.Errorf("間隔が空いていない = %d %v", resp.StatusCode, resp.Header)
	}
	if resp, _ := f.get(TreatPath, ok); resp.StatusCode != http.StatusNotFound || given != 2 {
		t.Errorf("GET = %d (%d 回)", resp.StatusCode, given)
	}
	f.setToken(otherToken)
	if resp := post(ok); resp.StatusCode != http.StatusUnauthorized || given != 2 {
		t.Errorf("トークンを作り直したあと = %d", resp.StatusCode)
	}
}
