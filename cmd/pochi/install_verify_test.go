package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shinyaoguri/pochi/internal/protocol"
)

// writeFile は path に中身を置く (置き場のディレクトリも作る)。
func writeFile(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o755); err != nil {
		t.Fatal(err)
	}
}

// countCalls は、calls のうち part を含むものの数を返す。
func countCalls(calls []string, part string) int {
	n := 0
	for _, call := range calls {
		if strings.Contains(call, part) {
			n++
		}
	}
	return n
}

// 更新では、置き換える前の版を残してから置き、起こし直した版が動いていると確かめてから印を消す。
func TestInstallVerifiesUpdatedAgent(t *testing.T) {
	f := newInstallFixture(t)
	writeFile(t, f.layout.BinPath, "古い pochi")
	f.installAgent(t, f.layout.BinPath)
	fetched := 0
	f.deps.verify.fetchAgent = func(context.Context) (*protocol.Agent, error) {
		fetched++
		return &protocol.Agent{Version: version, StartedAt: f.now}, nil
	}

	code, stdout, stderr := f.install()
	if code != exitOK {
		t.Fatalf("終了コード = %d (stderr: %s)", code, stderr)
	}
	got := f.cmd.mutations()
	keep := slices.IndexFunc(got, func(c string) bool { return c == installLine(f.layout.BinPath, f.layout.PreviousBinPath()) })
	place := slices.IndexFunc(got, func(c string) bool { return c == placeLines(f.src, f.layout.BinPath)[0] })
	if keep < 0 || place < 0 || keep > place {
		t.Errorf("置き換える前の版を、置く前に残していない (残す %d、置く %d): %q", keep, place, got)
	}
	if fetched == 0 {
		t.Error("起こし直した版を確かめていない")
	}
	check(t, "stdout", stdout, "版 "+version+" のエージェントが動いていることを確かめました")
	if f.pending(t) {
		t.Error("確かめたのに、更新中の印が残っている")
	}
	if len(f.ran) != 0 {
		t.Errorf("戻していないのに、戻したバイナリを実行した: %q", f.ran)
	}
}

// 起こし直した版が期限まで応答しなければ、直前の版に戻し、その版にエージェントを入れ直させて起こし直す。戻せても終了コードは 1。
func TestInstallRollsBackWhenAgentDoesNotRespond(t *testing.T) {
	f := newInstallFixture(t)
	writeFile(t, f.layout.BinPath, "古い pochi")
	writeFile(t, f.layout.PreviousBinPath(), "古い pochi")
	f.installAgent(t, f.layout.BinPath)
	start := f.now
	var rolledBackAt time.Time
	f.deps.verify.runBinary = func(_ context.Context, argv []string, _, _ io.Writer) error {
		f.ran = append(f.ran, argv)
		rolledBackAt = f.now
		return nil
	}
	f.deps.verify.fetchAgent = func(context.Context) (*protocol.Agent, error) {
		if len(f.ran) == 0 {
			return nil, errors.New("connection refused")
		}
		return nil, nil // 戻した版は古く、版を名乗らない
	}

	code, _, stderr := f.install()
	if code != exitError {
		t.Fatalf("終了コード = %d、戻せても失敗のはず (stderr: %s)", code, stderr)
	}
	if waited := rolledBackAt.Sub(start); waited < agentVerifyTimeout {
		t.Errorf("期限 (%s) より前に諦めた: %s", agentVerifyTimeout, waited)
	}
	got := f.cmd.mutations()
	if restore := placeLines(f.layout.PreviousBinPath(), f.layout.BinPath); !hasCall(got, restore[0]) || !hasCall(got, restore[1]) {
		t.Errorf("直前の版に戻していない: %q", got)
	}
	if want := [][]string{{f.layout.BinPath, "service", "install", "agent"}}; !slices.EqualFunc(f.ran, want, slices.Equal) {
		t.Errorf("戻したバイナリの実行 = %q, want %q", f.ran, want)
	}
	if n := countCalls(got, "launchctl kickstart -k system/"+agentLabel); n != 2 {
		t.Errorf("起こし直し = %d 回、更新と戻しで 2 回のはず: %q", n, got)
	}
	for _, want := range []string{"connection refused", "直前の版に戻しました", "版は確かめられない", f.layout.LogPath(agentLabel)} {
		check(t, "stderr", stderr, want)
	}
	if f.pending(t) {
		t.Error("戻せたのに、更新中の印が残っている")
	}
}

// 直前の版に戻したあとの案内は、呼んだ入口に合わせる。setup の段なら、直後に出る setup の案内と同じく setup をやり直させる (#225)。
func TestInstallRollbackHintFollowsEntry(t *testing.T) {
	for _, tt := range []struct {
		name      string
		fromSetup bool
		want      string
		notWant   string
	}{
		{"install 単独", false, "新しい版でもう一度 sudo ./pochi install を実行してください", "pochi setup"},
		{"setup の段", true, "新しい版の pochi で、同じ sudo ./pochi setup のコマンドをやり直してください", "pochi install を実行"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newInstallFixture(t)
			f.deps.fromSetup = tt.fromSetup
			writeFile(t, f.layout.BinPath, "古い pochi")
			writeFile(t, f.layout.PreviousBinPath(), "古い pochi")
			f.installAgent(t, f.layout.BinPath)
			f.deps.verify.fetchAgent = func(context.Context) (*protocol.Agent, error) {
				if len(f.ran) == 0 {
					return nil, errors.New("connection refused")
				}
				return &protocol.Agent{Version: "0.2.1", StartedAt: f.now}, nil
			}
			code, _, stderr := f.install()
			if code != exitError {
				t.Fatalf("終了コード = %d、戻せても失敗のはず (stderr: %s)", code, stderr)
			}
			check(t, "stderr", stderr, "直前の版に戻しました")
			check(t, "stderr", stderr, tt.want)
			if strings.Contains(stderr, tt.notWant) {
				t.Errorf("入口と違うコマンド (%q) を案内した: %s", tt.notWant, stderr)
			}
		})
	}
}

// 古いプロセスの応答は、更新が済んだことにしない (起こし直す前に動き始めたもの・版が違うもの)。戻した版の版を表示する。
func TestInstallRejectsStaleAgent(t *testing.T) {
	for name, tt := range map[string]struct {
		stale func(now time.Time) *protocol.Agent
		want  string
	}{
		"起こし直す前に動き始めた": {func(now time.Time) *protocol.Agent {
			return &protocol.Agent{Version: version, StartedAt: now.Add(-time.Hour)}
		}, "起こし直す前のプロセス"},
		"版が違う": {func(now time.Time) *protocol.Agent {
			return &protocol.Agent{Version: "9.9.9", StartedAt: now}
		}, "動いている版が 9.9.9"},
		"版を名乗らない": {func(time.Time) *protocol.Agent { return nil }, "版を名乗らない"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newInstallFixture(t)
			writeFile(t, f.layout.BinPath, "古い pochi")
			writeFile(t, f.layout.PreviousBinPath(), "古い pochi")
			f.installAgent(t, f.layout.BinPath)
			start := f.now
			f.deps.verify.fetchAgent = func(context.Context) (*protocol.Agent, error) {
				if len(f.ran) == 0 {
					return tt.stale(start), nil
				}
				return &protocol.Agent{Version: "0.2.1", StartedAt: f.now}, nil
			}
			code, _, stderr := f.install()
			if code != exitError {
				t.Fatalf("終了コード = %d (stderr: %s)", code, stderr)
			}
			check(t, "stderr", stderr, tt.want)
			check(t, "stderr", stderr, "いま動いているエージェント: 0.2.1")
		})
	}
}

// 戻せないとき (直前の版が無い・戻した版を入れ直せない・戻した版も応答しない) は、印を残し、同じコマンドでやり直せることを伝える。
func TestInstallRollbackFailureKeepsMarker(t *testing.T) {
	refused := func(context.Context) (*protocol.Agent, error) { return nil, errors.New("connection refused") }
	for name, tt := range map[string]struct {
		previous bool
		ranErr   error
		want     string
	}{
		"直前の版が無い":     {previous: false, want: "直前の版に戻せません"},
		"戻した版を入れ直せない": {previous: true, ranErr: errors.New("exit status 1"), want: "戻した版でエージェントを入れ直せません"},
		"戻した版も応答しない":  {previous: true, want: "戻した版のエージェントも確かめられません"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newInstallFixture(t)
			writeFile(t, f.layout.BinPath, "古い pochi")
			if tt.previous {
				writeFile(t, f.layout.PreviousBinPath(), "古い pochi")
			}
			f.installAgent(t, f.layout.BinPath)
			f.deps.verify.fetchAgent = refused
			f.ranErr = tt.ranErr
			code, _, stderr := f.install()
			if code != exitError {
				t.Fatalf("終了コード = %d (stderr: %s)", code, stderr)
			}
			check(t, "stderr", stderr, tt.want)
			check(t, "stderr", stderr, "同じコマンドをやり直す")
			if !f.pending(t) {
				t.Error("戻せなかったのに、更新中の印が無い")
			}
		})
	}
}

// 確かめる途中で止まったら (印が残り、バイナリは置き終わっている)、やり直しで起こし直しから確かめる。残してある直前の版は上書きしない。
func TestInstallResumeVerifiesWithoutOverwritingPrevious(t *testing.T) {
	f := newInstallFixture(t)
	writeFile(t, f.layout.BinPath, "古い pochi")
	f.installAgent(t, f.layout.BinPath)
	f.deps.verify.fetchAgent = func(context.Context) (*protocol.Agent, error) { return nil, errors.New("connection refused") }
	if code, _, _ := f.install(); code != exitError || !f.pending(t) {
		t.Fatalf("前提が違う: 終了コード %d、印 %v", code, f.pending(t))
	}

	f.placed()
	f.deps.verify.fetchAgent = func(context.Context) (*protocol.Agent, error) {
		return &protocol.Agent{Version: version, StartedAt: f.now}, nil
	}
	code, stdout, stderr := f.install()
	if code != exitOK {
		t.Fatalf("やり直しの終了コード = %d (stderr: %s)", code, stderr)
	}
	got := f.cmd.mutations()
	if hasCall(got, f.layout.PreviousBinPath()) {
		t.Errorf("再開で直前の版を上書きした: %q", got)
	}
	if !hasCall(got, "launchctl kickstart -k system/"+agentLabel) {
		t.Errorf("起こし直していない: %q", got)
	}
	check(t, "stdout", stdout, "動いていることを確かめました")
	if f.pending(t) {
		t.Error("確かめたのに、更新中の印が残っている")
	}
}

// エージェントが入っていなければ、確かめも、直前の版を残すこともしない。
func TestInstallWithoutAgentSkipsVerify(t *testing.T) {
	f := newInstallFixture(t)
	writeFile(t, f.layout.BinPath, "古い pochi")
	f.deps.verify.fetchAgent = func(context.Context) (*protocol.Agent, error) {
		t.Error("エージェントが入っていないのに確かめた")
		return nil, nil
	}
	if code, _, stderr := f.install(); code != exitOK {
		t.Fatalf("終了コード = %d (stderr: %s)", code, stderr)
	}
	if got := f.cmd.mutations(); hasCall(got, f.layout.PreviousBinPath()) {
		t.Errorf("エージェントが入っていないのに直前の版を残した: %q", got)
	}
}

func TestFetchAgentState(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/new", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"type":"snapshot","v":1,"agent":{"version":"0.3.0","startedAt":"2026-12-13T10:00:00Z"}}`)
	})
	mux.HandleFunc("/old", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, `{"type":"snapshot","v":1}`) })
	mux.HandleFunc("/broken", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, `{"agent":`) })
	mux.HandleFunc("/denied", func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "no", http.StatusForbidden) })
	srv := httptest.NewServer(mux)
	defer srv.Close()
	ctx := context.Background()

	got, err := fetchAgentState(ctx, srv.Client(), srv.URL+"/new")
	if want := (protocol.Agent{Version: "0.3.0", StartedAt: time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)}); err != nil || got == nil || *got != want {
		t.Errorf("新しい版 = %+v, %v, want %+v", got, err, want)
	}
	if got, err := fetchAgentState(ctx, srv.Client(), srv.URL+"/old"); err != nil || got != nil {
		t.Errorf("古い版 = %+v, %v, want nil, nil", got, err)
	}
	for _, path := range []string{"/broken", "/denied"} {
		if _, err := fetchAgentState(ctx, srv.Client(), srv.URL+path); err == nil {
			t.Errorf("%s が誤りにならない", path)
		}
	}
}
