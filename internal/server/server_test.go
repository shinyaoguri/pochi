package server

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shinyaoguri/pochi/internal/jobhook"
	"github.com/shinyaoguri/pochi/internal/protocol"
	"github.com/shinyaoguri/pochi/internal/protocol/schematest"
	"github.com/shinyaoguri/pochi/internal/state"
)

var t0 = time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)

// clock は手で進める時計。
type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *clock) set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = t
}

// spy は、Snapshot が呼ばれるたびに calls へ知らせる Source。サーバーが通知を処理し終えたことを、待たずに確かめるのに使う。
type spy struct {
	Source
	calls chan struct{}
}

func (s *spy) Snapshot() protocol.Snapshot {
	snap := s.Source.Snapshot()
	select {
	case s.calls <- struct{}{}:
	default:
	}
	return snap
}

// running は、空きポートで動かしたサーバー。
type running struct {
	t      *testing.T
	srv    *Server
	addr   string
	model  *state.Model
	spy    *spy
	clock  *clock
	schema *schematest.Schema
	stop   context.CancelFunc
	done   chan error
}

// start は 127.0.0.1 の空きポートでサーバーを動かす。テストが終わると止める。
func start(t *testing.T, opts Options) *running {
	t.Helper()
	c := &clock{now: t0}
	model := state.New(state.Options{Now: c.Now})
	model.SetSync(protocol.Sync{Status: protocol.SyncOK})
	source := &spy{Source: model, calls: make(chan struct{}, 1024)}
	opts.Source = source
	srv, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	r := &running{
		t: t, srv: srv, addr: ln.Addr().String(), model: model, spy: source, clock: c, schema: schematest.LoadSnapshot(t),
		stop: stop, done: make(chan error, 1),
	}
	go func() { r.done <- srv.Serve(ctx, ln) }()
	t.Cleanup(func() {
		stop()
		<-r.done
	})
	return r
}

// request は 1 つのリクエストを、書いたとおりの target と Host で送る (http.Client はパスや Host を整えてしまうため)。
func (r *running) request(method, target string, headers map[string]string) *http.Response {
	r.t.Helper()
	conn, err := net.Dial("tcp", r.addr)
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(func() { conn.Close() })
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s HTTP/1.1\r\n", method, target)
	if _, ok := headers["Host"]; !ok {
		fmt.Fprintf(&b, "Host: %s\r\n", r.addr)
	}
	for k, v := range headers {
		fmt.Fprintf(&b, "%s: %s\r\n", k, v)
	}
	b.WriteString("Connection: close\r\n\r\n")
	if _, err := io.WriteString(conn, b.String()); err != nil {
		r.t.Fatal(err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: method})
	if err != nil {
		r.t.Fatalf("%s %s: 応答を読めない: %v", method, target, err)
	}
	return resp
}

func (r *running) get(target string, headers map[string]string) (*http.Response, string) {
	r.t.Helper()
	resp := r.request(http.MethodGet, target, headers)
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		r.t.Fatal(err)
	}
	return resp, string(body)
}

// stream は SSE の接続。
type stream struct {
	t    *testing.T
	r    *running
	conn net.Conn
	br   *bufio.Reader
	resp *http.Response
}

func (r *running) events(headers map[string]string) *stream {
	r.t.Helper()
	return r.eventsAt(eventsPath, headers)
}

// eventsAt は path の SSE につなぐ。
func (r *running) eventsAt(path string, headers map[string]string) *stream {
	r.t.Helper()
	conn, err := net.Dial("tcp", r.addr)
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(func() { conn.Close() })
	var b strings.Builder
	fmt.Fprintf(&b, "GET %s HTTP/1.1\r\nHost: %s\r\nAccept: text/event-stream\r\n", path, r.addr)
	for k, v := range headers {
		fmt.Fprintf(&b, "%s: %s\r\n", k, v)
	}
	b.WriteString("\r\n")
	if _, err := io.WriteString(conn, b.String()); err != nil {
		r.t.Fatal(err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		r.t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		r.t.Fatalf("GET %s = %d", path, resp.StatusCode)
	}
	return &stream{t: r.t, r: r, conn: conn, br: bufio.NewReader(resp.Body), resp: resp}
}

// next は次の 1 かたまり (空行まで) を読む。イベントなら event と data を、コメント行なら comment を返す。
func (s *stream) next() (event, data, comment string, err error) {
	for {
		line, err := s.br.ReadString('\n')
		if err != nil {
			return "", "", "", err
		}
		line = strings.TrimSuffix(line, "\n")
		switch {
		case line == "":
			return event, data, comment, nil
		case strings.HasPrefix(line, ":"):
			comment = line
		case strings.HasPrefix(line, "event: "):
			event = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: "):
			if data != "" {
				s.t.Fatalf("data が複数行に分かれている: %q", line)
			}
			data = strings.TrimPrefix(line, "data: ")
		default:
			s.t.Fatalf("SSE として読めない行: %q", line)
		}
	}
}

// snapshot は次のイベントを snapshot として読む。スキーマに合うことも確かめる。
func (s *stream) snapshot() protocol.Snapshot {
	s.t.Helper()
	event, data, comment, err := s.next()
	if err != nil {
		s.t.Fatalf("イベントを読めない: %v", err)
	}
	if event != "snapshot" || comment != "" {
		s.t.Fatalf("event = %q, comment = %q, data = %q", event, comment, data)
	}
	if problems := s.r.schema.ValidateStrict([]byte(data)); len(problems) > 0 {
		s.t.Fatalf("送ったメッセージがスキーマに合わない: %s\n  %s", data, strings.Join(problems, "\n  "))
	}
	var snap protocol.Snapshot
	if err := json.Unmarshal([]byte(data), &snap); err != nil {
		s.t.Fatal(err)
	}
	return snap
}

func started(runner string, run int64, at time.Time) jobhook.Event {
	return jobhook.Event{
		Kind: jobhook.Started, At: at, Runner: runner, Repo: "mylab/paper", Workflow: "build",
		RunID: run, RunAttempt: 1, JobKey: "latex", Actor: "alice", EventName: "push", Ref: "main",
	}
}

func TestState(t *testing.T) {
	r := start(t, Options{})
	r.model.SetMachine("mac-mini-1", "ぽち 1 号")
	r.model.SetHost(&protocol.Host{CPU: 0.5, Mem: 0.25, Thermal: protocol.ThermalNominal})

	resp, body := r.get(statePath, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if got := resp.Header.Get("Content-Type"); got != "application/json; charset=utf-8" {
		t.Errorf("Content-Type = %q", got)
	}
	if got := resp.Header.Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q", got)
	}
	if got := resp.Header.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("X-Content-Type-Options = %q", got)
	}
	if problems := r.schema.ValidateStrict([]byte(body)); len(problems) > 0 {
		t.Fatalf("スキーマに合わない: %s\n  %s", body, strings.Join(problems, "\n  "))
	}
	want := `{"type":"snapshot","v":1,"machine":{"id":"mac-mini-1","displayName":"ぽち 1 号"},"state":"idle","runners":[],"recent":[],` +
		`"host":{"cpu":0.5,"mem":0.25,"thermal":"nominal"},"sync":{"status":"ok","revision":null,"checkedAt":null},"doctor":null,"agent":null,"runnerList":null}` + "\n"
	if body != want {
		t.Errorf("本文:\n got %s\nwant %s", body, want)
	}

	head := r.request(http.MethodHead, statePath, nil)
	if head.StatusCode != http.StatusOK || head.ContentLength != int64(len(want)) {
		t.Errorf("HEAD: status = %d, Content-Length = %d", head.StatusCode, head.ContentLength)
	}
}

// 完了条件: 接続直後に snapshot が届き、状態変化で更新される。
func TestEventsSendSnapshotOnConnectAndOnChange(t *testing.T) {
	r := start(t, Options{})
	s := r.events(nil)
	if got := s.resp.Header.Get("Content-Type"); got != "text/event-stream" {
		t.Errorf("Content-Type = %q", got)
	}

	first := s.snapshot()
	if first.State != protocol.Idle || len(first.Runners) != 0 {
		t.Fatalf("最初の snapshot = %+v", first)
	}

	r.clock.set(t0.Add(time.Second))
	r.model.ApplyHookEvents([]jobhook.Event{started("r1", 1, t0.Add(time.Second))})
	second := s.snapshot()
	if second.State != protocol.PickingUp || len(second.Runners) != 1 || second.Runners[0].Job == nil || second.Runners[0].Job.Actor != "alice" {
		t.Fatalf("ジョブを受け取ったあとの snapshot = %+v", second)
	}

	// 中身が変わらない通知では送らない。次に届くのは、次に中身が変わったときの snapshot
	for len(r.spy.calls) > 0 {
		<-r.spy.calls
	}
	r.model.ApplyRunners(r.clock.Now(), nil)
	// サーバーが通知を受けて snapshot を読むのを待ってから、次の変化を起こす (通知が 1 つにまとまらないようにする)
	<-r.spy.calls
	r.model.SetHost(&protocol.Host{CPU: 0.9, Mem: 0.5, Thermal: protocol.ThermalSerious})
	third := s.snapshot()
	if third.Host == nil || third.Host.CPU != 0.9 {
		t.Fatalf("同じ中身の snapshot を送り直している: %+v", third)
	}

	// あとからつないだクライアントにも、最初に現在の snapshot が届く
	late := r.events(nil).snapshot()
	if late.Host == nil || late.Host.CPU != 0.9 || late.State != protocol.PickingUp {
		t.Fatalf("あとからつないだクライアントの最初の snapshot = %+v", late)
	}
}

func TestEventsKeepAlive(t *testing.T) {
	ticks := make(chan time.Time)
	var asked time.Duration
	r := start(t, Options{
		KeepAlive: 7 * time.Second,
		NewTicker: func(d time.Duration) (<-chan time.Time, func()) {
			asked = d
			return ticks, func() {}
		},
	})
	s := r.events(nil)
	s.snapshot()
	if asked != 7*time.Second {
		t.Errorf("keep-alive の間隔 = %s", asked)
	}
	ticks <- time.Time{}
	event, data, comment, err := s.next()
	if err != nil || event != "" || data != "" || comment != ": keep-alive" {
		t.Fatalf("keep-alive のコメント行が届くはず: event=%q data=%q comment=%q err=%v", event, data, comment, err)
	}
	// keep-alive のあとも配信は続く
	r.model.SetMachine("mac-mini-1", "")
	if got := s.snapshot().Machine.ID; got != "mac-mini-1" {
		t.Errorf("machine.id = %q", got)
	}
}

func TestServeClosesEventStreamsOnShutdown(t *testing.T) {
	r := start(t, Options{})
	a, b := r.events(nil), r.events(nil)
	a.snapshot()
	b.snapshot()

	r.stop()
	for _, s := range []*stream{a, b} {
		if _, _, _, err := s.next(); err == nil {
			t.Fatal("サーバーが終わったら接続が閉じるはず")
		}
	}
	if err := <-r.done; err != nil {
		t.Fatalf("Serve = %v", err)
	}
	r.done <- nil // Cleanup が読む分
	if conn, err := net.Dial("tcp", r.addr); err == nil {
		conn.Close()
		t.Error("終わったあとも待ち受けている")
	}
}

// 読まないクライアントがいても、ほかのクライアントへの配信と、状態の更新は止まらない。読まない接続だけが切られる。
//
// 書き込みの期限は接続ごとに掛かる。正常に読んでいる側も、送りかけの量がソケットのバッファーを超えたまま期限を過ぎれば切られる
// (#172: 1 回 256 KiB・期限 100 ms で、CI の macOS では正常側が unexpected EOF になった)。そこで 1 回の snapshot を
// バッファーに収まる大きさにする。読むほうは毎回読み切ってから次を変えるので、書き込みはいつもバッファーに収まり、
// 読み手が少し止まっても期限に掛からない。読まないほうには毎回溜まるので、いずれ書き込みが詰まり、期限で切られる。
func TestSlowClientDoesNotBlockOthers(t *testing.T) {
	const (
		writeTimeout = 2 * time.Second
		// 1 回の snapshot の大きさ。受け手の既定の受信バッファー (Linux・macOS とも 128 KiB) に収まる
		payload = 32 << 10
		// 読むほうの 1 回の受信の上限。遅い接続のせいで配信が止まる (例えば、全接続で 1 つのロックを持って書く) と、
		// 読まない接続の期限 (writeTimeout) まで待たされて、これを超える
		receiveLimit = writeTimeout / 2
		// 接続数の変化を待つ上限
		waitLimit = time.Minute
	)
	// keep-alive はここでは確かめない (長く待つ間に、読むほうへ snapshot でないものが届かないように)
	r := start(t, Options{WriteTimeout: writeTimeout, KeepAlive: time.Hour})

	healthy := r.events(nil)
	healthy.snapshot()

	began := time.Now()
	round := 0
	var lastID string
	var slowest time.Duration
	diag := func() string {
		return fmt.Sprintf("%d 回目・%s 経過・数えている接続 %d 本・読むほうが最後に受け取った ID %q・最も遅かった受信 %s",
			round, time.Since(began).Round(time.Millisecond), r.srv.events.open.Load(), lastID, slowest)
	}
	// 途中で落ちたとき (読めない・時間切れ) にも、どこまで進んだかを残す
	t.Cleanup(func() {
		if t.Failed() {
			t.Log(diag())
		}
	})

	// 読まないクライアント: リクエストだけ送って、応答を読まない
	stuck, err := net.Dial("tcp", r.addr)
	if err != nil {
		t.Fatal(err)
	}
	defer stuck.Close()
	fmt.Fprintf(stuck, "GET %s HTTP/1.1\r\nHost: %s\r\n\r\n", eventsPath, r.addr)

	// change は状態を変え、読むほうがそれを受け取るまで待つ
	change := func() {
		t.Helper()
		round++
		id := fmt.Sprintf("m%d", round)
		changed := time.Now()
		r.model.SetMachine(id, strings.Repeat("あ", payload/3))
		// 期限を過ぎて読めなければ、snapshot が i/o timeout で落ちる
		if err := healthy.conn.SetReadDeadline(changed.Add(receiveLimit)); err != nil {
			t.Fatal(err)
		}
		for lastID != id {
			lastID = healthy.snapshot().Machine.ID
		}
		took := time.Since(changed)
		slowest = max(slowest, took)
		if took > receiveLimit {
			t.Fatalf("読むほうへの配信が %s 止まった (上限 %s)", took.Round(time.Millisecond), receiveLimit)
		}
	}
	// waitClients は、サーバーが数えている接続の本数が done を満たすまで、状態を変えながら待つ
	waitClients := func(what string, done func(n int64) bool) {
		t.Helper()
		deadline := time.Now().Add(waitLimit)
		for !done(r.srv.events.open.Load()) {
			if time.Now().After(deadline) {
				t.Fatalf("%s を %s 待っても変わらない", what, waitLimit)
			}
			change()
		}
	}

	waitClients("読まない接続が数えられる", func(n int64) bool { return n >= 2 })
	// 読まない接続への書き込みが詰まり、期限で切られるまで流し続ける。その間も読むほうには届き続ける
	waitClients("読まない接続が切られる", func(n int64) bool { return n <= 1 })
	t.Logf("読まない接続が切られた (%s)", diag())

	// 切られたのは読まない接続のほう: 溜まった分を読み終えると、閉じられている (EOF か reset。期限を過ぎて読めるままなら、閉じていない)
	if err := stuck.SetReadDeadline(time.Now().Add(waitLimit)); err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(io.Discard, stuck); errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("読まない接続が閉じられていない: %v", err)
	}

	// 切られたあとも、読むほうには最新の状態が届く
	change()
	if n := r.srv.events.open.Load(); n != 1 {
		t.Errorf("数えている接続 = %d 本 (読むほうの 1 本のはず)", n)
	}
}

func TestTooManyEventStreams(t *testing.T) {
	r := start(t, Options{MaxEventClients: 2})
	a, b := r.events(nil), r.events(nil)
	a.snapshot()
	b.snapshot()
	resp, _ := r.get(eventsPath, nil)
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("上限を超えた接続 = %d", resp.StatusCode)
	}
	// 切れた分は数え直す
	a.conn.Close()
	r.model.SetMachine("x", "")
	b.snapshot()
	for {
		// 切れたことにサーバーが気付くのは、次に書こうとしたとき。気付くまで状態を変え続ける
		r.model.SetMachine(fmt.Sprintf("x%d", time.Now().UnixNano()), "")
		b.snapshot()
		resp := r.request(http.MethodGet, eventsPath, nil)
		if resp.StatusCode == http.StatusOK {
			break
		}
	}
}

// 完了条件: CORS。許可するオリジンは既定では無く、`*` は返さない。
func TestCORS(t *testing.T) {
	const app = "http://localhost:8080"
	tests := []struct {
		name       string
		allowed    []string
		origin     string // 空なら Origin を送らない
		wantStatus int
		wantAllow  string // Access-Control-Allow-Origin
	}{
		{"Origin なし (curl など) は読める", nil, "", 200, ""},
		{"既定ではどのオリジンも許可しない", nil, "https://evil.example", 403, ""},
		{"既定では localhost の別ポートも許可しない", nil, "http://localhost:5173", 403, ""},
		{"既定では null も許可しない", nil, "null", 403, ""},
		{"許可したオリジン", []string{app}, app, 200, app},
		{"許可したオリジンがあっても、ほかは断る", []string{app}, "https://evil.example", 403, ""},
		{"前方一致では許可しない", []string{"http://localhost:5173"}, "http://localhost:51730", 403, ""},
		{"スキームが違えば許可しない", []string{"http://localhost:5173"}, "https://localhost:5173", 403, ""},
		{"null は明示したときだけ", []string{"null"}, "null", 200, "null"},
		{"設定の大文字は小文字にそろえる", []string{"HTTP://LocalHost:5173"}, "http://localhost:5173", 200, "http://localhost:5173"},
		{"複数のうちの 1 つ", []string{app, "http://localhost:5173"}, "http://localhost:5173", 200, "http://localhost:5173"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := start(t, Options{AllowedOrigins: tt.allowed})
			headers := map[string]string{}
			if tt.origin != "" {
				headers["Origin"] = tt.origin
			}
			for _, target := range []string{statePath, eventsPath, displayPrefix + "display.json"} {
				resp := r.request(http.MethodGet, target, headers)
				want := tt.wantStatus
				if want == 200 && strings.HasPrefix(target, displayPrefix) {
					want = 404 // 配る display/ が無い。CORS のヘッダーは同じように付く
				}
				if resp.StatusCode != want {
					t.Errorf("%s: status = %d, want %d", target, resp.StatusCode, want)
				}
				if got := resp.Header.Get("Access-Control-Allow-Origin"); got != tt.wantAllow {
					t.Errorf("%s: Access-Control-Allow-Origin = %q, want %q", target, got, tt.wantAllow)
				}
				if got := resp.Header.Get("Vary"); got != "Origin" {
					t.Errorf("%s: Vary = %q", target, got)
				}
				if got := resp.Header.Get("Access-Control-Allow-Credentials"); got != "" {
					t.Errorf("%s: Access-Control-Allow-Credentials = %q", target, got)
				}
			}
		})
	}
}

func TestCORSPreflight(t *testing.T) {
	r := start(t, Options{AllowedOrigins: []string{"http://localhost:8080"}})
	resp := r.request(http.MethodOptions, statePath, map[string]string{"Origin": "http://localhost:8080", "Access-Control-Request-Method": "GET"})
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if got := resp.Header.Get("Access-Control-Allow-Origin"); got != "http://localhost:8080" {
		t.Errorf("Access-Control-Allow-Origin = %q", got)
	}
	if got := resp.Header.Get("Access-Control-Allow-Methods"); got != "GET, HEAD" {
		t.Errorf("Access-Control-Allow-Methods = %q", got)
	}
	resp = r.request(http.MethodOptions, statePath, map[string]string{"Origin": "https://evil.example", "Access-Control-Request-Method": "GET"})
	if resp.StatusCode != http.StatusForbidden || resp.Header.Get("Access-Control-Allow-Origin") != "" {
		t.Errorf("許可していないオリジンの preflight: status = %d", resp.StatusCode)
	}
}

func TestNewRejectsBadOptions(t *testing.T) {
	model := state.New(state.Options{})
	for _, origin := range []string{"*", "", "localhost:5173", "http://localhost:5173/", "http://localhost/app", "http://user@localhost", "http://localhost?x=1", "//localhost"} {
		if _, err := New(Options{Source: model, AllowedOrigins: []string{origin}}); err == nil {
			t.Errorf("オリジン %q が受け付けられた", origin)
		}
	}
	for _, host := range []string{"", "http://localhost", "a b"} {
		if _, err := New(Options{Source: model, AllowedHosts: []string{host}}); err == nil {
			t.Errorf("Host %q が受け付けられた", host)
		}
	}
	if _, err := New(Options{}); err == nil {
		t.Error("Source なしが受け付けられた")
	}
}

// Host ヘッダーが自分のアドレスでないリクエストは受けない (DNS rebinding)。
func TestHostHeader(t *testing.T) {
	r := start(t, Options{AllowedHosts: []string{"mac-mini-1.local", "Other.Example:8080"}})
	_, port, err := net.SplitHostPort(r.addr)
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		host string
		want int
	}{
		{"127.0.0.1:" + port, 200},
		{"localhost:" + port, 200},
		{"LOCALHOST:" + port, 200},
		{"[::1]:" + port, 200},
		{"mac-mini-1.local:" + port, 200},
		{"other.example:8080", 200},
		{"evil.example:" + port, 403},
		{"evil.example", 403},
		{"127.0.0.1", 403},
		{"127.0.0.1:1", 403},
		{"localhost." + ":" + port, 403},
		{"other.example:" + port, 403},
	}
	for _, tt := range tests {
		for _, target := range []string{statePath, displayPrefix + "display.json", "/"} {
			resp := r.request(http.MethodGet, target, map[string]string{"Host": tt.host})
			want := tt.want
			if want == 200 && target != statePath {
				want = 404
			}
			if resp.StatusCode != want {
				t.Errorf("Host: %s で %s: status = %d, want %d", tt.host, target, resp.StatusCode, want)
			}
		}
	}
}

func TestAllowedHostsByListenAddress(t *testing.T) {
	s, err := New(Options{Source: state.New(state.Options{})})
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		addr *net.TCPAddr
		want []string
		deny []string
	}{
		{"ループバック", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 80}, []string{"127.0.0.1:80", "localhost:80", "[::1]:80"}, []string{"192.168.1.5:80"}},
		{"IPv6 のループバック", &net.TCPAddr{IP: net.IPv6loopback, Port: 80}, []string{"[::1]:80", "localhost:80"}, nil},
		{"すべてのアドレス", &net.TCPAddr{IP: net.IPv4zero, Port: 80}, []string{"127.0.0.1:80", "localhost:80"}, []string{"0.0.0.0:80", "192.168.1.5:80"}},
		{"LAN のアドレス", &net.TCPAddr{IP: net.IPv4(192, 168, 1, 5), Port: 80}, []string{"192.168.1.5:80"}, []string{"127.0.0.1:80", "localhost:80"}},
	}
	for _, tt := range tests {
		hosts := s.allowedHosts(tt.addr)
		for _, host := range tt.want {
			if !hosts[host] {
				t.Errorf("%s: %s を受け付けるはず (%v)", tt.name, host, hosts)
			}
		}
		for _, host := range tt.deny {
			if hosts[host] {
				t.Errorf("%s: %s を受け付けてはいけない", tt.name, host)
			}
		}
	}
}

func TestMethodsAndPaths(t *testing.T) {
	r := start(t, Options{})
	tests := []struct {
		method, target string
		want           int
	}{
		{"POST", statePath, 405},
		{"PUT", displayPrefix + "display.json", 405},
		{"DELETE", eventsPath, 405},
		{"GET", "/", 404},
		{"GET", "/v1", 404},
		{"GET", "/v1/state/", 404},
		{"GET", "/v1/state/x", 404},
		{"GET", "/v2/state", 404},
		{"GET", "/renderer/", 404},
		{"GET", "/v1/characters/shiba/character.json", 404},
		{"GET", "/v1/state?pretty=1", 200},
	}
	for _, tt := range tests {
		resp := r.request(tt.method, tt.target, nil)
		if resp.StatusCode != tt.want {
			t.Errorf("%s %s: status = %d, want %d", tt.method, tt.target, resp.StatusCode, tt.want)
		}
	}
}

// displayTree は、設定リポジトリを展開した形 (pochi.yaml と display/) を一時ディレクトリに作り、その根を返す。
func displayTree(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	files := map[string]string{
		"pochi.yaml":           "version: 1\n",
		"secret.txt":           "display の外\n",
		"display/display.json": `{"version":1,"character":"shiba"}` + "\n",
		"display/characters/shiba/character.json":    `{"version":1,"name":"shiba"}` + "\n",
		"display/characters/shiba/idle.png":          "\x89PNG\r\n\x1a\n",
		"display/page.html":                          "<script>alert(1)</script>\n",
		"display/.hidden":                            "ドットファイル\n",
		"display/characters/.git/config":             "ドットで始まるディレクトリの中\n",
		"display/characters/shiba/..data/character2": "ドット 2 つで始まる名前\n",
	}
	for name, content := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	links := map[string]string{
		"display/outside-file":    "../secret.txt",                   // display/ の外のファイル
		"display/outside-dir":     "..",                              // display/ の外のディレクトリ
		"display/absolute":        filepath.Join(root, "secret.txt"), // 絶対パス
		"display/inside-file":     "display.json",                    // display/ の中のファイル
		"display/inside-dir":      "characters",                      // display/ の中のディレクトリ
		"display/characters/loop": "../characters",                   // 中で回る
		"display/dangling":        "nowhere",                         // 先が無い
		"display/characters/up":   filepath.Join("..", "..", "pochi.yaml"),
	}
	for name, target := range links {
		if err := os.Symlink(target, filepath.Join(root, filepath.FromSlash(name))); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// 完了条件: display/ の境界。display/ の外・シンボリックリンク・ドットファイル・ディレクトリは配らない。
func TestDisplayBoundary(t *testing.T) {
	root := displayTree(t)
	r := start(t, Options{DisplayDir: func() string { return filepath.Join(root, "display") }})

	served := map[string]string{
		"display.json":                      `{"version":1,"character":"shiba"}` + "\n",
		"characters/shiba/character.json":   `{"version":1,"name":"shiba"}` + "\n",
		"characters/shiba/idle.png":         "\x89PNG\r\n\x1a\n",
		"display.json?rev=9b8e7d6":          `{"version":1,"character":"shiba"}` + "\n",
		"characters/shiba/character%2ejson": `{"version":1,"name":"shiba"}` + "\n",
	}
	for target, want := range served {
		resp, body := r.get(displayPrefix+target, nil)
		if resp.StatusCode != http.StatusOK || body != want {
			t.Errorf("%s: status = %d, body = %q", target, resp.StatusCode, body)
		}
	}

	refused := []string{
		// display/ の外
		"../pochi.yaml",
		"../secret.txt",
		"..",
		"../",
		"%2e%2e/pochi.yaml",
		"%2e%2e%2fpochi.yaml",
		"..%2fpochi.yaml",
		"characters/../../pochi.yaml",
		"characters/shiba/../../../pochi.yaml",
		"characters%2f..%2f..%2fpochi.yaml",
		"./../pochi.yaml",
		"..\\pochi.yaml",
		"..%5cpochi.yaml",
		"/etc/passwd",
		"//etc/passwd",
		"%2fetc%2fpasswd",
		// 正規化すれば中に収まるが、`..` を含むものは受け付けない
		"characters/../display.json",
		"./display.json",
		"characters/./shiba/character.json",
		// 空の要素
		"",
		"/display.json",
		"characters//shiba/character.json",
		// ディレクトリ (一覧は出さない)
		"characters",
		"characters/",
		"characters/shiba",
		"characters/shiba/",
		// ドットで始まる名前
		".hidden",
		"characters/.git/config",
		"characters/shiba/..data/character2",
		// シンボリックリンク (先が中でも外でも)
		"outside-file",
		"outside-dir",
		"outside-dir/pochi.yaml",
		"outside-dir/secret.txt",
		"absolute",
		"inside-file",
		"inside-dir",
		"inside-dir/shiba/character.json",
		"characters/loop/shiba/character.json",
		"characters/up",
		"dangling",
		// 制御文字
		"display.json%00",
		"display.json%00.png",
		"dis%0aplay.json",
		// 無いファイル・ファイルの下
		"nope.json",
		"display.json/x",
		"characters/shiba/character.json/",
	}
	for _, target := range refused {
		resp, body := r.get(displayPrefix+target, nil)
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("%q: status = %d (body %q), want 404", target, resp.StatusCode, body)
		}
		if strings.Contains(body, "display の外") || strings.Contains(body, "version: 1") || strings.Contains(body, "ドット") {
			t.Errorf("%q: 配ってはいけない中身が返った: %q", target, body)
		}
	}
}

func TestDisplayHeaders(t *testing.T) {
	root := displayTree(t)
	r := start(t, Options{DisplayDir: func() string { return filepath.Join(root, "display") }})

	resp, _ := r.get(displayPrefix+"display.json", nil)
	if got := resp.Header.Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type = %q", got)
	}
	if got := resp.Header.Get("Cache-Control"); got != "no-cache" {
		t.Errorf("Cache-Control = %q", got)
	}
	if got := resp.Header.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("X-Content-Type-Options = %q", got)
	}
	modified := resp.Header.Get("Last-Modified")
	if modified == "" {
		t.Fatal("Last-Modified が無い")
	}

	// 変わっていなければ 304
	resp, body := r.get(displayPrefix+"display.json", map[string]string{"If-Modified-Since": modified})
	if resp.StatusCode != http.StatusNotModified || body != "" {
		t.Errorf("If-Modified-Since: status = %d, body = %q", resp.StatusCode, body)
	}

	resp, _ = r.get(displayPrefix+"characters/shiba/idle.png", nil)
	if got := resp.Header.Get("Content-Type"); got != "image/png" {
		t.Errorf("Content-Type = %q", got)
	}

	// HTML が置かれていても、このサーバーのオリジンのページとしては動かさせない
	resp, _ = r.get(displayPrefix+"page.html", nil)
	if got := resp.Header.Get("Content-Security-Policy"); !strings.HasPrefix(got, "sandbox") {
		t.Errorf("Content-Security-Policy = %q", got)
	}

	head := r.request(http.MethodHead, displayPrefix+"display.json", nil)
	if head.StatusCode != http.StatusOK || head.ContentLength <= 0 {
		t.Errorf("HEAD: status = %d, Content-Length = %d", head.StatusCode, head.ContentLength)
	}
}

// 配る display/ はリクエストのたびに決まる。リビジョンが替われば、次のリクエストから新しいほうを配る。
func TestDisplayFollowsDisplayDir(t *testing.T) {
	var mu sync.Mutex
	dir := ""
	r := start(t, Options{DisplayDir: func() string {
		mu.Lock()
		defer mu.Unlock()
		return dir
	}})
	set := func(d string) {
		mu.Lock()
		defer mu.Unlock()
		dir = d
	}
	rev := func(content string) string {
		d := t.TempDir()
		if err := os.WriteFile(filepath.Join(d, "display.json"), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return d
	}

	// 設定をまだ取れていない
	if resp, _ := r.get(displayPrefix+"display.json", nil); resp.StatusCode != http.StatusNotFound {
		t.Errorf("配るものが無いとき: status = %d", resp.StatusCode)
	}
	set(rev("1"))
	if _, body := r.get(displayPrefix+"display.json", nil); body != "1" {
		t.Errorf("body = %q", body)
	}
	set(rev("2"))
	if _, body := r.get(displayPrefix+"display.json", nil); body != "2" {
		t.Errorf("body = %q", body)
	}
	// display/ を持たないリビジョン
	set(filepath.Join(t.TempDir(), "display"))
	if resp, _ := r.get(displayPrefix+"display.json", nil); resp.StatusCode != http.StatusNotFound {
		t.Errorf("display/ が無いリビジョン: status = %d", resp.StatusCode)
	}

	// DisplayDir を渡さなければ何も配らない
	none := start(t, Options{})
	if resp, _ := none.get(displayPrefix+"display.json", nil); resp.StatusCode != http.StatusNotFound {
		t.Errorf("DisplayDir なし: status = %d", resp.StatusCode)
	}
}

func TestValidDisplayPath(t *testing.T) {
	for _, name := range []string{"display.json", "characters/shiba/idle.png", "a b/c", "日本語/パック.json", "a..b/c.d"} {
		if !validDisplayPath(name) {
			t.Errorf("%q を受け付けるはず", name)
		}
	}
	for _, name := range []string{"", ".", "..", "a/..", "a/../b", "a//b", "/a", "a/", ".a", "a/.b", "a\\b", "a\x00", "a\nb", "a\x7f", strings.Repeat("a", maxDisplayPath+1)} {
		if validDisplayPath(name) {
			t.Errorf("%q を受け付けてはいけない", name)
		}
	}
}

// pochi setup がランナーを入れ直す前に読む判定 (#248)。並べた名前の判定を、同じ順で返す。
func TestActivity(t *testing.T) {
	var asked []string
	r := start(t, Options{Activity: func(name string) string {
		asked = append(asked, name)
		if name == "mac-mini-1-1" {
			return "busy"
		}
		return "idle"
	}})
	resp, body := r.get(ActivityPath+"?runner=mac-mini-1-1&runner=mac-mini-1-2", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if got := resp.Header.Get("Content-Type"); got != "application/json; charset=utf-8" {
		t.Errorf("Content-Type = %q", got)
	}
	if got := resp.Header.Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q", got)
	}
	want := `{"runners":[{"name":"mac-mini-1-1","activity":"busy"},{"name":"mac-mini-1-2","activity":"idle"}]}` + "\n"
	if body != want {
		t.Errorf("本文:\n got %s\nwant %s", body, want)
	}
	if strings.Join(asked, ",") != "mac-mini-1-1,mac-mini-1-2" {
		t.Errorf("判定を求めた名前 = %q", asked)
	}

	// 名前が無い・空・長すぎる・多すぎるものは、判定を求めずに 400
	asked = nil
	many := strings.Repeat("runner=a&", maxActivityRunners+1)
	for _, target := range []string{
		ActivityPath,
		ActivityPath + "?runner=",
		ActivityPath + "?runner=" + strings.Repeat("a", maxRunnerName+1),
		ActivityPath + "?" + many,
	} {
		if resp, _ := r.get(target, nil); resp.StatusCode != http.StatusBadRequest {
			t.Errorf("GET %.60s = %d", target, resp.StatusCode)
		}
	}
	if len(asked) != 0 {
		t.Errorf("誤った問い合わせで判定を求めた: %q", asked)
	}
	// 境界: ちょうど上限の数と長さなら答える
	limit := strings.TrimSuffix(strings.Repeat("runner="+strings.Repeat("a", maxRunnerName)+"&", maxActivityRunners), "&")
	if resp, _ := r.get(ActivityPath+"?"+limit, nil); resp.StatusCode != http.StatusOK {
		t.Errorf("上限ちょうど = %d", resp.StatusCode)
	}

	// 自分のアドレス宛てでないものは、ほかの経路と同じく断る
	if resp, _ := r.get(ActivityPath+"?runner=a", map[string]string{"Host": "evil.example"}); resp.StatusCode != http.StatusForbidden {
		t.Errorf("ほかの Host = %d", resp.StatusCode)
	}
}

// 判定を渡さない動かし方 (と、判定を返さない古い版) では 404。pochi setup はこれを「分からない」と読む。
func TestActivityWithoutSource(t *testing.T) {
	r := start(t, Options{})
	if resp, _ := r.get(ActivityPath+"?runner=a", nil); resp.StatusCode != http.StatusNotFound {
		t.Errorf("status = %d", resp.StatusCode)
	}
}
