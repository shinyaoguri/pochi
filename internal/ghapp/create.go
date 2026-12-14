package ghapp

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"
)

// 既定の接続先。
const (
	DefaultGitHubURL = "https://github.com"
	DefaultAPIURL    = "https://api.github.com"
)

// ローカルのサーバーのパス。
const (
	startPath    = "/"
	callbackPath = "/callback"
	setupPath    = "/setup"
)

// App は作成した GitHub App。秘密情報 (秘密鍵・client secret・webhook secret) は持たない。
type App struct {
	// ID は App ID。設定リポジトリの pochi.yaml (github.app_id) に書く。
	ID int64
	// Slug は URL に使う名前、Name は表示名。
	Slug, Name string
	// Owner は App を持つ organization。
	Owner string
	// InstallURL はインストール画面、SettingsURL は App の設定画面 (秘密鍵の再発行・削除)。
	InstallURL, SettingsURL string
}

// Result は Create の結果。
type Result struct {
	// App は作成した App。作成まで進んでいなければゼロ値 (ID が 0)。
	App App
	// InstallationID はインストール ID。インストールを見届けていなければ 0。
	// setup URL のクエリから受け取っただけの値で、GitHub に確かめてはいない (docs/decisions/0016)。
	// 使う側は App の JWT で確かめる。
	InstallationID int64
}

// KeySaver は、作成直後の App の秘密鍵 (PEM) を保存する。呼ばれるのは 1 回だけで、GitHub から同じ鍵は
// 二度と取れない。pem は呼び出しから戻ったあと消されるので、持ち続けるなら写しを取る。
//
// 保管の実装は #5 が持つ。このパッケージは既定の実装を持たない。
type KeySaver func(ctx context.Context, app App, pem []byte) error

// Options は Create の入力。
type Options struct {
	// Org は App を作る organization、MachineID はそのマシンの ID (pochi.yaml の id)。
	Org, MachineID string
	// Name は App の名前。空なら AppName が決める。
	Name string
	// SaveKey は秘密鍵の保存先 (必須)。
	SaveKey KeySaver
	// OpenBrowser は URL をブラウザで開く。nil なら開かず、Out に URL を出すだけにする。
	OpenBrowser func(url string) error
	// Out は進み具合と、手で開くための URL の出力先。nil なら出さない。秘密情報は出さない。
	Out io.Writer
	// GitHubURL・APIURL は接続先。空なら github.com。テストで差し替える。
	GitHubURL, APIURL string
	// HTTPClient は code の交換に使う。nil なら 30 秒で切るクライアント。
	HTTPClient *http.Client
	// UserAgent は API へ送る User-Agent。空なら "pochi"。
	UserAgent string
}

var (
	// ErrKeyNotSaved は、App は作れたが秘密鍵を保存できなかったときのエラー。
	// Result.App の SettingsURL から鍵を発行し直すか、App を削除してやり直す。
	ErrKeyNotSaved = errors.New("ghapp: 秘密鍵を保存できなかった")
	// ErrNotCreated は、App の作成を見届ける前に待つのをやめた (期限切れ・中断) ときのエラー。
	// 作成画面から pochi に戻っていないだけで、GitHub には App ができていることがある (秘密鍵は pochi に届いていない)。
	// 権限が足りないとは限らない (作成を押していない・画面を閉じた・別のブラウザで開いた、など)。
	ErrNotCreated = errors.New("ghapp: App の作成を見届けられなかった")
	// ErrNotInstalled は、App は作れた (秘密鍵も保存した) が、インストールを見届けられなかったときのエラー。
	// Result.App の InstallURL からあとでインストールできる。
	ErrNotInstalled = errors.New("ghapp: インストールを確認できなかった")
)

// flow の段階。
type phase int

const (
	phaseWaitCallback phase = iota // App の作成を待っている
	phaseExchanging                // code を交換している
	phaseWaitInstall               // インストールを待っている
	phaseDone                      // 終わった (成功でも失敗でも)
)

type flow struct {
	ctx        context.Context
	opts       Options
	host       string // 自分の待ち受けアドレス (Host ヘッダーの検査に使う)
	state      string
	formAction string
	manifest   string // JSON

	mu    sync.Mutex
	phase phase

	appCh     chan appOutcome
	installCh chan installOutcome
}

type appOutcome struct {
	app App
	err error
}

type installOutcome struct {
	id  int64
	err error
}

// Create は manifest フローで App を作り、インストールまで見届ける。ctx が終わるまで待つので、
// 呼び出し側が期限を付ける。
//
// エラーのときも Result.App が埋まっていることがある (ErrKeyNotSaved・ErrNotInstalled)。
// そのとき App は GitHub に残っているので、呼び出し側が利用者へ後始末を案内する。
func Create(ctx context.Context, opts Options) (Result, error) {
	if opts.SaveKey == nil {
		return Result{}, fmt.Errorf("%w: 秘密鍵の保存先 (SaveKey) が無い", ErrInvalidInput)
	}
	name, err := AppName(opts.Org, opts.MachineID, opts.Name)
	if err != nil {
		return Result{}, err
	}
	if opts.GitHubURL == "" {
		opts.GitHubURL = DefaultGitHubURL
	}
	if opts.APIURL == "" {
		opts.APIURL = DefaultAPIURL
	}
	if opts.HTTPClient == nil {
		opts.HTTPClient = &http.Client{Timeout: 30 * time.Second}
	}
	if opts.UserAgent == "" {
		opts.UserAgent = "pochi"
	}
	if opts.Out == nil {
		opts.Out = io.Discard
	}

	state, err := randomState()
	if err != nil {
		return Result{}, err
	}
	// ほかのマシンから届かないよう、ループバックだけで待ち受ける。ポートは OS に任せる
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return Result{}, fmt.Errorf("ghapp: ローカルのサーバーを起動できない: %w", err)
	}
	base := "http://" + ln.Addr().String()
	manifest, err := json.Marshal(NewManifest(name, base+callbackPath, base+setupPath))
	if err != nil {
		ln.Close()
		return Result{}, err
	}

	f := &flow{
		ctx:   ctx,
		opts:  opts,
		host:  ln.Addr().String(),
		state: state,
		formAction: opts.GitHubURL + "/organizations/" + url.PathEscape(opts.Org) +
			"/settings/apps/new?state=" + url.QueryEscape(state),
		manifest:  string(manifest),
		appCh:     make(chan appOutcome, 1),
		installCh: make(chan installOutcome, 1),
	}
	srv := &http.Server{Handler: f.handler(), ReadHeaderTimeout: 10 * time.Second}
	// Shutdown で止めるので、戻り値は常に ErrServerClosed
	go srv.Serve(ln)
	defer func() {
		// 最後のページを返し終えるのを少しだけ待つ (ブラウザが先回りして張った接続は待っても閉じないので、長くは待たない)
		shutdownCtx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if srv.Shutdown(shutdownCtx) != nil {
			srv.Close()
		}
	}()

	startURL := base + startPath
	fmt.Fprintf(opts.Out, "ブラウザで GitHub App %q を作成します。開かないときは、この Mac のブラウザで次の URL を開いてください:\n  %s\n", name, startURL)
	if opts.OpenBrowser != nil {
		if err := opts.OpenBrowser(startURL); err != nil {
			fmt.Fprintf(opts.Out, "ブラウザを開けませんでした (%v)。上の URL を手で開いてください。\n", err)
		}
	}

	var res Result
	var out appOutcome
	select {
	case out = <-f.appCh:
	case <-ctx.Done():
		if !f.abandon() {
			return res, fmt.Errorf("%w (待つのをやめた): %w", ErrNotCreated, ctx.Err())
		}
		// code の交換が始まっていたら App はもう GitHub にあるので、結果を受け取ってから返す
		out = <-f.appCh
	}
	res.App = out.app
	if out.err != nil {
		return res, out.err
	}
	fmt.Fprintf(opts.Out, "App を作成しました (App ID: %d)。続けてブラウザで organization にインストールしてください:\n  %s\n", res.App.ID, res.App.InstallURL)

	select {
	case <-ctx.Done():
		f.finish()
		return res, fmt.Errorf("%w: %w", ErrNotInstalled, ctx.Err())
	case out := <-f.installCh:
		if out.err != nil {
			return res, out.err
		}
		res.InstallationID = out.id
	}
	return res, nil
}

func randomState() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("ghapp: state を作れない: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// abandon は App の作成を待つのをやめる。すでに code の交換へ進んでいたら何もせず true を返す。
func (f *flow) abandon() (exchanging bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.phase != phaseWaitCallback {
		return true
	}
	f.phase = phaseDone
	return false
}

// finish は、これ以上リクエストを受け付けないようにする。
func (f *flow) finish() {
	f.mu.Lock()
	f.phase = phaseDone
	f.mu.Unlock()
}

func (f *flow) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+startPath+"{$}", f.handleStart)
	mux.HandleFunc("GET "+callbackPath, f.handleCallback)
	mux.HandleFunc("GET "+setupPath, f.handleSetup)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 別の名前でこのサーバーへ向けさせる攻撃 (DNS rebinding) を避けるため、自分のアドレス宛てだけを受ける
		if r.Host != f.host {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		mux.ServeHTTP(w, r)
	})
}

var startTmpl = template.Must(template.New("start").Parse(`<!doctype html>
<html lang="ja">
<meta charset="utf-8">
<title>pochi — GitHub App の作成</title>
<body>
<p>GitHub へ移動します。移動しないときはボタンを押してください。</p>
<form id="f" method="post" action="{{.Action}}">
<input type="hidden" name="manifest" value="{{.Manifest}}">
<button type="submit">GitHub で App を作成する</button>
</form>
<script>document.getElementById("f").submit()</script>
</body>
</html>
`))

var messageTmpl = template.Must(template.New("message").Parse(`<!doctype html>
<html lang="ja">
<meta charset="utf-8">
<title>pochi</title>
<body>
<p>{{.}}</p>
</body>
</html>
`))

func writeMessage(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	// 相手が切っただけなので、できることが無い
	_ = messageTmpl.Execute(w, msg)
}

// handleStart は、manifest を GitHub へ POST するフォームを返す。
func (f *flow) handleStart(w http.ResponseWriter, _ *http.Request) {
	f.mu.Lock()
	waiting := f.phase == phaseWaitCallback
	f.mu.Unlock()
	if !waiting {
		writeMessage(w, http.StatusConflict, "この手順はもう進んでいます。ターミナルの表示を確認してください。")
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = startTmpl.Execute(w, struct{ Action, Manifest string }{f.formAction, f.manifest})
}

// handleCallback は、App の作成後に GitHub から戻ってきた code を App の情報と交換し、秘密鍵を保存して、
// インストール画面へ送る。
func (f *flow) handleCallback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	// state が合わないリクエストは、進行中の手順に影響させずに捨てる
	if subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(f.state)) != 1 {
		writeMessage(w, http.StatusBadRequest, "state が一致しません。pochi app create をやり直してください。")
		return
	}
	code := q.Get("code")
	if code == "" {
		writeMessage(w, http.StatusBadRequest, "code がありません。pochi app create をやり直してください。")
		return
	}
	f.mu.Lock()
	if f.phase != phaseWaitCallback {
		f.mu.Unlock()
		writeMessage(w, http.StatusConflict, "この手順はもう進んでいます。ターミナルの表示を確認してください。")
		return
	}
	f.phase = phaseExchanging
	f.mu.Unlock()

	// ブラウザが接続を切っても交換と保存をやり切るよう、リクエストではなく Create の ctx を使う
	app, pem, err := f.exchange(f.ctx, code)
	if err != nil {
		f.finish()
		writeMessage(w, http.StatusBadGateway, "App の情報を取得できませんでした。ターミナルの表示を確認してください。")
		f.appCh <- appOutcome{err: err}
		return
	}
	// 鍵は二度と取れないので、ここまで来たら ctx が終わっていても保存をやり切る
	err = f.opts.SaveKey(context.WithoutCancel(f.ctx), app, pem)
	clear(pem)
	if err != nil {
		f.finish()
		writeMessage(w, http.StatusInternalServerError, "秘密鍵を保存できませんでした。ターミナルの表示を確認してください。")
		f.appCh <- appOutcome{app: app, err: fmt.Errorf("%w: %w", ErrKeyNotSaved, err)}
		return
	}

	f.mu.Lock()
	f.phase = phaseWaitInstall
	f.mu.Unlock()
	f.appCh <- appOutcome{app: app}
	http.Redirect(w, r, app.InstallURL, http.StatusFound)
}

// handleSetup は、インストール後に GitHub から setup URL へ戻ってきたリクエストからインストール ID を受け取る。
func (f *flow) handleSetup(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	// organization の owner でない人がインストールすると、承認待ちの依頼になる
	requested := q.Get("setup_action") == "request"
	id, err := strconv.ParseInt(q.Get("installation_id"), 10, 64)
	if !requested && (err != nil || id <= 0) {
		writeMessage(w, http.StatusBadRequest, "installation_id が正しくありません。")
		return
	}
	f.mu.Lock()
	if f.phase != phaseWaitInstall {
		f.mu.Unlock()
		writeMessage(w, http.StatusConflict, "インストールを待っていません。ターミナルの表示を確認してください。")
		return
	}
	f.phase = phaseDone
	f.mu.Unlock()

	if requested {
		writeMessage(w, http.StatusOK, "インストールは organization の owner の承認待ちです。このタブは閉じて構いません。")
		f.installCh <- installOutcome{err: fmt.Errorf("%w: organization の owner の承認待ち", ErrNotInstalled)}
		return
	}
	writeMessage(w, http.StatusOK, "インストールが終わりました。このタブを閉じて、ターミナルへ戻ってください。")
	f.installCh <- installOutcome{id: id}
}

// conversion は POST /app-manifests/{code}/conversions の応答のうち、使う項目。
// client_secret と webhook_secret は使わないので、読み取らない。
type conversion struct {
	ID    int64  `json:"id"`
	Slug  string `json:"slug"`
	Name  string `json:"name"`
	Owner struct {
		Login string `json:"login"`
	} `json:"owner"`
	PEM string `json:"pem"`
}

// maxResponseBytes は API の応答として読む上限。
const maxResponseBytes = 1 << 20

// exchange は code を App の情報と秘密鍵に交換する。この API は認証を要らない (code が資格になる)。
func (f *flow) exchange(ctx context.Context, code string) (App, []byte, error) {
	endpoint := f.opts.APIURL + "/app-manifests/" + url.PathEscape(code) + "/conversions"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, nil)
	if err != nil {
		return App{}, nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", f.opts.UserAgent)
	resp, err := f.opts.HTTPClient.Do(req)
	if err != nil {
		// *url.Error は URL (code を含む) を文面に入れるので、原因だけを残す
		var uerr *url.Error
		if errors.As(err, &uerr) {
			err = uerr.Err
		}
		return App{}, nil, fmt.Errorf("ghapp: code を交換できない: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return App{}, nil, fmt.Errorf("ghapp: code の交換の応答を読めない: %w", err)
	}
	if resp.StatusCode != http.StatusCreated {
		// 本文をそのまま出さず、GitHub のエラーの message だけを出す
		var ghErr struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(body, &ghErr)
		return App{}, nil, fmt.Errorf("ghapp: code を交換できない: GitHub が %d を返した (%s)", resp.StatusCode, ghErr.Message)
	}
	var c conversion
	if err := json.Unmarshal(body, &c); err != nil {
		return App{}, nil, fmt.Errorf("ghapp: code の交換の応答を解釈できない: %w", err)
	}
	if c.ID <= 0 || c.Slug == "" || c.PEM == "" {
		return App{}, nil, errors.New("ghapp: code の交換の応答に id・slug・pem のどれかが無い")
	}
	slug := url.PathEscape(c.Slug)
	app := App{
		ID:    c.ID,
		Slug:  c.Slug,
		Name:  c.Name,
		Owner: c.Owner.Login,
		// 応答の html_url は使わず、接続先から組み立てる (ブラウザを送る先を応答に決めさせない)
		InstallURL:  f.opts.GitHubURL + "/apps/" + slug + "/installations/new",
		SettingsURL: f.opts.GitHubURL + "/organizations/" + url.PathEscape(f.opts.Org) + "/settings/apps/" + slug,
	}
	return app, []byte(c.PEM), nil
}
