package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shinyaoguri/pochi/internal/host"
	"github.com/shinyaoguri/pochi/internal/protocol"
	"github.com/shinyaoguri/pochi/internal/protocol/schematest"
	"github.com/shinyaoguri/pochi/internal/service"
)

// lockedBuffer は、複数のゴルーチンから書ける bytes.Buffer。
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// testAgent は、一時ディレクトリと空きポートで動かしたエージェント。
type testAgent struct {
	t      *testing.T
	url    string
	inbox  string
	stderr *lockedBuffer
	stop   context.CancelFunc
	code   chan int
}

// fakeLoad は、呼ばれるたびに CPU の tick が進む負荷の読み取り。使用率は 25 %、メモリは 50 % になる。
func fakeLoad() func() (host.Sample, error) {
	var mu sync.Mutex
	var n uint32
	return func() (host.Sample, error) {
		mu.Lock()
		defer mu.Unlock()
		n++
		return host.Sample{
			CPU:    host.CPUTicks{User: n * 25, Idle: n * 75},
			Memory: host.MemoryCounts{TotalBytes: 100 * 4096, PageSize: 4096, Wired: 50},
		}, nil
	}
}

// startAgent は `pochi agent` を動かし、待ち受けを始めるまで待つ。テストが終わると止める。
func startAgent(t *testing.T, extra ...string) *testAgent {
	t.Helper()
	dir := t.TempDir()
	configDir := filepath.Join(dir, "config")
	for name, content := range map[string]string{
		"pochi.yaml":           "version: 1\nid: mac-mini-1\ndisplay_name: ぽち 1 号\ngithub:\n  app_id: 1\nrunners: []\n",
		"display/display.json": `{"version":1,"character":"shiba"}` + "\n",
	} {
		path := filepath.Join(configDir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	a := &testAgent{t: t, inbox: filepath.Join(dir, "inbox"), stderr: &lockedBuffer{}, code: make(chan int, 1)}
	args := append([]string{"--listen", "127.0.0.1:0", "--hook-inbox", a.inbox, "--config-dir", configDir}, extra...)
	deps := agentDeps{
		pollInterval:   5 * time.Millisecond,
		samplerOptions: []host.Option{host.WithReader(fakeLoad()), host.WithInterval(5 * time.Millisecond)},
	}
	ctx, stop := context.WithCancel(context.Background())
	a.stop = stop
	stdoutR, stdoutW := io.Pipe()
	go func() {
		a.code <- agentMain(ctx, deps, args, stdoutW, a.stderr)
		stdoutW.Close()
	}()
	t.Cleanup(func() {
		stop()
		io.Copy(io.Discard, stdoutR)
	})

	line, err := bufio.NewReader(stdoutR).ReadString('\n')
	if err != nil {
		t.Fatalf("待ち受けを始めなかった: %v (stderr: %s)", err, a.stderr.String())
	}
	fields := strings.Fields(line)
	if len(fields) < 3 || !strings.HasPrefix(fields[2], "http://127.0.0.1:") {
		t.Fatalf("待ち受けの表示を読めない: %q", line)
	}
	a.url = fields[2]
	return a
}

// hookLine は hook が受け口へ書く 1 行。
func hookLine(kind, runner string, runID int, at time.Time) string {
	return fmt.Sprintf(`{"v":1,"kind":%q,"at":%q,"runner":%q,"repo":"mylab/paper","workflow":"build","runId":"%d","runAttempt":"1",`+
		`"jobKey":"latex","actor":"alice","event":"pull_request","ref":"feat/login","sha":"9b8e7d6"}`+"\n",
		kind, at.UTC().Format(time.RFC3339), runner, runID)
}

func (a *testAgent) appendHook(runner, line string) {
	a.t.Helper()
	f, err := os.OpenFile(filepath.Join(a.inbox, runner+".jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		a.t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(line); err != nil {
		a.t.Fatal(err)
	}
}

// eventStream は GET /v1/events の接続。
type eventStream struct {
	t      *testing.T
	body   io.ReadCloser
	br     *bufio.Reader
	schema *schematest.Schema
	// stderr は、エージェントの stderr (until が落ちたときに出す)。nil なら出さない。
	stderr *lockedBuffer
}

func (a *testAgent) events() *eventStream {
	a.t.Helper()
	resp, err := http.Get(a.url + "/v1/events")
	if err != nil {
		a.t.Fatal(err)
	}
	a.t.Cleanup(func() { resp.Body.Close() })
	if resp.StatusCode != http.StatusOK {
		a.t.Fatalf("GET /v1/events = %d", resp.StatusCode)
	}
	return &eventStream{t: a.t, body: resp.Body, br: bufio.NewReader(resp.Body), schema: schematest.LoadSnapshot(a.t), stderr: a.stderr}
}

// next は次の snapshot を読む。送られたメッセージがスキーマに合うことも確かめる。
func (s *eventStream) next() (protocol.Snapshot, error) {
	s.t.Helper()
	for {
		line, err := s.br.ReadString('\n')
		if err != nil {
			return protocol.Snapshot{}, err
		}
		data, ok := strings.CutPrefix(strings.TrimSuffix(line, "\n"), "data: ")
		if !ok {
			continue
		}
		if problems := s.schema.ValidateStrict([]byte(data)); len(problems) > 0 {
			s.t.Fatalf("送ったメッセージがスキーマに合わない: %s\n  %s", data, strings.Join(problems, "\n  "))
		}
		var snap protocol.Snapshot
		if err := json.Unmarshal([]byte(data), &snap); err != nil {
			s.t.Fatal(err)
		}
		return snap, nil
	}
}

// untilTimeout は、until が 1 つの条件を待つ実時間の上限。配線のテストの時計は clockScale 倍で進むので、
// 偽の時計ではこの何百倍にもなる。条件を満たす snapshot が来ないまま、テストの時間切れ (既定 10 分) まで読み続けないための上限 (#168)。
const untilTimeout = time.Minute

// until は、cond を満たす snapshot が届くまで読む。untilTimeout のうちに届かなければ、何を待っていたかと、
// 最後に届いた snapshot・エージェントの stderr を出して落ちる (期限を過ぎた接続は閉じるので、そのあとは読めない)。
func (s *eventStream) until(what string, cond func(protocol.Snapshot) bool) protocol.Snapshot {
	s.t.Helper()
	var mu sync.Mutex
	done, expired := false, false
	timer := time.AfterFunc(untilTimeout, func() {
		mu.Lock()
		defer mu.Unlock()
		if !done {
			expired = true
			s.body.Close() // 読み待ちを解く
		}
	})
	defer timer.Stop()
	var last []byte
	count := 0
	for {
		snap, err := s.next()
		if err != nil {
			mu.Lock()
			timedOut := expired
			mu.Unlock()
			if timedOut {
				s.t.Fatalf("%s を %s 待っても届かない (届いた snapshot は %d 件)\n最後の snapshot: %s\nstderr: %s",
					what, untilTimeout, count, last, s.stderrText())
			}
			s.t.Fatalf("%s を待つ間に接続が切れた: %v\nstderr: %s", what, err, s.stderrText())
		}
		count++
		if cond(snap) {
			mu.Lock()
			done = true
			timedOut := expired
			mu.Unlock()
			if timedOut {
				// 期限と同時に届いた。接続はもう閉じたので、続きを読めない
				s.t.Fatalf("%s が届いたのは期限 (%s) ちょうどで、接続はもう閉じた", what, untilTimeout)
			}
			return snap
		}
		last, _ = json.Marshal(snap)
	}
}

// stderrText は、エージェントの stderr (分かれば) を返す。
func (s *eventStream) stderrText() string {
	if s.stderr == nil {
		return "(記録していない)"
	}
	return s.stderr.String()
}

// sampler・job hook の受け口・状態モデル・HTTP サーバーが、起動から終了までつながっていること。
func TestAgentServesStateFromHooksAndHost(t *testing.T) {
	a := startAgent(t)
	s := a.events()

	// 接続直後の snapshot。手元の設定からマシンの名前が入り、ランナーはまだ見えていない
	first, err := s.next()
	if err != nil {
		t.Fatal(err)
	}
	if first.Machine != (protocol.Machine{ID: "mac-mini-1", DisplayName: "ぽち 1 号"}) || first.Sync.Status != protocol.SyncOK || len(first.Runners) != 0 {
		t.Fatalf("最初の snapshot = %+v", first)
	}

	// 負荷が載る (最初の 1 回は差を取れないので、2 回目の計測から)。接続が遅れると、接続直後の snapshot に
	// もう載っている。そのあと負荷は変わらず次の snapshot が来ないので、接続直後のものも確かめる (#161)
	withHost := first
	if withHost.Host == nil {
		withHost = s.until("host", func(snap protocol.Snapshot) bool { return snap.Host != nil })
	}
	if withHost.Host.CPU != 0.25 || withHost.Host.Mem != 0.5 || withHost.Host.MemTotalBytes != 100*4096 || withHost.Host.Thermal != protocol.ThermalNominal {
		t.Errorf("host = %+v", withHost.Host)
	}

	// hook がジョブの開始を書くと、ランナーが busy になり、誰のジョブかが載る
	now := time.Now()
	a.appendHook("mac-mini-1-1", hookLine("started", "mac-mini-1-1", 1, now))
	busy := s.until("busy", func(snap protocol.Snapshot) bool { return len(snap.Runners) == 1 })
	r := busy.Runners[0]
	if r.Name != "mac-mini-1-1" || r.Status != protocol.RunnerBusy || r.Job == nil || r.Job.Actor != "alice" || r.Job.Event != "pull_request" || r.Job.Ref != "feat/login" {
		t.Fatalf("runners = %+v (job %+v)", busy.Runners, r.Job)
	}
	if busy.State != protocol.PickingUp && busy.State != protocol.Working {
		t.Errorf("state = %q", busy.State)
	}

	// 同じ開始がもう一度書かれても (読み直し)、終了のあとは 1 件の recent だけが残る
	a.appendHook("mac-mini-1-1", hookLine("started", "mac-mini-1-1", 1, now))
	a.appendHook("mac-mini-1-1", hookLine("completed", "mac-mini-1-1", 1, now))
	done := s.until("idle", func(snap protocol.Snapshot) bool { return snap.Runners[0].Status == protocol.RunnerIdle })
	if len(done.Recent) != 1 || done.Recent[0].Conclusion != nil || done.Recent[0].Actor != "alice" {
		t.Errorf("recent = %+v", done.Recent)
	}
	if done.State != protocol.Idle {
		t.Errorf("結果が分からない間は続く状態 (idle) のはず: %q", done.State)
	}
	// マシン側の設定が無ければ API でランナーを見ないので、確かめようの無い枠は idle のままで、runnerList は null (#251)
	if done.RunnerList != nil {
		t.Errorf("runnerList = %+v", done.RunnerList)
	}

	// GET /v1/state も同じ形を返す
	resp, err := http.Get(a.url + "/v1/state")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if problems := s.schema.ValidateStrict(body); resp.StatusCode != http.StatusOK || len(problems) > 0 {
		t.Errorf("GET /v1/state = %d %s: %v", resp.StatusCode, body, problems)
	}
	// pochi install が確かめに使う、エージェントの版と起動時刻が載る (docs/decisions/0028)
	if agent, err := fetchAgentState(context.Background(), http.DefaultClient, a.url+"/v1/state"); err != nil || agent == nil ||
		agent.Version != version || agent.StartedAt.IsZero() {
		t.Errorf("agent = %+v, %v (版 %s と起動時刻のはず)", agent, err, version)
	}

	// 手元の設定リポジトリの display/ を配る。display/ の外は配らない
	resp, err = http.Get(a.url + "/v1/display/display.json")
	if err != nil {
		t.Fatal(err)
	}
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(body) != `{"version":1,"character":"shiba"}`+"\n" {
		t.Errorf("GET /v1/display/display.json = %d %q", resp.StatusCode, body)
	}

	// 止めると、張ったままの接続を閉じて正常に終わる
	a.stop()
	if code := <-a.code; code != exitOK {
		t.Errorf("終了コード = %d (stderr: %s)", code, a.stderr.String())
	}
	if _, err := s.next(); err == nil {
		t.Error("終了しても SSE の接続が閉じない")
	}
	if !strings.Contains(a.stderr.String(), "終了しました") {
		t.Errorf("stderr = %q", a.stderr.String())
	}
}

// 既定で読めるのは表示アプリ (pochi://app) だけ。ほかのオリジンのページは --allow-origin で許可したものだけが読め、
// 許可を足しても表示アプリは読めるままになる。
func TestAgentCORSFlags(t *testing.T) {
	get := func(a *testAgent, origin string) *http.Response {
		t.Helper()
		req, err := http.NewRequest(http.MethodGet, a.url+"/v1/state", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Origin", origin)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp
	}

	a := startAgent(t)
	if resp := get(a, "pochi://app"); resp.StatusCode != http.StatusOK || resp.Header.Get("Access-Control-Allow-Origin") != "pochi://app" {
		t.Errorf("既定の表示アプリ: status = %d, ACAO = %q", resp.StatusCode, resp.Header.Get("Access-Control-Allow-Origin"))
	}
	for _, origin := range []string{"http://localhost:5173", "null", "pochi://other"} {
		if resp := get(a, origin); resp.StatusCode != http.StatusForbidden {
			t.Errorf("既定の %s: status = %d", origin, resp.StatusCode)
		}
	}

	b := startAgent(t, "--allow-origin", "http://localhost:5173")
	for _, origin := range []string{"http://localhost:5173", "pochi://app"} {
		resp := get(b, origin)
		if resp.StatusCode != http.StatusOK || resp.Header.Get("Access-Control-Allow-Origin") != origin {
			t.Errorf("%s: status = %d, ACAO = %q", origin, resp.StatusCode, resp.Header.Get("Access-Control-Allow-Origin"))
		}
	}
	if resp := get(b, "https://evil.example"); resp.StatusCode != http.StatusForbidden {
		t.Errorf("許可していないオリジン: status = %d", resp.StatusCode)
	}
}

// 負荷を取れない OS (Linux の CI) でも、host が null のまま動き続ける。
func TestAgentWithoutHostLoad(t *testing.T) {
	dir := t.TempDir()
	inbox := filepath.Join(dir, "inbox")
	deps := agentDeps{
		pollInterval: 5 * time.Millisecond,
		samplerOptions: []host.Option{host.WithReader(func() (host.Sample, error) {
			return host.Sample{}, host.ErrUnsupported
		})},
	}
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	stdoutR, stdoutW := io.Pipe()
	stderr := &lockedBuffer{}
	code := make(chan int, 1)
	go func() {
		code <- agentMain(ctx, deps, []string{"--listen", "127.0.0.1:0", "--hook-inbox", inbox}, stdoutW, stderr)
		stdoutW.Close()
	}()
	line, err := bufio.NewReader(stdoutR).ReadString('\n')
	if err != nil {
		t.Fatalf("待ち受けを始めなかった: %v (stderr: %s)", err, stderr.String())
	}
	a := &testAgent{t: t, url: strings.Fields(line)[2], inbox: inbox}
	s := a.events()

	// 設定を渡していないので、マシンの名前は空で、同期は syncing のまま
	first, err := s.next()
	if err != nil {
		t.Fatal(err)
	}
	if first.Host != nil || first.State != protocol.Syncing || first.Machine.ID != "" {
		t.Fatalf("最初の snapshot = %+v", first)
	}
	// 負荷が無くても、ジョブの状態は配り続ける
	a.appendHook("r1", hookLine("started", "r1", 1, time.Now()))
	busy := s.until("busy", func(snap protocol.Snapshot) bool { return len(snap.Runners) == 1 })
	if busy.Host != nil || busy.Runners[0].Status != protocol.RunnerBusy {
		t.Errorf("snapshot = %+v", busy)
	}

	stop()
	if got := <-code; got != exitOK {
		t.Errorf("終了コード = %d", got)
	}
	if !strings.Contains(stderr.String(), "このビルドでは負荷を取れません") {
		t.Errorf("stderr = %q", stderr.String())
	}
}

func TestAgentArgumentErrors(t *testing.T) {
	dir := t.TempDir()
	inbox := filepath.Join(dir, "inbox")
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// すでに使われているポート
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	tests := []struct {
		name       string
		args       []string
		wantCode   int
		wantStderr string
	}{
		{"未知のフラグ", []string{"--nope"}, exitUsage, "pochi agent [フラグ]"},
		{"余計な引数", []string{"run"}, exitUsage, `余計な引数 "run"`},
		{"オリジンに *", []string{"--hook-inbox", inbox, "--allow-origin", "*"}, exitUsage, `"*" は書けない`},
		{"オリジンの書き方が違う", []string{"--hook-inbox", inbox, "--allow-origin", "localhost:5173"}, exitUsage, "scheme://host"},
		{"設定が読めない", []string{"--hook-inbox", inbox, "--config-dir", filepath.Join(dir, "nope")}, exitError, "--config-dir"},
		{"受け口を作れない", []string{"--hook-inbox", filepath.Join(file, "inbox")}, exitError, "受け口"},
		{"待ち受けられない", []string{"--hook-inbox", inbox, "--listen", ln.Addr().String()}, exitError, "待ち受けられません"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := agentMain(context.Background(), agentDeps{pollInterval: time.Second}, tt.args, &stdout, &stderr)
			if code != tt.wantCode {
				t.Errorf("終了コード = %d, want %d (stderr: %s)", code, tt.wantCode, stderr.String())
			}
			check(t, "stderr", stderr.String(), tt.wantStderr)
			check(t, "stdout", stdout.String(), "")
		})
	}
}

// 同じ失敗が続く間は 1 回だけ記録し、失敗のあとに直ったら 1 行記録する。失敗する前の成功では何も書かない。
func TestRepeatedLogsOnlyChanges(t *testing.T) {
	var buf bytes.Buffer
	r := newRepeated(log.New(&buf, "", 0), "失敗: ", "戻った")
	for _, msg := range []string{"", "a", "a", "b", "", "", "b", "b"} {
		if msg == "" {
			r.report(nil)
			continue
		}
		r.report(fmt.Errorf("%s", msg))
	}
	if got, want := buf.String(), "失敗: a\n失敗: b\n戻った\n失敗: b\n"; got != want {
		t.Errorf("記録 = %q, want %q", got, want)
	}
}

// 受け口のグループは、既定の受け口のときだけランナーのグループにする (ジョブが書けるように)。--inbox で別の場所を渡したら触らない。
func TestInboxGroup(t *testing.T) {
	g, err := user.LookupGroupId(strconv.Itoa(os.Getgid()))
	if err != nil {
		t.Skip("いまのグループの名前が分からない:", err)
	}
	layout := service.DefaultLayout()
	layout.RunnerGroup = g.Name
	if got := inboxGroup(layout, layout.HookInboxDir); got != os.Getgid() {
		t.Errorf("既定の受け口: %d, want %d", got, os.Getgid())
	}
	if got := inboxGroup(layout, layout.HookInboxDir+"/"); got != os.Getgid() {
		t.Errorf("末尾に / の付いた既定の受け口: %d", got)
	}
	if got := inboxGroup(layout, t.TempDir()); got != -1 {
		t.Errorf("別の受け口: %d, want -1", got)
	}
	layout.RunnerGroup = "_pochi_no_such_group"
	if got := inboxGroup(layout, layout.HookInboxDir); got != -1 {
		t.Errorf("無いグループ: %d, want -1", got)
	}
}

func TestAgentLocalBrowser(t *testing.T) {
	a := startAgent(t)
	for _, tt := range []struct {
		path, origin, content string
		status                int
	}{
		{"/", "", "peers.js", 200},
		{"/local/index.html", a.url, "main.js", 200},
		{"/local/runtime/source-sse.js", a.url, "connectSSE", 200},
		{"/v1/state", a.url, "machine", 200},
		{"/local/peers.html", "https://example.org", "", 403},
		{"/local/main.js", a.url + "0", "", 403},
		{"/local/dev/scenarios/demo.json", "", "", 404},
		{"/local/../go.mod", "", "", 404},
		{"/login", "", "", 404},
	} {
		t.Run(tt.path, func(t *testing.T) {
			req, err := http.NewRequest("GET", a.url+tt.path, nil)
			if err != nil {
				t.Fatal(err)
			}
			if tt.origin != "" {
				req.Header.Set("Origin", tt.origin)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			if err != nil || resp.StatusCode != tt.status || !strings.Contains(string(body), tt.content) {
				t.Fatalf("status=%d, want %d and %q, err=%v", resp.StatusCode, tt.status, tt.content, err)
			}
			if tt.path == "/" && (resp.Request.URL.Path != "/local/peers.html" || !strings.Contains(resp.Header.Get("Content-Security-Policy"), "frame-ancestors 'self'")) {
				t.Errorf("入口または CSP が不正: %v, %v", resp.Request.URL, resp.Header)
			}
		})
	}
}
