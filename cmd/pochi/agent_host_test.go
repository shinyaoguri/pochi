package main

import (
	"bufio"
	"context"
	"errors"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shinyaoguri/pochi/internal/host"
	"github.com/shinyaoguri/pochi/internal/protocol"
	"github.com/shinyaoguri/pochi/internal/service"
)

// 作業先は、ランナーの作業領域とランナーのディレクトリ。
func TestAgentWorkPaths(t *testing.T) {
	l := service.DefaultLayout()
	if got, want := agentWorkPaths(l), []string{"/var/pochi/jobs", "/var/pochi/runners"}; !slices.Equal(got, want) {
		t.Errorf("agentWorkPaths = %v, want %v", got, want)
	}
}

// スワップと作業先の空きが snapshot の host に載り (スキーマにも合う)、作業先を読めないことと、
// 読めるようになったこと・別々のボリュームにあることがログに 1 行ずつ残る。作業先は渡したパスだけを読む。
func TestAgentHostSwapAndWork(t *testing.T) {
	dir := t.TempDir()
	inbox := filepath.Join(dir, "inbox")
	workPaths := []string{filepath.Join(dir, "jobs"), filepath.Join(dir, "runners")}

	var mu sync.Mutex
	var calls int
	var readPaths [][]string
	readWork := func(paths []string) (host.WorkSpace, error) {
		mu.Lock()
		defer mu.Unlock()
		calls++
		readPaths = append(readPaths, paths)
		if calls <= 3 {
			return host.WorkSpace{}, errors.New("statfs: 読めなかった")
		}
		return host.WorkSpace{AvailBytes: 80 << 30, TotalBytes: 460 << 30, Separate: true}, nil
	}
	deps := agentDeps{
		pollInterval: 5 * time.Millisecond,
		workPaths:    workPaths,
		samplerOptions: []host.Option{
			host.WithReader(fakeLoad()), host.WithInterval(5 * time.Millisecond), host.WithWorkReader(readWork),
		},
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
	a := &testAgent{t: t, url: strings.Fields(line)[2], inbox: inbox, stderr: stderr}
	s := a.events()

	snap := s.until("host.work", func(snap protocol.Snapshot) bool { return snap.Host != nil && snap.Host.Work != nil })
	if *snap.Host.Work != (protocol.HostWork{AvailBytes: 80 << 30, TotalBytes: 460 << 30}) {
		t.Errorf("work = %+v", *snap.Host.Work)
	}
	if snap.Host.Swap == nil || *snap.Host.Swap != (protocol.HostSwap{}) {
		t.Errorf("swap = %+v", snap.Host.Swap)
	}
	stop()
	if got := <-code; got != exitOK {
		t.Errorf("終了コード = %d", got)
	}

	mu.Lock()
	for _, paths := range readPaths {
		if !slices.Equal(paths, workPaths) {
			t.Errorf("読んだパス = %v, want %v", paths, workPaths)
		}
	}
	mu.Unlock()
	log := stderr.String()
	for _, want := range []string{
		"ジョブの作業先の空きを取れません: statfs: 読めなかった",
		"ジョブの作業先の空きを取れるようになりました",
		"ジョブの作業先が別々のボリュームにあります。空きの少ない方を配ります: " + workPaths[0] + "・" + workPaths[1],
	} {
		if n := strings.Count(log, want); n != 1 {
			t.Errorf("ログに %q が %d 回 (1 回のはず):\n%s", want, n, log)
		}
	}
	if strings.Contains(log, "スワップを取れ") {
		t.Errorf("スワップは読めているのにログに出た:\n%s", log)
	}
}
