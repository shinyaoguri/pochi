// Package server は、状態プロトコル v1 (docs/design/state-protocol.md) を HTTP で配る。
//
//   - GET /v1/state — 現在の snapshot
//   - GET /v1/events — Server-Sent Events。接続直後と、変わるたびに snapshot
//   - GET /v1/display/... — 設定リポジトリの display/ のファイル (中身は解釈しない)
//   - GET /v1/peers/events — この Mac と仲間の状態を 1 本で送る SSE (一覧のページが読む。peers.go)
//   - GET /peers/<マシン ID>/v1/display/... — 仲間の display/ の中継 (peers.go)
//
// ランナーやジョブを操作する入口は無い。書き込みは、別の端末向けの待ち受けのおやつ (POST /v1/room/treat。画面の演出だけ) に限る。
// 誰に読ませるかは次の 3 つで絞る (docs/decisions/0023)。
//
//   - 待ち受けるアドレス (呼ぶ側が決める。既定は 127.0.0.1)
//   - Host ヘッダー: 自分のアドレス宛てのリクエストだけを受ける (DNS rebinding で別の名前から向けさせない)
//   - Origin ヘッダー: 許可したオリジンにだけ CORS のヘッダーを返し、それ以外のオリジンからのリクエストは断る
//
// この Mac の外から届くアドレスで待ち受けるときは、Options.LAN を渡した別の Server にする (lan.go。docs/decisions/0033)。
// そちらは、トークンを Cookie に替えた相手にだけ読ませる。
//
// snapshot をどう組み立てるかは知らない (Source から受け取るだけ)。
package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/shinyaoguri/pochi/internal/protocol"
)

const (
	statePath     = "/v1/state"
	eventsPath    = "/v1/events"
	displayPrefix = "/v1/display/"
	// ActivityPath は、ランナーがジョブを実行中かのエージェントの判定 (renderer は使わない。この Mac の中の待ち受けだけ)。
	ActivityPath = "/v1/agent/activity"
	// StatsPath は、ジョブと稼働の期間ごとの集計 (この Mac の中の待ち受けだけ)。
	StatsPath = "/v1/agent/stats"
	// TreatPath は、部屋におやつをあげる POST (別の端末向けの待ち受けだけ)。
	TreatPath = "/v1/room/treat"

	// DefaultKeepAlive は、SSE の接続に何も送らないまま過ぎたらコメント行を送る間隔。
	// 途中の機器や ブラウザ が、黙った接続を切らないようにする。
	DefaultKeepAlive = 15 * time.Second
	// DefaultWriteTimeout は、1 回の書き込みを待つ上限。読まないクライアントの接続は、これで切る。
	DefaultWriteTimeout = 10 * time.Second
	// DefaultMaxEventClients は、同時に張れる SSE の接続の数。タブを開くごとに接続を使う。
	DefaultMaxEventClients = 32

	// displayWriteTimeout は display/ のファイル 1 つを送り切るまでの上限 (1 ファイルは 16 MiB まで — docs/decisions/0021)。
	displayWriteTimeout = 60 * time.Second
	// shutdownTimeout は、終了のときに処理中のリクエストを待つ上限。
	shutdownTimeout = 5 * time.Second
	// maxDisplayPath は display/ の下のパスの長さの上限。
	maxDisplayPath = 1024
	// maxActivityRunners は、1 回で判定を問い合わせられるランナーの数の上限。
	maxActivityRunners = 64
	// maxRunnerName は、判定を問い合わせるランナーの名前の長さの上限 (GitHub のランナー名は 64 文字まで)。
	maxRunnerName = 64

	// keepAliveLine は SSE のコメント行。クライアント (EventSource) は読み捨てる。
	keepAliveLine = ": keep-alive\n\n"
)

// Source は配る snapshot の出どころ (internal/state の Model)。
type Source interface {
	// Snapshot は現在の snapshot を返す。
	Snapshot() protocol.Snapshot
	// Subscribe は、snapshot が変わったかもしれないときに 1 つ値が届くチャネルを返す。
	// 受け取りが遅れた分の通知は 1 つにまとまり、送る側は待たない。cancel で通知を止める。
	Subscribe() (changed <-chan struct{}, cancel func())
}

// Options は Server の設定。
type Options struct {
	// Source は snapshot の出どころ。必須。
	Source Source
	// AllowedOrigins は CORS で読ませるオリジン (例: "http://localhost:5173")。
	// 空なら、ブラウザのほかのオリジンのページからは読めない (Origin を送らない curl などは読める)。
	// "*" は書けない。"null" (file:// のページや sandbox の iframe が名乗る) は書けるが、
	// どのサイトからでも名乗れるので、開発のときだけにする。
	AllowedOrigins []string
	// AllowedHosts は、待ち受けるアドレスのほかに受け付ける Host ヘッダー (例: "mac-mini-1.local")。
	// ポートを省くと、待ち受けるポートを補う。
	AllowedHosts []string
	// DisplayDir は、いま配る display/ のディレクトリを返す。配るものが無いときは空文字列。
	// リクエストのたびに呼ぶので、設定のリビジョンが替われば次のリクエストから新しいほうを配る。nil なら何も配らない。
	DisplayDir func() string
	// Activity は、名前のランナーがジョブを実行中かの判定 ("busy"・"idle"・"unknown") を返す。
	// pochi setup が、ランナーを入れ直す前に、設定の同期と同じ判定を読むのに使う (#248)。
	// リクエストのたびに呼ぶ。nil なら ActivityPath は 404。LAN の待ち受けでは使わない。
	Activity func(name string) string
	// Stats は、期間 [from, to) のジョブと稼働の集計を返す (JSON にして返す。docs/decisions/0052)。
	// `pochi stats` と標準 renderer が読む。リクエストのたびに呼ぶ。nil なら StatsPath は 404。LAN の待ち受けでは使わない。
	Stats func(from, to time.Time) (any, error)
	// Treat は、部屋におやつをあげる (docs/decisions/0071)。間隔が空いていなければ何もせず、待つ長さを返す。
	// 別の端末向けの待ち受けだけが使う。認証の無い、この Mac の中の待ち受けでは受け付けない (ジョブからも書けてしまう)。nil なら TreatPath は 404。
	Treat func() (wait time.Duration)
	// Peers は仲間の名簿 (docs/decisions/0064)。nil なら、仲間の口 (/v1/peers/events・/peers/...) はこの Mac だけを見せる。
	// この Mac の中の待ち受けでは、仲間の snapshot を要約して出す (docs/decisions/0065)。名簿 (/v1/peers) と名乗りは、別の端末向けの待ち受けだけ。
	Peers Peers
	// LocalRenderer はこの Mac だけの /local/ で配る静的ファイル。nil なら配らない。
	LocalRenderer fs.FS
	// LAN を渡すと、別の端末から見せるための待ち受けになる。AllowedOrigins・AllowedHosts は使わない。
	LAN *LANOptions

	// KeepAlive・WriteTimeout・MaxEventClients は、0 以下なら既定値。
	KeepAlive       time.Duration
	WriteTimeout    time.Duration
	MaxEventClients int
	// NewTicker は keep-alive の周期を刻む時計。既定は time.NewTicker。
	NewTicker func(time.Duration) (ticks <-chan time.Time, stop func())
	// Logf は、応答できなかった理由などを記録する。nil なら記録しない。
	Logf func(format string, args ...any)
}

// Server は状態プロトコルを配る HTTP サーバー。
type Server struct {
	source        Source
	origins       map[string]bool
	extraHosts    []string
	displayDir    func() string
	activity      func(string) string
	stats         func(from, to time.Time) (any, error)
	treat         func() time.Duration
	keepAlive     time.Duration
	writeTimeout  time.Duration
	newTicker     func(time.Duration) (<-chan time.Time, func())
	logf          func(string, ...any)
	peers         Peers // nil なら仲間を持たない
	localRenderer map[string]staticFile
	lan           *lan // nil なら、この Mac の中だけに配る

	// events は SSE の接続の枠 (仲間を名乗る接続は、別の端末向けの待ち受けでは lan.peerEvents で数える)。
	events eventPool
}

// New は Server を作る。許可するオリジンの書き方が誤っていればエラーにする。
func New(opts Options) (*Server, error) {
	if opts.Source == nil {
		return nil, errors.New("server: Source が無い")
	}
	s := &Server{
		source:       opts.Source,
		origins:      map[string]bool{},
		extraHosts:   opts.AllowedHosts,
		displayDir:   opts.DisplayDir,
		activity:     opts.Activity,
		stats:        opts.Stats,
		treat:        opts.Treat,
		keepAlive:    opts.KeepAlive,
		writeTimeout: opts.WriteTimeout,
		newTicker:    opts.NewTicker,
		logf:         opts.Logf,
		peers:        opts.Peers,
	}
	s.events.limit = int64(opts.MaxEventClients)
	for _, raw := range opts.AllowedOrigins {
		origin, err := normalizeOrigin(raw)
		if err != nil {
			return nil, err
		}
		s.origins[origin] = true
	}
	for _, host := range opts.AllowedHosts {
		if host == "" || strings.ContainsAny(host, "/ \t") {
			return nil, fmt.Errorf("server: 受け付ける Host %q が誤っている (ホスト名か ホスト名:ポート)", host)
		}
	}
	if s.keepAlive <= 0 {
		s.keepAlive = DefaultKeepAlive
	}
	if s.writeTimeout <= 0 {
		s.writeTimeout = DefaultWriteTimeout
	}
	if s.events.limit <= 0 {
		s.events.limit = DefaultMaxEventClients
	}
	if s.newTicker == nil {
		s.newTicker = func(d time.Duration) (<-chan time.Time, func()) {
			t := time.NewTicker(d)
			return t.C, t.Stop
		}
	}
	if s.logf == nil {
		s.logf = func(string, ...any) {}
	}
	if opts.LAN != nil {
		var err error
		if s.lan, err = newLAN(*opts.LAN, s.logf); err != nil {
			return nil, err
		}
	} else if opts.LocalRenderer != nil {
		files, err := loadStatic(opts.LocalRenderer)
		if err != nil {
			return nil, fmt.Errorf("server: ローカル表示を読めない: %w", err)
		}
		s.localRenderer = files
	}
	return s, nil
}

// normalizeOrigin は、許可するオリジンの書き方を確かめ、ブラウザが Origin ヘッダーに載せる形 (小文字) にそろえる。
func normalizeOrigin(raw string) (string, error) {
	if raw == "null" {
		return raw, nil
	}
	if raw == "*" {
		return "", errors.New(`server: 許可するオリジンに "*" は書けない (同じ Mac で開いたほかのサイトから状態を読めてしまう)`)
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return "", fmt.Errorf("server: 許可するオリジン %q が誤っている (scheme://host[:port] の形で、末尾の / やパスは付けない)", raw)
	}
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host), nil
}

// Serve は ln で待ち受け、ctx が終わるまで配り続ける。ctx が終わると、張ったままの SSE の接続も閉じて nil を返す。
// ln は Serve が閉じる。
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	if s.lan != nil {
		ln = limitConns(ln, s.lan.maxConns)
	}
	srv := &http.Server{
		Handler:           s.Handler(ln.Addr()),
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
		// リクエストの文脈を ctx につなぐ。ctx が終わると、SSE のハンドラーが自分で戻る
		// (http.Server.Shutdown は、応答の途中の接続が終わるのを待つだけで、切ってはくれない)
		BaseContext: func(net.Listener) context.Context { return ctx },
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			// 待っても終わらない接続は切る
			srv.Close()
		}
	}()
	err := srv.Serve(ln)
	if errors.Is(err, http.ErrServerClosed) {
		<-done
		return nil
	}
	return fmt.Errorf("server: 待ち受けに失敗した: %w", err)
}

// Handler は、addr で待ち受けるときのハンドラーを返す。addr は Host ヘッダーの検査に使う。
func (s *Server) Handler(addr net.Addr) http.Handler {
	if s.lan != nil {
		return http.HandlerFunc(s.serveLAN)
	}
	hosts := s.allowedHosts(addr)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 別の名前でこのサーバーへ向けさせる攻撃 (DNS rebinding) を避けるため、自分のアドレス宛てだけを受ける。
		// 向けさせられたページから見ると同じオリジンなので、Origin の検査では防げない
		if !hosts[strings.ToLower(r.Host)] {
			http.Error(w, "forbidden host", http.StatusForbidden)
			return
		}
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		// 応答がオリジンごとに変わることを、途中のキャッシュに伝える
		h.Add("Vary", "Origin")
		if origin := r.Header.Get("Origin"); origin != "" {
			if !s.origins[origin] && (s.localRenderer == nil || origin != "http://"+strings.ToLower(r.Host)) {
				http.Error(w, "forbidden origin", http.StatusForbidden)
				return
			}
			h.Set("Access-Control-Allow-Origin", origin)
		}
		if r.Method == http.MethodOptions {
			s.servePreflight(w, r)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			h.Set("Allow", "GET, HEAD, OPTIONS")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if s.localRenderer != nil {
			if r.URL.Path == "/" {
				h.Set("Cache-Control", "no-store")
				http.Redirect(w, r, "/local/"+peersPage, http.StatusSeeOther)
				return
			}
			if name, ok := strings.CutPrefix(r.URL.Path, "/local/"); ok {
				file, found := s.localRenderer[name]
				if !found {
					http.NotFound(w, r)
					return
				}
				h.Set("Content-Security-Policy", rendererCSP)
				h.Set("Referrer-Policy", "no-referrer")
				h.Set("Cross-Origin-Resource-Policy", "same-origin")
				s.serveStatic(w, r, file)
				return
			}
		}
		if r.URL.Path == ActivityPath {
			s.serveActivity(w, r)
			return
		}
		if r.URL.Path == StatsPath {
			s.serveStats(w, r)
			return
		}
		if !s.serveProtocol(w, r, nil) {
			http.NotFound(w, r)
		}
	})
}

// ActivityResponse は ActivityPath の応答の本文。
type ActivityResponse struct {
	Runners []RunnerActivity `json:"runners"`
}

// RunnerActivity は、ランナー 1 つの判定。
type RunnerActivity struct {
	Name string `json:"name"`
	// Activity は "busy"・"idle"・"unknown" のどれか。
	Activity string `json:"activity"`
}

// serveActivity は、クエリの runner (繰り返し可) に並べたランナーの判定を、同じ順で返す。
// 判定はエージェントの配線が決めるもので、ここは中身を解釈しない。
func (s *Server) serveActivity(w http.ResponseWriter, r *http.Request) {
	if s.activity == nil {
		http.NotFound(w, r)
		return
	}
	names := r.URL.Query()["runner"]
	if len(names) == 0 || len(names) > maxActivityRunners {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	resp := ActivityResponse{Runners: make([]RunnerActivity, 0, len(names))}
	for _, name := range names {
		if name == "" || len(name) > maxRunnerName {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		resp.Runners = append(resp.Runners, RunnerActivity{Name: name, Activity: s.activity(name)})
	}
	data, err := json.Marshal(resp)
	if err != nil {
		s.logf("server: 判定を JSON にできない: %v", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	s.setWriteDeadline(w, s.writeTimeout)
	h := w.Header()
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Length", strconv.Itoa(len(data)+1))
	if r.Method == http.MethodHead {
		return
	}
	w.Write(append(data, '\n'))
}

// serveProtocol は状態プロトコルのパス (仲間の口を含む) に答える。そのどれでもなければ、何もせずに false を返す。
// alive は SSE に渡す。
func (s *Server) serveProtocol(w http.ResponseWriter, r *http.Request, alive func() bool) bool {
	switch {
	case r.URL.Path == statePath:
		s.serveState(w, r)
	case r.URL.Path == eventsPath:
		s.serveEvents(w, r, alive)
	case strings.HasPrefix(r.URL.Path, displayPrefix):
		s.serveDisplay(w, r, strings.TrimPrefix(r.URL.Path, displayPrefix))
	case r.URL.Path == protocol.PeerEventsPath:
		s.servePeerEvents(w, r, alive)
	case strings.HasPrefix(r.URL.Path, protocol.PeerDisplayPrefix):
		s.servePeerDisplay(w, r, strings.TrimPrefix(r.URL.Path, protocol.PeerDisplayPrefix))
	default:
		return false
	}
	return true
}

// allowedHosts は、受け付ける Host ヘッダーの集合を返す。
// ループバックか、すべてのアドレスで待ち受けるときは、ループバックの名前 (127.0.0.1・localhost・[::1]) を受け付ける。
func (s *Server) allowedHosts(addr net.Addr) map[string]bool {
	hosts := map[string]bool{}
	port := ""
	if tcp, ok := addr.(*net.TCPAddr); ok {
		port = strconv.Itoa(tcp.Port)
		if tcp.IP.IsLoopback() || tcp.IP.IsUnspecified() || tcp.IP == nil {
			for _, name := range []string{"127.0.0.1", "localhost", "::1"} {
				hosts[net.JoinHostPort(name, port)] = true
			}
		}
		if tcp.IP != nil && !tcp.IP.IsUnspecified() {
			hosts[net.JoinHostPort(tcp.IP.String(), port)] = true
		}
	} else {
		hosts[strings.ToLower(addr.String())] = true
	}
	for _, host := range s.extraHosts {
		host = strings.ToLower(host)
		if _, _, err := net.SplitHostPort(host); err != nil && port != "" {
			host = net.JoinHostPort(strings.Trim(host, "[]"), port)
		}
		hosts[host] = true
	}
	return hosts
}

// servePreflight は CORS の preflight に答える。ここへ来るのは、Origin が無いか、許可したオリジンのリクエストだけ。
func (s *Server) servePreflight(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Allow", "GET, HEAD, OPTIONS")
	if r.Header.Get("Origin") != "" {
		h.Set("Access-Control-Allow-Methods", "GET, HEAD")
		h.Set("Access-Control-Allow-Headers", "Cache-Control, Last-Event-ID")
		h.Set("Access-Control-Max-Age", "600")
	}
	w.WriteHeader(http.StatusNoContent)
}

// snapshotJSON は現在の snapshot を 1 行の JSON にする。
func (s *Server) snapshotJSON() ([]byte, error) {
	data, err := json.Marshal(s.source.Snapshot())
	if err != nil {
		return nil, fmt.Errorf("server: snapshot を JSON にできない: %w", err)
	}
	return data, nil
}

func (s *Server) serveState(w http.ResponseWriter, r *http.Request) {
	data, err := s.snapshotJSON()
	if err != nil {
		s.logf("%v", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	s.setWriteDeadline(w, s.writeTimeout)
	h := w.Header()
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Length", strconv.Itoa(len(data)+1))
	if r.Method == http.MethodHead {
		return
	}
	w.Write(append(data, '\n'))
}

// serveEvents は snapshot を Server-Sent Events で配る。接続直後に 1 回送り、以降は中身が変わったときだけ送る。
//
// 接続ごとに自分の購読と自分のゴルーチンを持つので、読むのが遅いクライアントが止めるのは自分の接続だけ。
// 通知は 1 つにまとまるので、遅れたクライアントにも溜めずに最新の snapshot を送る。
//
// alive が nil でなければ、書くたびに先に確かめ、false になったら接続を終える (トークンが作り直されたとき)。
//
// 別の端末向けの待ち受けでは、仲間を名乗る接続 (protocol.PeerIDHeader) を、ブラウザとは別の枠で数え、名簿へ知らせる。
func (s *Server) serveEvents(w http.ResponseWriter, r *http.Request, alive func() bool) {
	pool := s.eventPool(r)
	if !pool.acquire() {
		http.Error(w, "too many event streams", http.StatusServiceUnavailable)
		return
	}
	defer pool.release()

	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	if r.Method == http.MethodHead {
		return
	}
	s.announce(r)

	// 先に購読する。最初の snapshot を作ってから購読するまでの間の変化を取りこぼさない
	changed, cancel := s.source.Subscribe()
	defer cancel()
	ticks, stop := s.newTicker(s.keepAlive)
	defer stop()

	var last []byte
	write := s.sseWriter(w, alive)
	send := func() error {
		data, err := s.snapshotJSON()
		if err != nil {
			s.logf("%v", err)
			return nil
		}
		// 通知は「変わったかもしれない」なので、同じ中身なら送らない
		if bytes.Equal(data, last) {
			return nil
		}
		last = data
		return write([]byte("event: "+protocol.EventSnapshot+"\ndata: "), data, []byte("\n\n"))
	}

	if err := send(); err != nil {
		return
	}
	for {
		select {
		case <-r.Context().Done():
			// クライアントが切ったか、サーバーが終わる
			return
		case <-changed:
			if err := send(); err != nil {
				return
			}
		case <-ticks:
			if err := write([]byte(keepAliveLine)); err != nil {
				return
			}
		}
	}
}

// sseWriter は、SSE の接続に書く関数を返す。書くたびに alive (nil なら確かめない) を確かめ、期限を付けて書き、送り出す。
func (s *Server) sseWriter(w http.ResponseWriter, alive func() bool) func(chunks ...[]byte) error {
	rc := http.NewResponseController(w)
	return func(chunks ...[]byte) error {
		if alive != nil && !alive() {
			return errors.New("server: 見せてよい相手ではなくなった")
		}
		s.setWriteDeadline(w, s.writeTimeout)
		for _, chunk := range chunks {
			if _, err := w.Write(chunk); err != nil {
				return err
			}
		}
		return rc.Flush()
	}
}

// setWriteDeadline は、これからの書き込みを d で打ち切るようにする。読まないクライアントに接続を握らせ続けない。
func (s *Server) setWriteDeadline(w http.ResponseWriter, d time.Duration) {
	// 期限を付けられない ResponseWriter (テスト用の記録器など) では何もしない
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(d))
}

// serveDisplay は display/ の下のファイル 1 つを、中身を解釈せずに返す。
//
// 配るのは通常のファイルだけ。ディレクトリの一覧・シンボリックリンク・ドットで始まる名前は 404 にする。
// 開くのは os.Root を通すので、名前の検査に漏れがあっても display/ の外は開かれない。
func (s *Server) serveDisplay(w http.ResponseWriter, r *http.Request, name string) {
	dir := ""
	if s.displayDir != nil {
		dir = s.displayDir()
	}
	if dir == "" || !validDisplayPath(name) {
		http.NotFound(w, r)
		return
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer root.Close()

	// 途中の要素も含めて、シンボリックリンクをたどらない。設定リポジトリの検査 (pochi validate) が弾くので
	// ふつうは無いが、手元のディレクトリを配るときにもリンクの先を配らないようにする
	parts := strings.Split(name, "/")
	for i := range parts {
		info, err := root.Lstat(strings.Join(parts[:i+1], "/"))
		if err != nil {
			http.NotFound(w, r)
			return
		}
		last := i == len(parts)-1
		if (!last && !info.IsDir()) || (last && !info.Mode().IsRegular()) {
			http.NotFound(w, r)
			return
		}
	}
	f, err := root.Open(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}

	s.setWriteDeadline(w, displayWriteTimeout)
	h := w.Header()
	// 毎回確かめ直させる (リビジョンが替わったあとに古いファイルを使わせない)。変わっていなければ 304 で済む
	h.Set("Cache-Control", "no-cache")
	// 中身は宣言 (JSON と画像) だけのはず (docs/design/character-pack.md)。HTML が置かれていても、
	// このサーバーのオリジンのページとしてスクリプトを動かさせない
	h.Set("Content-Security-Policy", "sandbox; default-src 'none'")
	http.ServeContent(w, r, path.Base(name), info.ModTime(), f)
}

// validDisplayPath は、display/ の下のパスとして受け付ける形かを返す。
// 空の要素・`.`・`..`・ドットで始まる名前・バックスラッシュ・制御文字を含むものは受け付けない。
func validDisplayPath(name string) bool {
	if name == "" || len(name) > maxDisplayPath {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if part == "" || strings.HasPrefix(part, ".") {
			return false
		}
		for _, c := range part {
			if c == '\\' || c < 0x20 || c == 0x7f {
				return false
			}
		}
	}
	return true
}
