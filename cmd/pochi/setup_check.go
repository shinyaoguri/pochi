package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/shinyaoguri/pochi/internal/configsync"
	"github.com/shinyaoguri/pochi/internal/ghauth"
	"github.com/shinyaoguri/pochi/internal/machine"
	"github.com/shinyaoguri/pochi/internal/protocol"
	"github.com/shinyaoguri/pochi/internal/runner"
	"github.com/shinyaoguri/pochi/internal/service"
)

// setupCheckInterval は、`pochi setup` の確かめる段で、状態を見直す間隔。
const setupCheckInterval = 5 * time.Second

// setupCheckDeps は、確かめる段 (隠しユーザーとして動く) が触るところ。テストで差し替える。
type setupCheckDeps struct {
	// fetchSnapshot は、エージェントの状態 (/v1/state) を読む。
	fetchSnapshot func(ctx context.Context) (*protocol.Snapshot, error)
	// loadConfig は、エージェントの置き場の last-known-good を読むだけで返す (configsync.LoadCurrent)。
	loadConfig func() (configsync.Revision, bool)
	// local は、この Mac に置いたランナーを返す。
	local func() ([]runner.Instance, error)
	// registered は、organization に登録されているランナーを GitHub での状態と一緒に返す。秘密鍵を読むので、隠しユーザーとして呼ぶ。
	registered func(ctx context.Context, m machine.Machine) ([]runner.Registration, error)
	now        func() time.Time
	sleep      func(time.Duration)
}

func newSetupCheckDeps(layout service.Layout) setupCheckDeps {
	client := &http.Client{Timeout: 2 * time.Second}
	local := &runner.Manager{Layout: layout}
	var gh *runner.Manager
	return setupCheckDeps{
		fetchSnapshot: func(ctx context.Context) (*protocol.Snapshot, error) {
			return fetchSnapshot(ctx, client, "http://"+defaultListen+"/v1/state")
		},
		loadConfig: func() (configsync.Revision, bool) { return configsync.LoadCurrent(layout.ConfigDir) },
		local:      local.List,
		registered: func(ctx context.Context, m machine.Machine) ([]runner.Registration, error) {
			// トークンの取得元は、最初に取れたものを使い回す (取れなかったら次の回にやり直す)
			if gh == nil {
				keyPath := filepath.Join(layout.SecretsDir, filepath.Base(ghauth.DefaultPrivateKeyPath))
				tokens, _, err := machineTokens(ctx, m, keyPath, "")
				if err != nil {
					return nil, err
				}
				gh = &runner.Manager{Layout: layout, Tokens: tokens}
			}
			return gh.Registered(ctx, m.Org)
		},
		now:   time.Now,
		sleep: time.Sleep,
	}
}

// checkItem は、確かめる項目 1 つの結果。
type checkItem struct {
	title  string
	ok     bool
	detail string
}

// setupCheck は、確かめる段の本体。期限までに全項目がそろえば exitOK、そろわなければ最後の結果を表示して exitError。
func setupCheck(ctx context.Context, d setupCheckDeps, loadMachine func(string) (machine.Machine, error), layout service.Layout,
	timeout time.Duration, stdout, stderr io.Writer) int {
	m, err := loadMachine(layout.MachineFile)
	if err != nil {
		fmt.Fprintf(stderr, "pochi setup: マシン側の設定を読めません (初期設定が済んでいない): %v\n", err)
		return exitError
	}
	deadline := d.now().Add(timeout)
	var items []checkItem
	for {
		items = d.round(ctx, m)
		if allOK(items) {
			printItems(stdout, items)
			return exitOK
		}
		if ctx.Err() != nil || !d.now().Before(deadline) {
			break
		}
		d.sleep(setupCheckInterval)
	}
	printItems(stdout, items)
	fmt.Fprintf(stderr, `
pochi setup: %s 待っても、確かめられない項目があります (上の × の行)。セットアップは終わっていません。
  見るもの:  pochi service status・%s のログ・https://github.com/organizations/%s/settings/actions/runners
  直したら、同じコマンド (sudo pochi setup) をやり直してください。済んでいる段は飛ばして、確かめ直します
`, timeout, layout.LogDir, m.Org)
	return exitError
}

// round は、全項目を 1 回確かめる。前の項目がそろっていなければ、後ろの項目は「待っている」とする
// (同期の前に数えると古い設定で数え、台数がそろう前に GitHub に問い合わせても意味が無い)。
func (d setupCheckDeps) round(ctx context.Context, m machine.Machine) []checkItem {
	agent := checkItem{title: "エージェント"}
	sync := checkItem{title: "設定の同期", detail: "エージェントの応答を待っています"}
	count := checkItem{title: "ランナーの台数", detail: "設定の同期を待っています"}
	online := checkItem{title: "GitHub への接続", detail: "ランナーの台数がそろうのを待っています"}
	items := func() []checkItem { return []checkItem{agent, sync, count, online} }

	snap, err := d.fetchSnapshot(ctx)
	switch {
	case err != nil:
		agent.detail = fmt.Sprintf("応答しない (%v)", err)
		return items()
	case snap.Agent == nil:
		agent.detail = "応答したが版を名乗らない (古い版が動いている)"
		return items()
	case snap.Agent.Version != version:
		agent.detail = fmt.Sprintf("動いている版が %s (置いた版は %s)", snap.Agent.Version, version)
		return items()
	}
	agent.ok, agent.detail = true, "版 "+version+" が応答している"

	rev, ok := d.loadConfig()
	switch {
	case snap.Sync.Status != protocol.SyncOK:
		sync.detail = fmt.Sprintf("同期の状態が %s", snap.Sync.Status)
		return items()
	case snap.Sync.Revision == nil:
		sync.detail = "エージェントがまだ設定を取得していない"
		return items()
	case !ok:
		sync.detail = "設定の置き場 (last-known-good) を読めない"
		return items()
	case rev.SHA != *snap.Sync.Revision:
		sync.detail = fmt.Sprintf("エージェントのリビジョン %s が、置き場の %s と違う (切り替えの途中)", short(*snap.Sync.Revision), short(rev.SHA))
		return items()
	}
	sync.ok, sync.detail = true, "リビジョン "+short(rev.SHA)

	own, _ := ownRunners(rev.Config, m.Org)
	want := 0
	for _, r := range own.Runners {
		want += r.Count
	}
	list, err := d.local()
	if err != nil {
		count.detail = fmt.Sprintf("この Mac のランナーを読めない (%v)", err)
		return items()
	}
	var names []string
	for _, inst := range list {
		if org, ok := inst.Scope.Org(); inst.Registered && inst.MachineID == m.ID && ok && strings.EqualFold(org, m.Org) {
			names = append(names, inst.Name)
		}
	}
	if len(names) != want {
		count.detail = fmt.Sprintf("設定は %d 台、この Mac に登録済みは %d 台 (エージェントが揃えるのを待っています)", want, len(names))
		return items()
	}
	count.ok, count.detail = true, fmt.Sprintf("設定どおり %d 台", want)

	if want == 0 {
		online.ok, online.detail = true, "ランナーは 0 台の設定"
		return items()
	}
	regs, err := d.registered(ctx, m)
	if err != nil {
		online.detail = fmt.Sprintf("GitHub のランナーの一覧を読めない (%v)", err)
		return items()
	}
	byName := map[string]runner.Registration{}
	for _, r := range regs {
		byName[r.Name] = r
	}
	var missing, offline []string
	for _, name := range names {
		switch r, found := byName[name]; {
		case !found:
			missing = append(missing, name)
		case !r.Online():
			offline = append(offline, name)
		}
	}
	if len(missing) > 0 || len(offline) > 0 {
		var why []string
		if len(missing) > 0 {
			why = append(why, "GitHub に無い: "+strings.Join(missing, ", "))
		}
		if len(offline) > 0 {
			why = append(why, "接続していない: "+strings.Join(offline, ", "))
		}
		online.detail = fmt.Sprintf("%d/%d 台 (%s)", len(names)-len(missing)-len(offline), len(names), strings.Join(why, "。"))
		return items()
	}
	online.ok, online.detail = true, fmt.Sprintf("%d/%d 台が online", len(names), len(names))
	return items()
}

func allOK(items []checkItem) bool {
	return len(items) > 0 && !slices.ContainsFunc(items, func(i checkItem) bool { return !i.ok })
}

func printItems(w io.Writer, items []checkItem) {
	for _, i := range items {
		mark := "×"
		if i.ok {
			mark = "✓"
		}
		fmt.Fprintf(w, "  %s %s: %s\n", mark, i.title, i.detail)
	}
}

// short は、コミットの SHA を表示用に縮める。
func short(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}
