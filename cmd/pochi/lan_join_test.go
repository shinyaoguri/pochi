package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shinyaoguri/pochi/internal/lantoken"
	"github.com/shinyaoguri/pochi/internal/machine"
	"github.com/shinyaoguri/pochi/internal/peers"
)

var joinNow = time.Date(2026, 12, 17, 9, 0, 0, 0, time.UTC)

// joinFixture は、仲間 mac-mini-2 (http://mac-mini-2.local:27625/) がいるネットワークの Mac。
type joinFixture struct {
	*lanCmdFixture
	peerToken string
	probed    []string
	probeID   string
	probeErr  error
}

func newJoinFixture(t *testing.T) *joinFixture {
	t.Helper()
	f := &joinFixture{lanCmdFixture: newLANCmdFixture(t), peerToken: lantoken.New(), probeID: "mac-mini-2"}
	f.deps.now = func() time.Time { return joinNow }
	f.deps.probe = func(_ context.Context, base, token string) (string, error) {
		f.probed = append(f.probed, base+" "+token)
		return f.probeID, f.probeErr
	}
	return f
}

func (f *joinFixture) link() string { return "http://Mac-Mini-2.local:27625/login#" + f.peerToken }

func (f *joinFixture) roster(t *testing.T) []peers.Entry {
	t.Helper()
	entries, err := peers.Load(lanPeersPath(f.layout))
	if err != nil {
		t.Fatal(err)
	}
	return entries
}

// 仲間のリンクで入ると、トークンを仲間のものに置き換え、名簿をその 1 台にして、見せ始める。
// リンク (トークン) は、隠しユーザーとして起こすコマンドの引数に載せない。
func TestLANJoin(t *testing.T) {
	f := newJoinFixture(t)
	if code, _, errOut := f.run("on"); code != exitOK {
		t.Fatalf("on = %d (%s)", code, errOut)
	}
	own := f.token(t)

	code, out, errOut := f.run("on", "--join", f.link(), "--port", "27700")
	if code != exitOK {
		t.Fatalf("on --join = %d (%s)", code, errOut)
	}
	if f.token(t) != f.peerToken {
		t.Error("トークンを仲間のものにしていない")
	}
	if want := []string{"http://mac-mini-2.local:27625/ " + f.peerToken}; !slices.Equal(f.probed, want) {
		t.Errorf("確かめた相手 = %v", f.probed)
	}
	entries := f.roster(t)
	if len(entries) != 1 || entries[0].ID != "mac-mini-2" || entries[0].URL != "http://mac-mini-2.local:27625/" || !entries[0].LastSeen.Equal(joinNow) {
		t.Errorf("名簿 = %+v", entries)
	}
	if m, _ := machine.Load(f.layout.MachineFile); m.LANPort != 27700 {
		t.Errorf("ポート = %d", m.LANPort)
	}
	checkAll(t, "stdout", out, "http://mac-mini-2.local:27625/ に、リンクのトークンで入れるかを確かめる",
		"仲間のものに置き換えました", "仲間 mac-mini-2 (http://mac-mini-2.local:27625/) に入ります",
		"http://mac-mini-1.local:27700/login#"+f.peerToken, "仲間 (1 台): mac-mini-2")
	if strings.Contains(out, own) {
		t.Errorf("前のトークンを表示した:\n%s", out)
	}
	want := [][]string{
		{"_pochi", "/usr/local/bin/pochi", "lan", "on", "--join", "-", "--port", "27700"},
		{"_pochi", "/usr/local/bin/pochi", "lan", "link"},
	}
	if fmt.Sprint(f.ranAs) != fmt.Sprint(want) {
		t.Errorf("隠しユーザーとして起こしたコマンド = %v", f.ranAs)
	}
	if got := f.cmd.mutations(); !slices.Equal(got, []string{lanRestartLine}) {
		t.Errorf("root として行った操作 = %v", got)
	}

	// renew は仲間から外れる (名簿を消す)
	code, out, _ = f.run("renew")
	if code != exitOK || !strings.Contains(out, "仲間から外れました") || len(f.roster(t)) != 0 {
		t.Errorf("renew = %d、名簿 %v\n%s", code, f.roster(t), out)
	}
	if code, out, _ := f.run("link"); code != exitOK || strings.Contains(out, "仲間 (") {
		t.Errorf("外れたあとの link = %d\n%s", code, out)
	}
	// off も名簿を消す
	if code, _, _ := f.run("on", "--join", f.link()); code != exitOK || len(f.roster(t)) != 1 {
		t.Fatal("入り直せない")
	}
	if code, _, _ := f.run("off"); code != exitOK || len(f.roster(t)) != 0 {
		t.Errorf("off のあとの名簿 = %v", f.roster(t))
	}
}

// `--join -` は、リンクを標準入力から読む (sudo の引数に載せない)。
func TestLANJoinFromStdin(t *testing.T) {
	f := newJoinFixture(t)
	f.deps.stdin = strings.NewReader(f.link() + "\n")
	code, _, errOut := f.run("on", "--join", "-")
	if code != exitOK || f.token(t) != f.peerToken || len(f.roster(t)) != 1 {
		t.Fatalf("on --join - = %d (%s)", code, errOut)
	}
	check(t, "stderr", errOut, "仲間のリンクを貼ってください: ")
	f.deps.stdin = strings.NewReader("")
	if code, _, errOut := f.run("on", "--join", "-"); code != exitError || !strings.Contains(errOut, "仲間のリンクを読めません") {
		t.Errorf("空の標準入力 = %d %q", code, errOut)
	}
}

// 確かめられなければ、トークンも名簿もマシン側の設定も変えず、エージェントも起こし直さない。誤りにトークンを写さない。
func TestLANJoinChangesNothingWhenProbeFails(t *testing.T) {
	for name, tt := range map[string]struct {
		id   string
		err  error
		want string
	}{
		"トークンが違う": {err: peers.ErrRejected, want: "リンクのトークンが違います"},
		"つながらない":  {err: errors.New("connection refused"), want: "入れるかを確かめられません"},
		"自分のリンク":  {id: "mac-mini-1", want: "この Mac 自身のリンクです"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newJoinFixture(t)
			f.probeID, f.probeErr = tt.id, tt.err
			before := f.machineFile(t)
			code, out, errOut := f.run("on", "--join", f.link())
			if code != exitError || !strings.Contains(errOut, tt.want) {
				t.Errorf("on --join = %d %q", code, errOut)
			}
			if strings.Contains(out+errOut, f.peerToken) {
				t.Errorf("トークンを表示した:\n%s%s", out, errOut)
			}
			if _, err := lantoken.Load(lanTokenPath(f.layout)); !errors.Is(err, lantoken.ErrNotFound) {
				t.Errorf("トークンを書いた: %v", err)
			}
			if len(f.roster(t)) != 0 || f.machineFile(t) != before || len(f.cmd.mutations()) != 0 {
				t.Errorf("何かを変えた: 名簿 %v・操作 %v", f.roster(t), f.cmd.mutations())
			}
		})
	}
}

// 形の違うリンクは、何もせずに断る。誤りにリンク (トークン) を写さない。
func TestLANJoinRejectsBadLinks(t *testing.T) {
	f := newJoinFixture(t)
	token := lantoken.New()
	for _, link := range []string{
		"https://mac-mini-2.local:27625/login#" + token,
		"http://mac-mini-2.local:27625/login",
		"http://mac-mini-2.local:27625/login#himitsu",
		"http://mac-mini-2.local/login#" + token,
		"http://mac-mini-2.local:27625/v1/state#" + token,
		"http://mac-mini-2.local:27625/login?x=" + token + "#" + token,
		"mac-mini-2.local:27625#" + token,
		"http://user@mac-mini-2.local:27625/login#" + token,
	} {
		code, out, errOut := f.run("on", "--join", link)
		if code != exitUsage || len(f.ranAs) != 0 || len(f.probed) != 0 {
			t.Errorf("%q = %d %q", link, code, errOut)
		}
		if strings.Contains(out+errOut, token) || strings.Contains(out+errOut, "himitsu") {
			t.Errorf("%q: 誤りにリンクを写した: %s", link, errOut)
		}
	}
	// 小文字で写しても読める (開くページも大文字にそろえる)
	if code, _, errOut := f.run("on", "--join", "http://mac-mini-2.local:27625/#"+strings.ToLower(f.peerToken)); code != exitOK || f.token(t) != f.peerToken {
		t.Errorf("小文字のトークン = %d %q", code, errOut)
	}
}

// --dry-run と sudo なしは、行う操作を見せるだけ (仲間にもつながない)。
func TestLANJoinShowsPlanOnly(t *testing.T) {
	for name, prepare := range map[string]func(*joinFixture) []string{
		"sudo なし":   func(f *joinFixture) []string { f.deps.euid = 501; return nil },
		"--dry-run": func(*joinFixture) []string { return []string{"--dry-run"} },
	} {
		t.Run(name, func(t *testing.T) {
			f := newJoinFixture(t)
			code, out, _ := f.run(append([]string{"on", "--join", f.link()}, prepare(f)...)...)
			if code == exitUsage || len(f.probed) != 0 || len(f.ranAs) != 0 || len(f.roster(t)) != 0 {
				t.Errorf("表示だけのはずが、何かをした: %d %v %v", code, f.probed, f.ranAs)
			}
			checkAll(t, "stdout", out, "http://mac-mini-2.local:27625/ に、リンクのトークンで入れるかを確かめる", lanPeersPath(f.layout))
			if strings.Contains(out, f.peerToken) {
				t.Errorf("計画にトークンを出した:\n%s", out)
			}
		})
	}
}
