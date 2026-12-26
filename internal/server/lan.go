package server

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"path"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/shinyaoguri/pochi/internal/protocol"
)

// LANPagePath は、トークンを Cookie に替えるページの場所。トークンを `#` のあとに付けて渡す
// (フラグメントはサーバーへ送られないので、ログにも Referer にも残らない)。
const LANPagePath = "/login"

const (
	// cookieName は固有の名前にする。Cookie はポートを区別しないので、同じ Mac のほかのサーバーのものと混ざる。
	cookieName = "pochi_lan_view"
	// cookieLife は Cookie の期限。ページを開くか SSE をつなぎ直すたびに延びる。
	cookieLife = 90 * 24 * time.Hour
	// cookieRenewAfter は、Cookie を出し直すまでに空ける時間。
	cookieRenewAfter = 24 * time.Hour
	// cookieContext は、トークンから Cookie の署名を作るときに混ぜる文字列。Cookie の形を変えたら、これも変える。
	cookieContext = "pochi lan view cookie v1\n"

	// maxLoginBody は、トークンを渡す本文の上限。
	maxLoginBody = 1 << 10
	// bodyTimeout は、本文のあるリクエストを読み切るまでの上限。
	bodyTimeout = 5 * time.Second
	// maxLANConns は、LAN から同時に張れる接続の数。この Mac の中の待ち受けとは別に数える。
	// 見る人は 32 人まで (DefaultMaxEventClients) で、ブラウザは 1 人につき 6 本まで張る。
	maxLANConns = 256
	// rejectLogInterval は、合わないトークンを受け取ったことを記録する間隔の下限 (ログは回していない)。
	rejectLogInterval = time.Minute

	// agentParam は、標準 renderer がどのエージェントを読むかを受け取るクエリ (docs/design/renderer.md)。
	agentParam = "agent"
)

// loginFiles はトークンを Cookie に替えるページ。認証の無い相手に見せるのは、これだけ。
//
//go:embed login
var loginFiles embed.FS

// 自分のオリジンの外からは何も読み込ませず、よそのページの中にも入れさせない。
// renderer は、一覧のページ (peers.html) が同じオリジンの iframe に並べるので、同じオリジンの中にだけは入れる (docs/decisions/0064)。
const (
	loginCSP    = "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"
	rendererCSP = "default-src 'none'; script-src 'self' 'wasm-unsafe-eval'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; media-src 'self'; font-src 'self'; " +
		"worker-src 'self' blob:; connect-src 'self'; frame-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'self'"
)

// peersPage は、別の端末向けの待ち受けの入口になる一覧のページ (renderer/peers.html)。この Mac と仲間の全員を並べる。
const peersPage = "peers.html"

// LANOptions は、別の端末から見せるための待ち受けの設定。
type LANOptions struct {
	// Token は、いまの閲覧のトークンを返す。空文字列なら誰も通さない。リクエストのたびに呼ぶので、作り直せばすぐに効く。必須。
	Token func() string
	// Names は、この Mac を指す名前 (例: "mac-mini-1.local") を返す。Host ヘッダーの検査に使う。
	// IP アドレスは、つながった先のアドレスと比べるので、ここに入れなくてよい。
	Names func() []string
	// Renderer は、ルートで配る静的ファイル。中身は解釈しない。必須。
	Renderer fs.FS
	// Now は時計。nil なら time.Now。
	Now func() time.Time
}

// lan は、別の端末から見せるための待ち受けが持つもの。
type lan struct {
	LANOptions
	login, renderer map[string]staticFile
	logf            func(string, ...any)
	maxConns        int64
	// peerEvents は、仲間を名乗る SSE の接続の枠。ブラウザの枠 (Server.events) とは別に数える。
	peerEvents eventPool

	mu         sync.Mutex
	lastReject time.Time
}

// staticFile は配る静的ファイル 1 つ。
type staticFile struct {
	contentType, etag string
	data              []byte
}

// contentTypes は拡張子ごとの Content-Type。OS の設定で変わる mime.TypeByExtension には頼らない
// (nosniff を付けるので、型が違うと module script が動かない)。
var contentTypes = map[string]string{
	".html": "text/html; charset=utf-8", ".js": "text/javascript; charset=utf-8", ".mjs": "text/javascript; charset=utf-8",
	".css": "text/css; charset=utf-8", ".json": "application/json; charset=utf-8", ".wasm": "application/wasm",
	".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif", ".webp": "image/webp",
	".svg": "image/svg+xml", ".woff2": "font/woff2",
}

func newLAN(opts LANOptions, logf func(string, ...any)) (*lan, error) {
	if opts.Token == nil || opts.Renderer == nil {
		return nil, errors.New("server: LAN に見せるには Token と Renderer が要る")
	}
	if opts.Names == nil {
		opts.Names = func() []string { return nil }
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	l := &lan{LANOptions: opts, logf: logf, maxConns: maxLANConns}
	l.peerEvents.limit = MaxPeerEventClients
	page, err := fs.Sub(loginFiles, "login")
	if err == nil {
		l.login, err = loadStatic(page)
	}
	if err == nil {
		l.renderer, err = loadStatic(opts.Renderer)
	}
	if err != nil {
		return nil, fmt.Errorf("server: 配る静的ファイルを読めない: %w", err)
	}
	if _, ok := l.renderer["index.html"]; !ok {
		return nil, errors.New("server: renderer に index.html が無い")
	}
	return l, nil
}

// loadStatic は fsys のファイルをすべて読む。配るときは名前で引くだけなので、`..` などで外へ出る道が無い。
func loadStatic(fsys fs.FS) (map[string]staticFile, error) {
	files := map[string]staticFile{}
	err := fs.WalkDir(fsys, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := fs.ReadFile(fsys, name)
		if err != nil {
			return err
		}
		contentType, ok := contentTypes[path.Ext(name)]
		if !ok {
			contentType = "application/octet-stream"
		}
		sum := sha256.Sum256(data)
		files[name] = staticFile{contentType: contentType, etag: `"` + hex.EncodeToString(sum[:16]) + `"`, data: data}
		return nil
	})
	return files, err
}

// serveLAN は、別の端末からのリクエストに答える。
//
// 認証の無い相手に答えるのは、トークンを Cookie に替えるページと、その入口 (POST /login) だけ。
// 接続元がこの Mac の中でも同じに扱う。トークン無しで読めるのは、ループバックだけで待ち受ける別の Server のほう。
func (s *Server) serveLAN(w http.ResponseWriter, r *http.Request) {
	l := s.lan
	if r.ContentLength != 0 {
		// 本文を少しずつ送って接続を握り続けられないようにする
		_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(bodyTimeout))
	}
	if !l.hostAllowed(r) {
		http.Error(w, "forbidden host", http.StatusForbidden)
		return
	}
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	// 配るページはすべてこのサーバーのもの。ほかのオリジンのページからは、書くことも読むこともさせない (CORS のヘッダーは返さない)
	if origin := r.Header.Get("Origin"); origin != "" && origin != "http://"+strings.ToLower(r.Host) {
		http.Error(w, "forbidden origin", http.StatusForbidden)
		return
	}

	switch r.Method {
	case http.MethodGet, http.MethodHead:
	case http.MethodPost:
		if r.URL.Path == LANPagePath {
			l.serveLogin(w, r)
			return
		}
		if r.URL.Path == TreatPath {
			s.serveTreat(w, r)
			return
		}
		fallthrough
	default:
		allow := "GET, HEAD"
		if r.URL.Path == LANPagePath {
			allow += ", POST"
		}
		h.Set("Allow", allow)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	name := strings.TrimPrefix(r.URL.Path, "/")
	if r.URL.Path == LANPagePath {
		name = "login.html"
	}
	if file, ok := l.login[name]; ok {
		h.Set("Content-Security-Policy", loginCSP)
		s.serveStatic(w, r, file)
		return
	}

	root := name == "" || name == "index.html"
	// page は、人が開く入口。認証が無ければトークンを渡すページへ送り、開くたびに Cookie を延ばす
	page := root || name == peersPage
	token := l.Token()
	cookie, issued, ok := l.authenticated(r, token)
	if !ok {
		h.Set("Cache-Control", "no-store")
		if page {
			// フラグメントはブラウザが引き継ぐので、ルートに付けたトークンも届く
			http.Redirect(w, r, LANPagePath, http.StatusSeeOther)
			return
		}
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	// 確かめたのと同じトークンで作る。読み直すと、その間に作り直されていたときに、締め出すはずの相手へ新しい Cookie を渡してしまう
	if (page || r.URL.Path == eventsPath || r.URL.Path == protocol.PeerEventsPath) && l.Now().Sub(issued) > cookieRenewAfter {
		l.setCookie(w, token)
	}
	h.Set("Content-Security-Policy", rendererCSP)
	// 開いたままの SSE は、トークンを作り直したら切る。期限は、つなぐときにだけ見る
	alive := func() bool { return signed(cookie, l.Token()) }
	if r.URL.Path == protocol.PeersPath {
		s.servePeers(w, r)
		return
	}
	if s.serveProtocol(w, r, alive) {
		return
	}
	if root {
		name = "index.html"
		// ?agent= の無い入口は、この Mac と仲間を並べる一覧のページへ送る。一覧のページは、1 台ずつ
		// ?agent= (読み先) と ?source=parent (状態は親から受け取る) を付けた renderer を並べる。
		// ?agent= を付けて開けば、今までどおり 1 台分の renderer がこのサーバーを読む
		if !r.URL.Query().Has(agentParam) {
			h.Set("Cache-Control", "no-store")
			http.Redirect(w, r, "/"+peersPage, http.StatusSeeOther)
			return
		}
	}
	file, ok := l.renderer[name]
	if !ok {
		http.NotFound(w, r)
		return
	}
	s.serveStatic(w, r, file)
}

func (s *Server) serveStatic(w http.ResponseWriter, r *http.Request, file staticFile) {
	s.setWriteDeadline(w, displayWriteTimeout)
	h := w.Header()
	h.Set("Content-Type", file.contentType)
	// 毎回確かめ直させる (pochi を更新したら、次に開いたときから新しいものを使わせる)。変わっていなければ 304 で済む
	h.Set("Cache-Control", "private, no-cache")
	h.Set("ETag", file.etag)
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(file.data))
}

// hostAllowed は、Host ヘッダーがこの Mac を指しているかを返す。
//
// IP アドレスは、この接続が実際に届いたアドレスと同じものだけを受ける (DHCP で変わっても追いつく)。
// 名前は Names のものだけ。別の名前を向けさせる攻撃 (DNS rebinding) の手当て。
func (l *lan) hostAllowed(r *http.Request) bool {
	local, ok := r.Context().Value(http.LocalAddrContextKey).(*net.TCPAddr)
	if !ok {
		return false
	}
	host, port, err := net.SplitHostPort(r.Host)
	if err != nil {
		host, port = strings.Trim(r.Host, "[]"), "80"
	}
	if port != strconv.Itoa(local.Port) {
		return false
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		// リンクローカルのゾーン (%en0) は、ブラウザによって付けたり落としたりするので比べない
		return addr.Unmap().WithZone("") == local.AddrPort().Addr().Unmap().WithZone("")
	}
	if strings.EqualFold(host, "localhost") {
		return local.IP.IsLoopback()
	}
	for _, name := range l.Names() {
		if name != "" && strings.EqualFold(host, name) {
			return true
		}
	}
	return false
}

// serveLogin は、トークンを Cookie に替える。Cookie を渡すだけで、状態を変えない。
//
// Content-Type を JSON に限るので、ほかのサイトのフォームからは送れず、fetch なら preflight が要る (答えない)。
// トークンは 1 台に 1 つで利用者の区別が無いから、よそから叩かせて別人として入れる (login CSRF) ことも起きない。
func (l *lan) serveLogin(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mediaType != "application/json" {
		http.Error(w, "unsupported media type", http.StatusUnsupportedMediaType)
		return
	}
	var body struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxLoginBody)).Decode(&body); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	token := l.Token()
	if !sameToken(body.Token, token) {
		l.logReject(r.RemoteAddr)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	l.setCookie(w, token)
	w.WriteHeader(http.StatusNoContent)
}

// serveTreat は、部屋におやつをあげる。入っている相手だけが使え、変わるのは画面の演出だけ (docs/decisions/0071)。
//
// よそのページからは、Origin の検査 (serveLAN) と Cookie の SameSite=Strict で送れない。間隔が空いていなければ 429 と、待つ秒数を返す。
// 本文は読まない。
func (s *Server) serveTreat(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	if _, _, ok := s.lan.authenticated(r, s.lan.Token()); !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if s.treat == nil {
		http.NotFound(w, r)
		return
	}
	if wait := s.treat(); wait > 0 {
		h.Set("Retry-After", strconv.Itoa(int((wait+time.Second-1)/time.Second)))
		http.Error(w, "too soon", http.StatusTooManyRequests)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// sameToken は、渡されたトークンが正しいかを、どこまで合っていたかが時間に出ない形で比べる。
// 先にハッシュにするので、長さの違いも出ない。トークンが無いときは、空文字列を渡されても通さない。
func sameToken(got, want string) bool {
	a, b := sha256.Sum256([]byte(got)), sha256.Sum256([]byte(want))
	return hmac.Equal(a[:], b[:]) && want != ""
}

// logReject は、合わないトークンを受け取ったことを、間隔を空けて記録する。渡された値は書かない。
func (l *lan) logReject(remote string) {
	now := l.Now()
	l.mu.Lock()
	quiet := !l.lastReject.IsZero() && now.Sub(l.lastReject) < rejectLogInterval
	if !quiet {
		l.lastReject = now
	}
	l.mu.Unlock()
	if !quiet {
		l.logf("LAN からの閲覧: 合わないトークンを受け取りました (接続元 %s)", remote)
	}
}

// setCookie は、token から作った Cookie を渡す。
//
// 中身は「出した時刻.その署名」で、トークンそのものは入れない (Cookie はポートを区別せず、同じ Mac のほかのサーバーにも送られる)。
// 署名の鍵がトークンなので、作り直すと前の Cookie はすべて効かなくなり、出した Cookie を覚えておく必要も無い。
// 平文の HTTP なので Secure は付けられない。
func (l *lan) setCookie(w http.ResponseWriter, token string) {
	issued := strconv.FormatInt(l.Now().Unix(), 10)
	http.SetCookie(w, &http.Cookie{
		Name: cookieName, Value: issued + "." + cookieSignature(token, issued),
		Path: "/", MaxAge: int(cookieLife / time.Second), HttpOnly: true, SameSite: http.SameSiteStrictMode,
	})
}

func cookieSignature(token, issued string) string {
	mac := hmac.New(sha256.New, []byte(token))
	mac.Write([]byte(cookieContext + issued))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// signed は、value が token で作った Cookie かを返す。期限は見ない。
func signed(value, token string) bool {
	issued, signature, ok := strings.Cut(value, ".")
	return ok && token != "" && hmac.Equal([]byte(signature), []byte(cookieSignature(token, issued)))
}

// authenticated は、token で作った、期限の切れていない Cookie があれば、その値と出した時刻を返す。
func (l *lan) authenticated(r *http.Request, token string) (value string, issued time.Time, ok bool) {
	for _, c := range r.CookiesNamed(cookieName) {
		if !signed(c.Value, token) {
			continue
		}
		seconds, _, _ := strings.Cut(c.Value, ".")
		unix, err := strconv.ParseInt(seconds, 10, 64)
		if err != nil {
			continue
		}
		if issued = time.Unix(unix, 0); l.Now().Sub(issued) < cookieLife {
			return c.Value, issued, true
		}
	}
	return "", time.Time{}, false
}

// connLimiter は、同時に張れる接続を limit までにする net.Listener。超えた分は受け取ってすぐ閉じる。
type connLimiter struct {
	net.Listener
	limit int64
	open  atomic.Int64
}

func limitConns(ln net.Listener, limit int64) net.Listener {
	return &connLimiter{Listener: ln, limit: limit}
}

func (l *connLimiter) Accept() (net.Conn, error) {
	for {
		conn, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if l.open.Add(1) <= l.limit {
			return &limitedConn{Conn: conn, release: sync.OnceFunc(func() { l.open.Add(-1) })}, nil
		}
		l.open.Add(-1)
		conn.Close()
	}
}

type limitedConn struct {
	net.Conn
	release func()
}

func (c *limitedConn) Close() error {
	c.release()
	return c.Conn.Close()
}
