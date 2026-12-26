package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shinyaoguri/pochi/internal/dist"
	"github.com/shinyaoguri/pochi/internal/jobhook"
	"github.com/shinyaoguri/pochi/internal/protocol"
	"github.com/shinyaoguri/pochi/internal/selfupdate"
	"github.com/shinyaoguri/pochi/internal/service"
)

// updateReleases は、更新ジョブが取りに行く GitHub Releases の偽物。
type updateReleases struct {
	tagErr, fetchErr error
	fetched          []string
}

func (r *updateReleases) Latest(context.Context) (dist.Release, error) {
	return dist.Release{}, errors.New("更新ジョブは最新を調べない")
}

func (r *updateReleases) Tag(_ context.Context, v string) (dist.Release, error) {
	if r.tagErr != nil {
		return dist.Release{}, r.tagErr
	}
	return dist.Release{Version: v}, nil
}

func (r *updateReleases) Fetch(_ context.Context, rel dist.Release, dir string) (string, error) {
	r.fetched = append(r.fetched, rel.Version)
	if r.fetchErr != nil {
		return "", r.fetchErr
	}
	return filepath.Join(dir, "pochi"), nil
}

// updateFixture は、更新ジョブの偽のマシン。置き場のバイナリの版 (binVersion) を、install の結果で書き換える。
type updateFixture struct {
	t      *testing.T
	deps   updateDeps
	layout service.Layout
	rel    *updateReleases
	// agentUpdate と agentErr は、エージェントの状態の配信が返す agent.update。
	agentUpdate *protocol.Update
	agentErr    error
	// fetchedVersion は取り出した pochi が名乗る版 (空なら求めた版)。noUpdate は update を持たない。startErr は起動できない。
	fetchedVersion string
	noUpdate       bool
	startErr       error
	// dryRunErr は install --dry-run の結果。install は、置く版 (installTo) と、印を残すか (leaveMarker) と結果 (installErr) を決める。
	dryRunErr   error
	installTo   string
	installErr  error
	leaveMarker bool
	busy        []string
	busyErr     error
	busyAsked   int
	// compatOut と compatErr は、取り出した版の update compat の結果 (docs/decisions/0061)。既定は何も名乗らない版
	compatOut  string
	compatErr  error
	binVersion string
	marker     bool
	calls      []string
	kicked     int
	kickErr    error
	locked     bool
}

const updateCurrent = "0.3.0"

func newUpdateFixture(t *testing.T) *updateFixture {
	layout := service.DefaultLayout()
	dir := t.TempDir()
	layout.LogDir = dir
	layout.BinPath = filepath.Join(dir, "bin", "pochi")
	f := &updateFixture{t: t, layout: layout, rel: &updateReleases{}, binVersion: updateCurrent}
	clock := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	f.deps = updateDeps{
		goos: "darwin", euid: 0, layout: layout, version: updateCurrent,
		now:         func() time.Time { clock = clock.Add(time.Second); return clock },
		releases:    f.rel,
		compat:      selfCompat(),
		busyRunners: func(context.Context) ([]string, error) { f.busyAsked++; return f.busy, f.busyErr },
		mkdirTemp:   func() (string, error) { return t.TempDir(), nil },
		removeAll:   func(string) error { return nil },
		output: func(_ context.Context, argv []string) (string, error) {
			f.calls = append(f.calls, strings.Join(argv[1:], " "))
			if argv[0] == layout.BinPath {
				return "pochi " + f.binVersion + "\n", nil
			}
			switch {
			case f.startErr != nil:
				return "", f.startErr
			case argv[1] == "--version":
				v := f.fetchedVersion
				if v == "" {
					v = f.target()
				}
				return "pochi " + v + "\n", nil
			case argv[1] == "update" && f.noUpdate:
				return "", errors.New("exit status 2")
			case argv[1] == "update" && argv[2] == "compat":
				return f.compatOut, f.compatErr
			}
			return "", nil
		},
		runStep: func(_ context.Context, argv []string, stdout, stderr io.Writer) error {
			f.calls = append(f.calls, strings.Join(argv[1:], " "))
			if len(argv) > 2 && argv[2] == "--dry-run" {
				if f.dryRunErr != nil {
					fmt.Fprintln(stderr, "pochi install: 古い置き方です")
				}
				return f.dryRunErr
			}
			if f.installTo != "" {
				f.binVersion = f.installTo
			}
			f.marker = f.leaveMarker
			if f.installErr != nil {
				fmt.Fprintln(stderr, "pochi install: 更新した版のエージェントが動いていません")
			}
			return f.installErr
		},
		kickstart:   func(context.Context) error { f.kicked++; return f.kickErr },
		jobStatus:   func(context.Context) (service.Status, error) { return service.Status{}, nil },
		reregister:  func(context.Context) error { t.Error("登録を作り直した"); return nil },
		agentUpdate: func(context.Context) (*protocol.Update, error) { return f.agentUpdate, f.agentErr },
		lock: func(string) (func(), bool, error) {
			if f.locked {
				return nil, false, nil
			}
			return func() {}, true, nil
		},
		exists: func(path string) (bool, error) {
			if path != installPendingPath(layout) {
				t.Errorf("印でないものを確かめた: %s", path)
			}
			return f.marker, nil
		},
	}
	return f
}

func (f *updateFixture) target() string {
	req, err := selfupdate.ReadRequest(f.layout.UpdateRequestPath())
	if err != nil {
		f.t.Fatal(err)
	}
	return req.Version
}

func (f *updateFixture) request(v string) {
	f.t.Helper()
	if err := selfupdate.WriteRequest(f.layout.UpdateRequestPath(), selfupdate.Request{Version: v, RequestedAt: time.Now()}); err != nil {
		f.t.Fatal(err)
	}
}

func (f *updateFixture) run() (int, selfupdate.Result, string) {
	f.t.Helper()
	var out bytes.Buffer
	code := updateMain(context.Background(), f.deps, []string{"run"}, &out, &out)
	res, ok, err := selfupdate.ReadResult(f.layout.UpdateResultPath())
	if err != nil || !ok {
		f.t.Fatalf("結果が無い: %v (%s)", err, out.String())
	}
	return code, res, out.String()
}

func (f *updateFixture) installed() bool {
	return slices.Contains(f.calls, "install")
}

// 正常な更新: 取って確かめ、install --dry-run を通し、busy を確かめ直してから、取り出した版の install で置く。
func TestUpdateRunApplies(t *testing.T) {
	f := newUpdateFixture(t)
	f.request("0.3.1")
	f.installTo = "0.3.1"
	code, res, out := f.run()
	if code != exitOK || res.Outcome != selfupdate.Applied || res.Target != "0.3.1" || res.From != updateCurrent || res.Attempts != 0 || res.FinishedAt.IsZero() {
		t.Fatalf("code %d, 結果 %+v\n%s", code, res, out)
	}
	want := []string{"--version", "update --help", "install --dry-run", "update compat", "install", "--version"}
	if !slices.Equal(f.calls, want) {
		t.Errorf("手順 = %q (期待は %q)", f.calls, want)
	}
	if !slices.Equal(f.rel.fetched, []string{"0.3.1"}) {
		t.Errorf("取得 = %q", f.rel.fetched)
	}
}

// 見送り: 同じ版なら何も取らずに適用済み。ジョブ中か、それを確かめられなければ何も置かない。
func TestUpdateRunDefers(t *testing.T) {
	t.Run("同じ版", func(t *testing.T) {
		f := newUpdateFixture(t)
		f.request(updateCurrent)
		code, res, _ := f.run()
		if code != exitOK || res.Outcome != selfupdate.Applied || len(f.rel.fetched) != 0 || len(f.calls) != 0 {
			t.Errorf("code %d, 結果 %+v, 取得 %q, 手順 %q", code, res, f.rel.fetched, f.calls)
		}
	})
	for _, tc := range []struct {
		name    string
		busy    []string
		busyErr error
		detail  string
	}{
		{"ジョブ中", []string{"mac-1-2"}, nil, "mac-1-2"},
		{"状態を読めない", nil, errors.New("connection refused"), "確かめられない"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newUpdateFixture(t)
			f.request("0.3.1")
			f.busy, f.busyErr = tc.busy, tc.busyErr
			code, res, _ := f.run()
			if code != exitOK || res.Outcome != selfupdate.Deferred || res.Reason != selfupdate.ReasonBusy || !strings.Contains(res.Detail, tc.detail) {
				t.Errorf("code %d, 結果 %+v", code, res)
			}
			if f.installed() {
				t.Error("ジョブ中なのに置いた")
			}
			if res.Attempts != 1 {
				t.Errorf("回数 = %d", res.Attempts)
			}
		})
	}
	t.Run("別の更新ジョブが動いている", func(t *testing.T) {
		f := newUpdateFixture(t)
		f.request("0.3.1")
		f.locked = true
		var out bytes.Buffer
		if code := updateMain(context.Background(), f.deps, []string{"run"}, &out, &out); code != exitOK {
			t.Errorf("code %d", code)
		}
		if _, ok, _ := selfupdate.ReadResult(f.layout.UpdateResultPath()); ok || len(f.rel.fetched) != 0 {
			t.Errorf("重なった更新ジョブが動いた: %s", out.String())
		}
	})
}

// ジョブの実行中に入れてよい版 (update compat で、いまの版の受け付ける形を全部名乗る) は、ランナーが空くのを待たずに置く (docs/decisions/0061)。
func TestUpdateRunDuringJobs(t *testing.T) {
	for _, tc := range []struct {
		name    string
		busy    []string
		busyErr error
	}{
		{"ジョブ中", []string{"mac-1-1", "mac-1-2"}, nil},
		{"状態を読めない", nil, errors.New("connection refused")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newUpdateFixture(t)
			f.request("0.3.1")
			f.installTo = "0.3.1"
			f.busy, f.busyErr = tc.busy, tc.busyErr
			f.compatOut = selfCompat().String() + "\n"
			code, res, out := f.run()
			if code != exitOK || res.Outcome != selfupdate.Applied || !f.installed() {
				t.Fatalf("code %d, 結果 %+v\n%s", code, res, out)
			}
			if f.busyAsked != 0 {
				t.Errorf("入れてよい版なのに、ランナーが空いているかを確かめた (%d 回)", f.busyAsked)
			}
			if !strings.Contains(out, "ジョブの実行中でも止めずに入れられる版") {
				t.Errorf("ログに残していない:\n%s", out)
			}
		})
	}
}

// ジョブの実行中に入れてよいと名乗らない版は、今までどおり、ジョブを実行中のランナーがあれば見送る (docs/decisions/0061)。
func TestUpdateRunWaitsForVersionsUnsafeDuringJobs(t *testing.T) {
	for _, tc := range []struct {
		name      string
		compatOut string
		compatErr error
		detail    string
	}{
		{"update compat を持たない版", "", errors.New("exit status 2"), "名乗らない版"},
		{"名乗りを読めない", "pochi update compat\n", nil, "読めない版"},
		{"hook の呼び出しの形が合わない", `{"jobClean":[2]}`, nil, "形が合わない版"},
		{"何も受け付けない", `{"jobClean":[]}`, nil, "形が合わない版"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newUpdateFixture(t)
			f.request("0.3.1")
			f.installTo = "0.3.1"
			f.busy = []string{"mac-1-1"}
			f.compatOut, f.compatErr = tc.compatOut, tc.compatErr
			code, res, out := f.run()
			if code != exitOK || res.Outcome != selfupdate.Deferred || res.Reason != selfupdate.ReasonBusy || f.installed() {
				t.Fatalf("code %d, 結果 %+v, 手順 %q\n%s", code, res, f.calls, out)
			}
			if !strings.Contains(res.Detail, tc.detail) || !strings.Contains(res.Detail, "mac-1-1") {
				t.Errorf("理由 = %q", res.Detail)
			}
		})
	}
	t.Run("空いていれば置く", func(t *testing.T) {
		f := newUpdateFixture(t)
		f.request("0.3.1")
		f.installTo = "0.3.1"
		f.compatErr = errors.New("exit status 2")
		if code, res, out := f.run(); code != exitOK || res.Outcome != selfupdate.Applied || f.busyAsked != 1 {
			t.Fatalf("code %d, 結果 %+v, 確かめた回数 %d\n%s", code, res, f.busyAsked, out)
		}
	})
}

// update compat は、この版の job-clean が受け付ける形を、取り出した版に聞く側 (ParseCompat) が読める 1 行で出す。
func TestUpdateCompat(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := updateMain(context.Background(), newUpdateDeps(), []string{"compat"}, &out, &errOut); code != exitOK {
		t.Fatalf("code %d: %s", code, errOut.String())
	}
	c, err := selfupdate.ParseCompat(out.String())
	if err != nil || !c.SafeDuringJobs(selfCompat()) || !slices.Contains(c.JobClean, jobhook.Contract) {
		t.Errorf("出力 %q を読み直すと %+v, %v", out.String(), c, err)
	}
	if strings.Count(out.String(), "\n") != 1 {
		t.Errorf("1 行でない: %q", out.String())
	}
	if code := updateMain(context.Background(), newUpdateDeps(), []string{"compat", "x"}, &out, &errOut); code != exitUsage {
		t.Errorf("余分な引数で code %d", code)
	}
}

// 検証の失敗: 取得・照合・署名・版・update の有無・手動の移行のどれかで止まったら、何も置かない。
func TestUpdateRunVerificationFailures(t *testing.T) {
	for _, tc := range []struct {
		name   string
		prep   func(f *updateFixture)
		reason selfupdate.Reason
	}{
		{"GitHub に届かない", func(f *updateFixture) { f.rel.tagErr = fmt.Errorf("x: %w", dist.ErrUnavailable) }, selfupdate.ReasonUnavailable},
		{"版がまだ無い", func(f *updateFixture) { f.rel.tagErr = fmt.Errorf("x: %w", dist.ErrNotFound) }, selfupdate.ReasonNotFound},
		{"署名か照合が合わない", func(f *updateFixture) { f.rel.fetchErr = fmt.Errorf("署名: %w", dist.ErrBroken) }, selfupdate.ReasonBroken},
		{"取り出した版が違う", func(f *updateFixture) { f.fetchedVersion = "0.2.9" }, selfupdate.ReasonBroken},
		{"起動できない", func(f *updateFixture) { f.startErr = errors.New("bad CPU type") }, selfupdate.ReasonUnsupported},
		{"update を持たない版", func(f *updateFixture) { f.noUpdate = true }, selfupdate.ReasonUnsupported},
		{"手動の移行が要る", func(f *updateFixture) { f.dryRunErr = errors.New("exit status 1") }, selfupdate.ReasonNeedsSetup},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newUpdateFixture(t)
			f.request("0.3.1")
			f.installTo = "0.3.1"
			tc.prep(f)
			code, res, out := f.run()
			if code != exitError || res.Outcome != selfupdate.Failed || res.Reason != tc.reason || res.Detail == "" {
				t.Errorf("code %d, 結果 %+v\n%s", code, res, out)
			}
			if f.installed() || f.binVersion != updateCurrent {
				t.Errorf("確かめられないのに置いた: %q", f.calls)
			}
		})
	}
}

// 復旧: 置いた版が起動しなければ install が戻す (rolled-back)。戻すのも失敗して印が残れば stuck。
func TestUpdateRunRecovery(t *testing.T) {
	t.Run("戻した", func(t *testing.T) {
		f := newUpdateFixture(t)
		f.request("0.3.1")
		f.installErr = errors.New("exit status 1") // install は直前の版に戻して 1 で終わる (binVersion は変えない)
		code, res, _ := f.run()
		if code != exitError || res.Reason != selfupdate.ReasonRolledBack || !strings.Contains(res.Detail, "エージェントが動いていません") {
			t.Errorf("code %d, 結果 %+v", code, res)
		}
		if res.Reason.Retryable() {
			t.Error("戻した版をもう一度試すことになる")
		}
	})
	t.Run("戻すのも失敗した", func(t *testing.T) {
		f := newUpdateFixture(t)
		f.request("0.3.1")
		f.installTo, f.leaveMarker, f.installErr = "0.3.1", true, errors.New("exit status 1")
		_, res, _ := f.run()
		if res.Reason != selfupdate.ReasonStuck || !strings.Contains(res.Detail, "sudo pochi setup") {
			t.Errorf("結果 %+v", res)
		}
	})
	t.Run("成功と言っても版が違えば成功にしない", func(t *testing.T) {
		f := newUpdateFixture(t)
		f.request("0.3.1")
		f.installTo = "0.3.2"
		_, res, _ := f.run()
		if res.Outcome == selfupdate.Applied {
			t.Errorf("結果 %+v", res)
		}
	})
}

// 回数は、同じ版で続けて失敗・見送りになった数。成功したら 0 に戻し、版が変われば数え直す。
func TestUpdateRunCountsAttempts(t *testing.T) {
	f := newUpdateFixture(t)
	f.request("0.3.1")
	f.rel.tagErr = fmt.Errorf("x: %w", dist.ErrUnavailable)
	for want := 1; want <= 3; want++ {
		if _, res, _ := f.run(); res.Attempts != want {
			t.Fatalf("%d 回目の回数 = %d", want, res.Attempts)
		}
	}
	f.request("0.3.2")
	if _, res, _ := f.run(); res.Attempts != 1 {
		t.Errorf("版を変えたのに数え直さない: %d", res.Attempts)
	}
	f.rel.tagErr = nil
	f.installTo = "0.3.2"
	if _, res, _ := f.run(); res.Attempts != 0 || res.Outcome != selfupdate.Applied {
		t.Errorf("成功したのに回数が残る: %+v", res)
	}
}

// kickstart が 0 で返っても、更新ジョブが開始前に止まることがある (#372)。
func TestUpdateStartWithoutReceipt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newUpdateFixture(t)
		f.deps.now = time.Now
		f.deps.jobStatus = func(context.Context) (service.Status, error) {
			return service.Status{SpawnFailed: true, SpawnFailure: "OS_REASON_CODESIGNING"}, nil
		}
		f.deps.reregister = func(context.Context) error { return nil }
		f.request(updateCurrent)
		_, before, _ := f.run()
		time.Sleep(time.Second)
		var out, diag bytes.Buffer
		start := time.Now()
		code := updateStart(t.Context(), f.deps, "v"+updateCurrent, &out, &diag)
		if code != exitError || out.Len() != 0 || !strings.Contains(diag.String(), "pochi update status") || time.Since(start) != 2*updateStartTimeout {
			t.Errorf("開始記録なしで code %d, stdout %q, stderr %q", code, out.String(), diag.String())
		}
		updateStatus(t.Context(), f.deps, &out, &diag)
		for _, msg := range []string{diag.String(), out.String()} {
			if !strings.Contains(msg, "OS_REASON_CODESIGNING") || !strings.Contains(msg, "codesign --verify") {
				t.Errorf("診断がない: %s", msg)
			}
		}
		if after, ok, err := selfupdate.ReadResult(f.layout.UpdateResultPath()); err != nil || !ok || after != before {
			t.Errorf("前の結果を変更した: %+v %v", after, err)
		}
	})
}

// pochi を置き換えたあとの起動は、launchd が覚えた前の版の起動制約で拒まれ (#404)、起こし直しても直らないことがある (#427)。
// 登録を作り直すまで始まらない launchd を模す。
func TestUpdateStartReregisters(t *testing.T) {
	constraint := service.Status{State: service.StateWaiting, SpawnFailed: true, SpawnFailure: "OS_REASON_CODESIGNING"}
	noReason := service.Status{State: service.StateWaiting, SpawnFailed: true}
	for _, tc := range []struct {
		name          string
		status        service.Status
		statusErr     error
		kickErr       error // 登録を作り直すまでの kickstart の誤り
		reregisterErr error
		locked        bool
		kicks, regs   int
		code          int
	}{
		{name: "起動制約で拒まれた", status: constraint, kicks: 2, regs: 1, code: exitOK},
		{name: "launchd が理由を残さずに起こせなかった", status: noReason, kicks: 2, regs: 1, code: exitOK},
		{name: "登録が外れたまま", status: service.Status{State: service.StateNotStarted}, kickErr: errors.New("not found"), kicks: 2, regs: 1, code: exitOK},
		{name: "登録し直せない", status: constraint, reregisterErr: errors.New("input/output error"), kicks: 1, regs: 1, code: exitError},
		{name: "遅れて始まった更新が動いている", status: constraint, locked: true, kicks: 1, code: exitError},
		{name: "動いている", status: service.Status{State: service.StateRunning, PID: 42}, kicks: 1, code: exitError},
		{name: "起こせなかったのではない", status: service.Status{State: service.StateWaiting}, kicks: 1, code: exitError},
		{name: "管理者が止めた", status: service.Status{State: service.StateStopped}, kickErr: errors.New("not found"), kicks: 1, code: exitError},
		{name: "状態が分からない", status: constraint, statusErr: errors.New("timeout"), kicks: 1, code: exitError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newUpdateFixture(t)
				f.deps.now = time.Now
				f.locked = tc.locked
				f.deps.jobStatus = func(context.Context) (service.Status, error) { return tc.status, tc.statusErr }
				regs := 0
				f.deps.reregister = func(context.Context) error { regs++; return tc.reregisterErr }
				var requests []selfupdate.Request
				f.deps.kickstart = func(ctx context.Context) error {
					f.kicked++
					req, err := selfupdate.ReadRequest(f.layout.UpdateRequestPath())
					if err != nil {
						return err
					}
					requests = append(requests, req)
					if regs == 0 {
						return tc.kickErr // nil なら、launchctl は 0 で返るが更新ジョブは始まらない
					}
					updateRun(ctx, f.deps, io.Discard, io.Discard)
					return nil
				}
				var out, diag bytes.Buffer
				if code := updateStart(t.Context(), f.deps, "v"+updateCurrent, &out, &diag); code != tc.code || f.kicked != tc.kicks || regs != tc.regs {
					t.Fatalf("code %d, kickstart %d 回, 登録 %d 回: %s", code, f.kicked, regs, diag.String())
				}
				if len(requests) == 2 && requests[0] != requests[1] {
					t.Errorf("要求を書き直した: %+v", requests)
				}
			})
		})
	}
}

func TestUpdateStartFastFinish(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newUpdateFixture(t)
		f.deps.now = time.Now
		f.deps.jobStatus = func(context.Context) (service.Status, error) {
			t.Error("前回の終了理由で開始を判定した")
			return service.Status{SpawnFailure: "OS_REASON_CODESIGNING"}, nil
		}
		f.deps.kickstart = func(ctx context.Context) error {
			go func() {
				time.Sleep(250 * time.Millisecond)
				if updateRun(ctx, f.deps, io.Discard, io.Discard) != exitOK {
					t.Error("同じ版の確認に失敗")
				}
			}()
			return nil
		}
		var out, diag bytes.Buffer
		if code := updateStart(t.Context(), f.deps, "v"+updateCurrent, &out, &diag); code != exitOK || diag.Len() != 0 {
			t.Fatalf("code %d: %s", code, diag.String())
		}
		out.Reset()
		updateStatus(t.Context(), f.deps, &out, &diag)
		if !strings.Contains(out.String(), "適用済み") || strings.Contains(out.String(), "要求:") {
			t.Error(out.String())
		}
	})
}

// start は、版の書式を確かめて要求を書き、更新ジョブの開始を確かめる。取得はしない。
func TestUpdateStart(t *testing.T) {
	f := newUpdateFixture(t)
	f.deps.kickstart = func(context.Context) error {
		f.kicked++
		req, err := selfupdate.ReadRequest(f.layout.UpdateRequestPath())
		if err != nil {
			return err
		}
		return selfupdate.WriteResult(f.layout.UpdateResultPath(), selfupdate.Result{
			Target: req.Version, RequestedAt: req.RequestedAt, StartedAt: f.deps.now(), Outcome: selfupdate.Running,
		})
	}
	var out bytes.Buffer
	if code := updateMain(context.Background(), f.deps, []string{"start", "v0.3.1"}, &out, &out); code != exitOK {
		t.Fatalf("code %d: %s", code, out.String())
	}
	if f.target() != "0.3.1" || f.kicked != 1 || len(f.rel.fetched) != 0 {
		t.Errorf("要求 %q, kickstart %d 回, 取得 %q", f.target(), f.kicked, f.rel.fetched)
	}
	info, err := os.Stat(f.layout.UpdateRequestPath())
	if err != nil || info.Mode().Perm() != 0o644 {
		t.Errorf("要求のファイル: %v %v", info.Mode(), err)
	}

	for _, bad := range []string{"0.3.1", "v0.3", "latest", "v0.3.1-rc1", "v0.3.1/../x", ""} {
		f := newUpdateFixture(t)
		out.Reset()
		if code := updateMain(context.Background(), f.deps, []string{"start", bad}, &out, &out); code != exitUsage || f.kicked != 0 {
			t.Errorf("%q: code %d, kickstart %d 回", bad, code, f.kicked)
		}
		if _, err := os.Stat(f.layout.UpdateRequestPath()); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%q で要求を書いた", bad)
		}
	}
	// 余計な引数は受け付けない (sudoers の規則と同じ形だけ)
	f2 := newUpdateFixture(t)
	if code := updateMain(context.Background(), f2.deps, []string{"start", "v0.3.1", "extra"}, &out, &out); code != exitUsage || f2.kicked != 0 {
		t.Errorf("余計な引数: code %d", code)
	}
	// root でなければ何もしない
	f3 := newUpdateFixture(t)
	f3.deps.euid = 501
	if code := updateMain(context.Background(), f3.deps, []string{"start", "v0.3.1"}, &out, &out); code != exitError || f3.kicked != 0 {
		t.Errorf("root でない: code %d", code)
	}
	// 更新ジョブを起こせなければ、入れ直し方を示して失敗
	f4 := newUpdateFixture(t)
	f4.kickErr = errors.New("Could not find service")
	out.Reset()
	if code := updateMain(context.Background(), f4.deps, []string{"start", "v0.3.1"}, &out, &out); code != exitError || !strings.Contains(out.String(), "sudo pochi setup") {
		t.Errorf("起こせない: code %d\n%s", code, out.String())
	}
}

func TestUpdateStatus(t *testing.T) {
	f := newUpdateFixture(t)
	var out bytes.Buffer
	if code := updateMain(context.Background(), f.deps, []string{"status"}, &out, &out); code != exitOK || !strings.Contains(out.String(), "まだ更新したことがありません") {
		t.Errorf("code %d\n%s", code, out.String())
	}
	f.request("0.3.1")
	f.rel.fetchErr = fmt.Errorf("署名: %w", dist.ErrBroken)
	f.run()
	out.Reset()
	updateMain(context.Background(), f.deps, []string{"status"}, &out, &out)
	for _, want := range []string{"v0.3.1 へ 失敗 (broken)", "署名", "もう自動では試しません"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("%q が無い:\n%s", want, out.String())
		}
	}
}

// status は、エージェントの見立て (agent.update) も出す。届かなくても、結果のファイルは出す。
func TestUpdateStatusShowsAgent(t *testing.T) {
	target := "0.3.1"
	for name, tc := range map[string]struct {
		update *protocol.Update
		err    error
		want   string
	}{
		"固定":      {update: &protocol.Update{Mode: protocol.UpdatePinned, Target: &target, Status: protocol.UpdateWaiting}, want: "エージェント: 設定で v0.3.1 に固定。ジョブを実行中のランナーが空くか"},
		"最新":      {update: &protocol.Update{Mode: protocol.UpdateLatest, Status: protocol.UpdateUnknown}, want: "最新の版をまだ調べられていない)。適用する版か前の結果がまだ分かりません"},
		"手動":      {update: &protocol.Update{Mode: protocol.UpdateManual, Status: protocol.UpdateIdle}, want: "エージェント: 手動 ("},
		"更新情報が無い": {want: "エージェント: 更新情報がありません"},
		"届かない":    {err: errors.New("connection refused"), want: "エージェント: 状態を読めません (動いていないかもしれません): connection refused"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newUpdateFixture(t)
			f.agentUpdate, f.agentErr = tc.update, tc.err
			var out bytes.Buffer
			if code := updateMain(context.Background(), f.deps, []string{"status"}, &out, &out); code != exitOK {
				t.Errorf("code %d", code)
			}
			if !strings.Contains(out.String(), tc.want) || !strings.Contains(out.String(), "まだ更新したことがありません") {
				t.Errorf("%q が無い:\n%s", tc.want, out.String())
			}
		})
	}
}

// status は最後の結果を残し、同じ版の再試行を待っているときだけ再要求を案内する (#297・#349)。
func TestUpdateStatusHintFollowsAgent(t *testing.T) {
	same, other := "0.3.1", "0.3.2"
	const (
		again    = "時間をおいて、エージェントがもう一度要求します"
		giveUp   = "この版はもう自動では試しません"
		stopped  = "設定で自動の更新をやめたので、この結果の版はもう要求しません"
		switched = "いまの対象は v0.3.2 なので、この結果の版はもう要求しません"
	)
	for name, tc := range map[string]struct {
		outcome selfupdate.Outcome
		reason  selfupdate.Reason
		update  *protocol.Update
		err     error
		want    string // 空なら、どの案内も出ない
	}{
		"手動に戻した":         {outcome: selfupdate.Failed, reason: selfupdate.ReasonNotFound, update: &protocol.Update{Mode: protocol.UpdateManual, Status: protocol.UpdateIdle}, want: stopped},
		"別の版に固定し直した":     {outcome: selfupdate.Failed, reason: selfupdate.ReasonNotFound, update: &protocol.Update{Mode: protocol.UpdatePinned, Target: &other, Status: protocol.UpdateApplying}, want: switched},
		"最新が別の版になった":     {outcome: selfupdate.Deferred, reason: selfupdate.ReasonBusy, update: &protocol.Update{Mode: protocol.UpdateLatest, Target: &other, Status: protocol.UpdateWaiting}, want: switched},
		"やり直さない失敗のあと手動へ": {outcome: selfupdate.Failed, reason: selfupdate.ReasonBroken, update: &protocol.Update{Mode: protocol.UpdateManual, Status: protocol.UpdateIdle}, want: stopped},
		"同じ版で待っている":      {outcome: selfupdate.Failed, reason: selfupdate.ReasonNotFound, update: &protocol.Update{Mode: protocol.UpdatePinned, Target: &same, Status: protocol.UpdateWaiting}, want: again},
		"同じ版で見送り":        {outcome: selfupdate.Deferred, reason: selfupdate.ReasonBusy, update: &protocol.Update{Mode: protocol.UpdatePinned, Target: &same, Status: protocol.UpdateWaiting}, want: again},
		"同じ版でやり直さない失敗":   {outcome: selfupdate.Failed, reason: selfupdate.ReasonBroken, update: &protocol.Update{Mode: protocol.UpdatePinned, Target: &same, Status: protocol.UpdateHeld}, want: giveUp},
		"最新をまだ調べていない":    {outcome: selfupdate.Failed, reason: selfupdate.ReasonNotFound, update: &protocol.Update{Mode: protocol.UpdateLatest, Status: protocol.UpdateUnknown}},
		"最新が同じ版で待っている":   {outcome: selfupdate.Failed, reason: selfupdate.ReasonUnavailable, update: &protocol.Update{Mode: protocol.UpdateLatest, Target: &same, Status: protocol.UpdateWaiting}, want: again},
		"最新が別の版で適用済み":    {outcome: selfupdate.Failed, reason: selfupdate.ReasonUnavailable, update: &protocol.Update{Mode: protocol.UpdateLatest, Target: &other, Status: protocol.UpdateIdle}, want: switched},
		"同じ版を既に要求した":     {outcome: selfupdate.Failed, reason: selfupdate.ReasonNotFound, update: &protocol.Update{Mode: protocol.UpdateLatest, Target: &same, Status: protocol.UpdateApplying}},
		"エージェントに届かない":    {outcome: selfupdate.Failed, reason: selfupdate.ReasonNotFound, update: &protocol.Update{Mode: protocol.UpdatePinned, Target: &same, Status: protocol.UpdateWaiting}, err: errors.New("connection refused")},
		"起動直後で更新情報が無い":   {outcome: selfupdate.Failed, reason: selfupdate.ReasonUnavailable},
		"見送り後に更新情報が無い":   {outcome: selfupdate.Deferred, reason: selfupdate.ReasonBusy},
		"適用済みには案内が無い":    {outcome: selfupdate.Applied, update: &protocol.Update{Mode: protocol.UpdateManual, Status: protocol.UpdateIdle}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newUpdateFixture(t)
			f.agentUpdate, f.agentErr = tc.update, tc.err
			now := time.Now()
			res := selfupdate.Result{Target: same, From: updateCurrent, Outcome: tc.outcome, Reason: tc.reason, StartedAt: now, FinishedAt: now, Attempts: 2}
			if err := selfupdate.WriteResult(f.layout.UpdateResultPath(), res); err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			if code := updateMain(context.Background(), f.deps, []string{"status"}, &out, &out); code != exitOK {
				t.Errorf("code %d", code)
			}
			if tc.outcome == selfupdate.Failed {
				want := "最後の結果: v" + same + " へ 失敗 (" + string(tc.reason) + ")"
				if !strings.Contains(out.String(), want) {
					t.Errorf("%q が無い:\n%s", want, out.String())
				}
			}
			for _, hint := range []string{again, giveUp, stopped, switched} {
				if got := strings.Contains(out.String(), hint); got != (hint == tc.want) {
					t.Errorf("%q が出る = %v:\n%s", hint, got, out.String())
				}
			}
		})
	}
}

func TestOneLine(t *testing.T) {
	if got := oneLine("a\nb\tc"); got != "a b c" {
		t.Errorf("oneLine = %q", got)
	}
	if got := []rune(oneLine(strings.Repeat("あ", 500))); len(got) != updateDetailMax+1 {
		t.Errorf("長さ = %d", len(got))
	}
}
