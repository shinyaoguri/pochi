package configsync

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/shinyaoguri/pochi/internal/config"
	"github.com/shinyaoguri/pochi/internal/ghauth"
)

// mustSync は Sync が成功することを確かめる。
func mustSync(t *testing.T, s *Syncer) {
	t.Helper()
	if err := s.Sync(context.Background()); err != nil {
		t.Fatalf("Sync: %v", err)
	}
}

// wantRevision は、有効な設定のコミットを確かめる。
func wantRevision(t *testing.T, s *Syncer, want string) Revision {
	t.Helper()
	rev, ok := s.Current()
	if want == "" {
		if ok {
			t.Fatalf("Current = %s、設定は無いはず", rev.SHA)
		}
		return rev
	}
	if !ok || rev.SHA != want {
		t.Fatalf("Current = (%q, %v)、欲しいのは %q", rev.SHA, ok, want)
	}
	return rev
}

func TestSyncAppliesAndThenNotModified(t *testing.T) {
	g := newFakeGitHub(t)
	g.push(t, sha("a"), map[string]string{
		"pochi.yaml":           validYAML,
		"display/display.json": `{"character":"shiba"}`,
		"README.md":            "設定リポジトリ",
	})
	clock := newFakeClock()
	s := newSyncer(t, g, t.TempDir(), func(o *Options) { o.Now = clock.Now })

	if st := s.Status(); st.State != StateSyncing || st.Revision != "" || !st.CheckedAt.IsZero() {
		t.Fatalf("最初の Status = %+v、まだ設定が無いので syncing のはず", st)
	}

	mustSync(t, s)
	rev := wantRevision(t, s, sha("a"))
	if rev.Config.ID != "mac-mini-1" {
		t.Errorf("Config.ID = %q", rev.Config.ID)
	}
	if data, err := os.ReadFile(filepath.Join(rev.Dir, "display", "display.json")); err != nil || string(data) != `{"character":"shiba"}` {
		t.Errorf("display/display.json = %q, %v", data, err)
	}
	// 検査にも配信にも使わないファイルは展開しない
	if _, err := os.Stat(filepath.Join(rev.Dir, "README.md")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("README.md が展開されている (err = %v)", err)
	}
	first := s.Status()
	if first.State != StateOK || first.Revision != sha("a") || !first.CheckedAt.Equal(clock.Now()) {
		t.Errorf("Status = %+v", first)
	}

	// 変更が無ければ 304 で終わり、tarball を取りに行かない
	clock.Advance(time.Minute)
	mustSync(t, s)
	mustSync(t, s)
	head, notModified, tarballs := g.counts()
	if head != 3 || notModified != 2 || tarballs != 1 {
		t.Errorf("head = %d 回 (うち 304 が %d 回)・tarball = %d 回、欲しいのは 3 回 (304 が 2 回)・1 回", head, notModified, tarballs)
	}
	if got := g.ifNoneMatch; got[0] != "" || got[1] != `"`+sha("a")+`"` {
		t.Errorf("If-None-Match = %q", got)
	}
	if st := s.Status(); st.State != StateOK || !st.CheckedAt.Equal(clock.Now()) {
		t.Errorf("304 のあとの Status = %+v、CheckedAt は進むはず", st)
	}
}

func TestBrokenConfigKeepsLastKnownGood(t *testing.T) {
	g := newFakeGitHub(t)
	g.push(t, sha("a"), map[string]string{"pochi.yaml": validYAML})
	s := newSyncer(t, g, t.TempDir(), nil)
	mustSync(t, s)

	// 壊れた設定が push されても、前の設定で動き続ける
	g.push(t, sha("b"), map[string]string{"pochi.yaml": validYAML + "unknown_key: 1\n"})
	err := s.Sync(context.Background())
	var failure *Failure
	if !errors.As(err, &failure) || failure.Kind != FailureInvalid {
		t.Fatalf("Sync = %v、FailureInvalid のはず", err)
	}
	wantRevision(t, s, sha("a"))
	st := s.Status()
	if st.State != StateError || st.Revision != sha("a") {
		t.Fatalf("Status = %+v、last-known-good のまま error のはず", st)
	}
	if st.Failure == nil || st.Failure.Kind != FailureInvalid || st.Failure.Revision != sha("b") {
		t.Fatalf("Failure = %+v、どのコミットが駄目だったかを持つはず", st.Failure)
	}
	if len(st.Failure.Problems) != 1 || st.Failure.Problems[0].Field != "unknown_key" {
		t.Errorf("Problems = %v、なぜ駄目だったかを持つはず", st.Failure.Problems)
	}

	// 同じコミットが先頭のあいだは取り直さず、error のまま
	if err := s.Sync(context.Background()); !errors.As(err, &failure) || failure.Kind != FailureInvalid {
		t.Errorf("2 回目の Sync = %v、FailureInvalid のままのはず", err)
	}
	if _, notModified, tarballs := g.counts(); notModified != 1 || tarballs != 2 {
		t.Errorf("304 = %d 回・tarball = %d 回、壊れたコミットを取り直さないはず", notModified, tarballs)
	}
	if st := s.Status(); st.State != StateError {
		t.Errorf("Status = %+v、error のままのはず", st)
	}

	// 直したコミットが来たら復帰する
	g.push(t, sha("c"), map[string]string{"pochi.yaml": strings.Replace(validYAML, "mac-mini-1", "mac-mini-2", 1)})
	mustSync(t, s)
	if rev := wantRevision(t, s, sha("c")); rev.Config.ID != "mac-mini-2" {
		t.Errorf("Config.ID = %q", rev.Config.ID)
	}
	if st := s.Status(); st.State != StateOK || st.Failure != nil {
		t.Errorf("Status = %+v、ok に戻るはず", st)
	}
}

// 壊れたコミットが取り消されて先頭が元のコミットへ戻ったときも、復帰する。
func TestBrokenConfigRecoversWhenHeadReturns(t *testing.T) {
	g := newFakeGitHub(t)
	g.push(t, sha("a"), map[string]string{"pochi.yaml": validYAML})
	s := newSyncer(t, g, t.TempDir(), nil)
	mustSync(t, s)
	g.push(t, sha("b"), map[string]string{"README.md": "pochi.yaml が無い"})
	if err := s.Sync(context.Background()); err == nil {
		t.Fatal("pochi.yaml の無いコミットが通った")
	}
	g.push(t, sha("a"), map[string]string{"pochi.yaml": validYAML})
	mustSync(t, s)
	if st := s.Status(); st.State != StateOK || st.Revision != sha("a") {
		t.Errorf("Status = %+v", st)
	}
	if _, _, tarballs := g.counts(); tarballs != 2 {
		t.Errorf("tarball = %d 回、いまの設定と同じコミットは取り直さないはず", tarballs)
	}
}

func TestSecretInDisplayIsRejected(t *testing.T) {
	g := newFakeGitHub(t)
	// 秘密情報に見える文字列は、テストの中で組み立てる
	leaked := "gh" + "p_" + strings.Repeat("A", 36)
	g.push(t, sha("a"), map[string]string{"pochi.yaml": validYAML, "display/note.txt": leaked})
	s := newSyncer(t, g, t.TempDir(), nil)
	err := s.Sync(context.Background())
	var failure *Failure
	if !errors.As(err, &failure) || failure.Kind != FailureInvalid {
		t.Fatalf("Sync = %v、FailureInvalid のはず", err)
	}
	if strings.Contains(failure.Message, leaked) {
		t.Error("失敗の説明に、見つけた文字列そのものが入っている")
	}
	wantRevision(t, s, "")
	if st := s.Status(); st.State != StateError {
		t.Errorf("Status = %+v", st)
	}
}

func TestRestartStartsFromLastKnownGood(t *testing.T) {
	g := newFakeGitHub(t)
	g.push(t, sha("a"), map[string]string{"pochi.yaml": validYAML, "display/display.json": "{}"})
	dir := t.TempDir()
	mustSync(t, newSyncer(t, g, dir, nil))

	// GitHub に届かなくても、保存済みの設定から始まる
	g.setHeadReply(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) })
	s := newSyncer(t, g, dir, nil)
	rev := wantRevision(t, s, sha("a"))
	if rev.Config.ID != "mac-mini-1" {
		t.Errorf("Config.ID = %q", rev.Config.ID)
	}
	if _, err := os.Stat(filepath.Join(rev.Dir, "display", "display.json")); err != nil {
		t.Errorf("display/display.json: %v", err)
	}
	if st := s.Status(); st.State != StateOK || st.Revision != sha("a") || !st.CheckedAt.IsZero() {
		t.Errorf("起動直後の Status = %+v", st)
	}
	if head, _, _ := g.counts(); head != 1 {
		t.Errorf("New が GitHub へ問い合わせている (head = %d 回)", head)
	}
	if err := s.Sync(context.Background()); err == nil {
		t.Fatal("502 なのに Sync が成功した")
	}
	wantRevision(t, s, sha("a"))

	// 届くようになったら、同じコミットなので tarball は取り直さない
	g.setHeadReply(nil)
	mustSync(t, s)
	if _, _, tarballs := g.counts(); tarballs != 1 {
		t.Errorf("tarball = %d 回、保存済みと同じコミットは取り直さないはず", tarballs)
	}
}

// 保存したものが壊れていたら、設定なしで始めて取り直す。
func TestRestartWithBrokenStore(t *testing.T) {
	g := newFakeGitHub(t)
	g.push(t, sha("a"), map[string]string{"pochi.yaml": validYAML})
	dir := t.TempDir()
	mustSync(t, newSyncer(t, g, dir, nil))

	if err := os.WriteFile(filepath.Join(dir, "revisions", sha("a"), "pochi.yaml"), []byte("version: 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// 前回の途中で残ったもの
	if err := os.MkdirAll(filepath.Join(dir, "incoming-leftover", "display"), 0o700); err != nil {
		t.Fatal(err)
	}
	s := newSyncer(t, g, dir, nil)
	wantRevision(t, s, "")
	if _, err := os.Stat(filepath.Join(dir, "incoming-leftover")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("途中で残った展開先が消えていない (err = %v)", err)
	}
	mustSync(t, s)
	wantRevision(t, s, sha("a"))

	// current が SHA の形でないときも、そのパスを読みに行かずに設定なしで始める
	// (指す先に検査を通る設定があっても読まない)
	outside := filepath.Join(dir, "outside")
	if err := os.Mkdir(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "pochi.yaml"), []byte(validYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "current"), []byte("../outside\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	wantRevision(t, newSyncer(t, g, dir, nil), "")
}

// 差し替えのあと、置き場には「いまのリビジョン」と「1 つ前のリビジョン」だけが残る。
func TestOldRevisionsAreRemoved(t *testing.T) {
	g := newFakeGitHub(t)
	dir := t.TempDir()
	s := newSyncer(t, g, dir, nil)
	for _, c := range []string{"a", "b", "c"} {
		g.push(t, sha(c), map[string]string{"pochi.yaml": validYAML})
		mustSync(t, s)
	}
	var got []string
	entries, err := os.ReadDir(filepath.Join(dir, "revisions"))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		got = append(got, e.Name())
	}
	if want := []string{sha("b"), sha("c")}; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("revisions = %v、欲しいのは %v", got, want)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "current")); err != nil || string(data) != sha("c")+"\n" {
		t.Errorf("current = %q, %v", data, err)
	}
	entries, err = os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Errorf("置き場に一時的なものが残っている: %v", entries)
	}
}

func TestAPIFailures(t *testing.T) {
	reset := newFakeClock().Now().Add(21 * time.Minute)
	reply := func(status int, header map[string]string, body string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			for k, v := range header {
				w.Header().Set(k, v)
			}
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		}
	}
	tests := []struct {
		name      string
		reply     http.HandlerFunc
		kind      FailureKind
		message   string
		wantDelay time.Duration // 次の確認までの時間 (有効な設定の sync.interval は 60 秒)
	}{
		{
			name:      "404 (リポジトリが無いか、App が入っていない)",
			reply:     reply(http.StatusNotFound, nil, `{"message":"Not Found"}`),
			kind:      FailureAccess,
			message:   "404 Not Found Not Found",
			wantDelay: time.Minute,
		},
		{
			name:      "403 (権限不足)",
			reply:     reply(http.StatusForbidden, map[string]string{"X-RateLimit-Remaining": "4999"}, `{"message":"Resource not accessible by integration"}`),
			kind:      FailureAccess,
			message:   "Resource not accessible by integration",
			wantDelay: time.Minute,
		},
		{
			name:      "401 (トークンが通らない)",
			reply:     reply(http.StatusUnauthorized, nil, `{"message":"Bad credentials"}`),
			kind:      FailureAccess,
			message:   "Bad credentials",
			wantDelay: time.Minute,
		},
		{
			name:      "422 (ブランチが無い)",
			reply:     reply(http.StatusUnprocessableEntity, nil, `{"message":"No commit found for SHA: heads/main"}`),
			kind:      FailureAccess,
			message:   "No commit found",
			wantDelay: time.Minute,
		},
		{
			name: "403 (primary のレート制限)",
			reply: reply(http.StatusForbidden, map[string]string{
				"X-RateLimit-Remaining": "0",
				"X-RateLimit-Reset":     fmt.Sprint(reset.Unix()),
			}, `{"message":"API rate limit exceeded"}`),
			kind:      FailureTemporary,
			message:   "レート制限",
			wantDelay: 20 * time.Minute,
		},
		{
			name:      "429 (secondary のレート制限)",
			reply:     reply(http.StatusTooManyRequests, map[string]string{"Retry-After": "300"}, `{"message":"You have exceeded a secondary rate limit"}`),
			kind:      FailureTemporary,
			message:   "レート制限",
			wantDelay: 5 * time.Minute,
		},
		{
			name:      "レート制限の戻りが遠すぎるときは 1 時間で打ち切る",
			reply:     reply(http.StatusForbidden, map[string]string{"Retry-After": "86400"}, `{}`),
			kind:      FailureTemporary,
			message:   "レート制限",
			wantDelay: time.Hour,
		},
		{
			name:      "503",
			reply:     reply(http.StatusServiceUnavailable, nil, "<html>"),
			kind:      FailureTemporary,
			message:   "503",
			wantDelay: time.Minute,
		},
		{
			name:      "SHA でない本文",
			reply:     reply(http.StatusOK, nil, "../../etc"),
			kind:      FailureTemporary,
			message:   "SHA の形でない",
			wantDelay: time.Minute,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := newFakeGitHub(t)
			g.push(t, sha("a"), map[string]string{"pochi.yaml": validYAML})
			clock := newFakeClock()
			s := newSyncer(t, g, t.TempDir(), func(o *Options) { o.Now = clock.Now })
			mustSync(t, s)
			checked := s.Status().CheckedAt
			clock.Advance(time.Minute)

			g.setHeadReply(tt.reply)
			err := s.Sync(context.Background())
			var failure *Failure
			if !errors.As(err, &failure) || failure.Kind != tt.kind {
				t.Fatalf("Sync = %v、%s のはず", err, tt.kind)
			}
			if !strings.Contains(failure.Message, tt.message) {
				t.Errorf("Message = %q、%q を含むはず", failure.Message, tt.message)
			}
			// どの失敗でも、有効な設定は前のまま
			wantRevision(t, s, sha("a"))
			st := s.Status()
			if !st.CheckedAt.Equal(checked) {
				t.Errorf("CheckedAt = %v、確かめられていないので進まないはず", st.CheckedAt)
			}
			if tt.kind == FailureTemporary {
				// 一時的な失敗は「設定が壊れている」とは区別し、状態を error にしない
				if st.State != StateOK || st.Failure != nil || st.Temporary == nil {
					t.Errorf("Status = %+v、ok のまま Temporary に残るはず", st)
				}
			} else if st.State != StateError || st.Failure == nil || st.Failure.Kind != tt.kind || st.Temporary != nil {
				t.Errorf("Status = %+v、error のはず", st)
			}
			if got := s.delay(); got != tt.wantDelay {
				t.Errorf("次の確認まで %v、欲しいのは %v", got, tt.wantDelay)
			}

			// 直れば元に戻る
			g.setHeadReply(nil)
			mustSync(t, s)
			if st := s.Status(); st.State != StateOK || st.Failure != nil || st.Temporary != nil {
				t.Errorf("復帰後の Status = %+v", st)
			}
			if got := s.delay(); got != time.Minute {
				t.Errorf("復帰後の間隔 = %v", got)
			}
			if _, _, tarballs := g.counts(); tarballs != 1 {
				t.Errorf("tarball = %d 回", tarballs)
			}
		})
	}
}

// 読めない失敗をはさんでも、検査を通らないコミットが先頭なら error のままにする。
func TestAccessFailureDoesNotHideBrokenHead(t *testing.T) {
	g := newFakeGitHub(t)
	g.push(t, sha("a"), map[string]string{"pochi.yaml": validYAML})
	s := newSyncer(t, g, t.TempDir(), nil)
	mustSync(t, s)
	g.push(t, sha("b"), map[string]string{"pochi.yaml": "version: 9\n"})
	if err := s.Sync(context.Background()); err == nil {
		t.Fatal("壊れたコミットが通った")
	}
	g.setHeadReply(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNotFound) })
	if err := s.Sync(context.Background()); err == nil {
		t.Fatal("404 なのに成功した")
	}
	g.setHeadReply(nil)
	if err := s.Sync(context.Background()); err == nil {
		t.Fatal("先頭は壊れたコミットのままなのに成功した")
	}
	st := s.Status()
	if st.State != StateError || st.Failure == nil || st.Failure.Kind != FailureInvalid || st.Failure.Revision != sha("b") {
		t.Errorf("Status = %+v (Failure = %+v)、壊れたコミットを理由にした error のはず", st, st.Failure)
	}
	wantRevision(t, s, sha("a"))
}

func TestTarballFailures(t *testing.T) {
	t.Run("404", func(t *testing.T) {
		g := newFakeGitHub(t)
		g.push(t, sha("a"), map[string]string{"pochi.yaml": validYAML})
		g.setTarballReply(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
		})
		s := newSyncer(t, g, t.TempDir(), nil)
		err := s.Sync(context.Background())
		var failure *Failure
		if !errors.As(err, &failure) || failure.Kind != FailureAccess || failure.Revision != sha("a") {
			t.Fatalf("Sync = %v、コミットつきの FailureAccess のはず", err)
		}
		if st := s.Status(); st.State != StateError {
			t.Errorf("Status = %+v", st)
		}
		g.setTarballReply(nil)
		mustSync(t, s)
		wantRevision(t, s, sha("a"))
	})

	// 途中で切れた tarball は「設定が壊れている」ではないので、次の周期で取り直す
	t.Run("途中で切れた本文", func(t *testing.T) {
		g := newFakeGitHub(t)
		g.push(t, sha("a"), map[string]string{"pochi.yaml": validYAML})
		full := g.tarballs[sha("a")]
		g.setTarballReply(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(full[:len(full)/2]) })
		s := newSyncer(t, g, t.TempDir(), nil)
		err := s.Sync(context.Background())
		var failure *Failure
		if !errors.As(err, &failure) || failure.Kind != FailureTemporary {
			t.Fatalf("Sync = %v、FailureTemporary のはず", err)
		}
		if st := s.Status(); st.State != StateSyncing || st.Temporary == nil {
			t.Errorf("Status = %+v、まだ設定が無いので syncing のはず", st)
		}
		g.setTarballReply(nil)
		mustSync(t, s)
		wantRevision(t, s, sha("a"))
		if _, notModified, tarballs := g.counts(); notModified != 0 || tarballs != 2 {
			t.Errorf("304 = %d 回・tarball = %d 回、取り直すはず", notModified, tarballs)
		}
	})

	t.Run("リダイレクトが終わらない", func(t *testing.T) {
		g := newFakeGitHub(t)
		g.push(t, sha("a"), map[string]string{"pochi.yaml": validYAML})
		g.setTarballReply(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, g.download.URL+"/loop", http.StatusFound)
		})
		s := newSyncer(t, g, t.TempDir(), nil)
		if err := s.Sync(context.Background()); err == nil || !strings.Contains(err.Error(), "リダイレクトが多すぎる") {
			t.Fatalf("Sync = %v", err)
		}
	})
}

// tarball のリダイレクト先へはトークンを送らず、行き先の URL (期限つきの認証情報を含む) をエラーにも載せない。
func TestTarballRedirectDoesNotForwardToken(t *testing.T) {
	g := newFakeGitHub(t)
	g.push(t, sha("a"), map[string]string{"pochi.yaml": validYAML})
	s := newSyncer(t, g, t.TempDir(), nil)
	mustSync(t, s)
	if len(g.downloadAuth) != 1 || g.downloadAuth[0] != "" {
		t.Errorf("リダイレクト先へ届いた Authorization = %q、送らないはず", g.downloadAuth)
	}

	// リダイレクト先に届かないとき
	g.push(t, sha("b"), map[string]string{"pochi.yaml": validYAML})
	g.download.Close()
	err := s.Sync(context.Background())
	if err == nil {
		t.Fatal("リダイレクト先が落ちているのに成功した")
	}
	if strings.Contains(err.Error(), "token=") || strings.Contains(err.Error(), "/dl/") {
		t.Errorf("エラーにリダイレクト先の URL が入っている: %v", err)
	}
	if strings.Contains(err.Error(), testToken) {
		t.Errorf("エラーにトークンが入っている: %v", err)
	}
}

func TestTokenFailureIsTemporary(t *testing.T) {
	g := newFakeGitHub(t)
	s := newSyncer(t, g, t.TempDir(), func(o *Options) { o.Tokens = failingTokens{} })
	err := s.Sync(context.Background())
	var failure *Failure
	if !errors.As(err, &failure) || failure.Kind != FailureTemporary {
		t.Fatalf("Sync = %v、FailureTemporary のはず", err)
	}
	if head, _, _ := g.counts(); head != 0 {
		t.Errorf("トークンが無いのに問い合わせている (%d 回)", head)
	}
}

type failingTokens struct{}

func (failingTokens) Token(context.Context) (string, error) {
	return "", errors.New("ghauth: 秘密鍵を読めない")
}

func TestRunFollowsIntervalAndNotifies(t *testing.T) {
	g := newFakeGitHub(t)
	g.push(t, sha("a"), map[string]string{"pochi.yaml": validYAML + "sync:\n  interval: 30s\n"})

	waits := make(chan time.Duration)
	tick := make(chan time.Time)
	s := newSyncer(t, g, t.TempDir(), func(o *Options) {
		o.Interval = 15 * time.Second
		o.After = func(d time.Duration) <-chan time.Time {
			waits <- d
			return tick
		}
	})
	changed, cancel := s.Subscribe()
	defer cancel()

	ctx, stop := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx) }()

	// 最初の 1 回はすぐに行い、そのあとは取り込んだ設定の sync.interval で待つ
	if d := <-waits; d != 30*time.Second {
		t.Errorf("1 回目のあとの待ち = %v、欲しいのは設定の 30s", d)
	}
	select {
	case <-changed:
	default:
		t.Error("設定が有効になったのに通知が無い")
	}
	wantRevision(t, s, sha("a"))

	// 次の周期で新しいコミットを取り込む
	g.push(t, sha("b"), map[string]string{"pochi.yaml": validYAML})
	tick <- time.Time{}
	if d := <-waits; d != time.Minute {
		t.Errorf("2 回目のあとの待ち = %v、欲しいのは既定の 60s", d)
	}
	select {
	case <-changed:
	default:
		t.Error("設定が替わったのに通知が無い")
	}
	wantRevision(t, s, sha("b"))

	stop()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("Run = %v", err)
	}
}

// 設定がまだ無いあいだは Options.Interval で確かめる。
func TestRunUsesFallbackIntervalWithoutConfig(t *testing.T) {
	g := newFakeGitHub(t)
	g.setHeadReply(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) })
	waits := make(chan time.Duration)
	s := newSyncer(t, g, t.TempDir(), func(o *Options) {
		o.Interval = 15 * time.Second
		o.After = func(d time.Duration) <-chan time.Time {
			waits <- d
			return nil
		}
	})
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx) }()
	if d := <-waits; d != 15*time.Second {
		t.Errorf("待ち = %v", d)
	}
	stop()
	<-done
}

// 止められた Sync は、失敗として残さない。
func TestCancelledSyncIsNotAFailure(t *testing.T) {
	g := newFakeGitHub(t)
	g.push(t, sha("a"), map[string]string{"pochi.yaml": validYAML})
	s := newSyncer(t, g, t.TempDir(), nil)
	ctx, stop := context.WithCancel(context.Background())
	stop()
	if err := s.Sync(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Sync = %v", err)
	}
	if st := s.Status(); st.Failure != nil || st.Temporary != nil {
		t.Errorf("Status = %+v", st)
	}
}

// 読む側と Sync が並行に動いても競合しない (-race で確かめる)。
func TestConcurrentReaders(t *testing.T) {
	g := newFakeGitHub(t)
	s := newSyncer(t, g, t.TempDir(), nil)
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
				s.Status()
				if rev, ok := s.Current(); ok {
					_ = rev.Config.ID
				}
			}
		}
	}()
	for _, c := range []string{"a", "b", "c", "d"} {
		g.push(t, sha(c), map[string]string{"pochi.yaml": validYAML})
		mustSync(t, s)
	}
	close(stop)
	<-done
}

func TestNewRejectsBadOptions(t *testing.T) {
	base := Options{Owner: "o", Repo: "r", Tokens: ghauth.StaticToken(testToken)}
	tests := []struct {
		name string
		edit func(*Options)
	}{
		{"トークンの取得元が無い", func(o *Options) { o.Tokens = nil }},
		{"owner が空", func(o *Options) { o.Owner = "" }},
		{"owner にパスの区切り", func(o *Options) { o.Owner = "o/x" }},
		{"repo が ..", func(o *Options) { o.Repo = ".." }},
		{"repo にクエリ", func(o *Options) { o.Repo = "r?x=1" }},
		{"ブランチに ..", func(o *Options) { o.Branch = "a/../b" }},
		{"ブランチに空白", func(o *Options) { o.Branch = "a b" }},
		{"ブランチが / で終わる", func(o *Options) { o.Branch = "a/" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			opts := base
			opts.Dir = t.TempDir()
			tt.edit(&opts)
			if _, err := New(opts); err == nil {
				t.Error("New が通った")
			}
		})
	}
}

// acceptMachine は、id が want の設定だけを受け入れる Accept (別のマシンの設定を弾く。#55)。
func acceptMachine(want string) func(*config.Config) error {
	return func(cfg *config.Config) error {
		if cfg.ID != want {
			return fmt.Errorf("id が %q (このマシンは %q)", cfg.ID, want)
		}
		return nil
	}
}

// Accept が断った設定は、検査を通らない設定と同じに扱う: last-known-good を保ち、error にして、取り直さない (#55)。
func TestAcceptRejectionKeepsLastKnownGood(t *testing.T) {
	g := newFakeGitHub(t)
	g.push(t, sha("a"), map[string]string{"pochi.yaml": validYAML})
	dir := t.TempDir()
	s := newSyncer(t, g, dir, func(o *Options) { o.Accept = acceptMachine("mac-mini-1") })
	mustSync(t, s)

	g.push(t, sha("b"), map[string]string{"pochi.yaml": strings.Replace(validYAML, "mac-mini-1", "mac-mini-2", 1)})
	err := s.Sync(context.Background())
	var failure *Failure
	if !errors.As(err, &failure) || failure.Kind != FailureInvalid || failure.Revision != sha("b") {
		t.Fatalf("Sync = %v、コミット b の FailureInvalid のはず", err)
	}
	if !strings.Contains(failure.Message, `id が "mac-mini-2"`) {
		t.Errorf("Message = %q、断った理由を持つはず", failure.Message)
	}
	wantRevision(t, s, sha("a"))
	if st := s.Status(); st.State != StateError || st.Revision != sha("a") {
		t.Errorf("Status = %+v、last-known-good のまま error のはず", st)
	}
	if err := s.Sync(context.Background()); !errors.As(err, &failure) || failure.Kind != FailureInvalid {
		t.Errorf("2 回目の Sync = %v、FailureInvalid のままのはず", err)
	}
	if _, _, tarballs := g.counts(); tarballs != 2 {
		t.Errorf("tarball = %d 回、断ったコミットを取り直さないはず", tarballs)
	}

	// 断った設定は保存しない: 起動し直しても a から始まる
	restarted := newSyncer(t, g, dir, func(o *Options) { o.Accept = acceptMachine("mac-mini-1") })
	wantRevision(t, restarted, sha("a"))
}

// 保存済みの設定も Accept に通す。断られたら、設定なしで始める (Accept を足す前に保存したものを使わない)。
func TestAcceptRejectsStoredConfig(t *testing.T) {
	g := newFakeGitHub(t)
	g.push(t, sha("a"), map[string]string{"pochi.yaml": validYAML})
	dir := t.TempDir()
	mustSync(t, newSyncer(t, g, dir, nil))

	s := newSyncer(t, g, dir, func(o *Options) { o.Accept = acceptMachine("mac-mini-2") })
	wantRevision(t, s, "")
	// 先頭が保存済みと同じコミットでも、取り直して断る
	err := s.Sync(context.Background())
	var failure *Failure
	if !errors.As(err, &failure) || failure.Kind != FailureInvalid {
		t.Fatalf("Sync = %v、FailureInvalid のはず", err)
	}
	wantRevision(t, s, "")
}
