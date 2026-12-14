package runner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/shinyaoguri/pochi/internal/envprobe"
	"github.com/shinyaoguri/pochi/internal/jobhook"
	"github.com/shinyaoguri/pochi/internal/runnerenv"
)

// fakeSwitcher は、ランナーのユーザーに切り替える代わりに、同じ置き場の別の Manager (子) で `pochi runner-user` の本体を動かす。
// 渡された argv と標準入力を記録する。
type fakeSwitcher struct {
	t     *testing.T
	child *Manager
	args  [][]string
	stdin [][]byte
	// out が空でなければ、add の出力をこれに差し替える。fail が nil でなければ、何もせずに返す。
	out  string
	fail error
}

func (s *fakeSwitcher) Run(ctx context.Context, args []string, stdin []byte) ([]byte, error) {
	s.args = append(s.args, args)
	s.stdin = append(s.stdin, stdin)
	if s.fail != nil {
		return nil, s.fail
	}
	if len(args) < 2 || args[0] != "runner-user" {
		s.t.Fatalf("runner-user でない: %q", args)
	}
	switch args[1] {
	case SwitchAdd:
		req, err := ReadAddRequest(bytes.NewReader(stdin))
		if err != nil {
			return nil, err
		}
		inst, err := s.child.AddLocal(ctx, req.Spec(), req.Token, req.Tools)
		if err != nil {
			return nil, err
		}
		if s.out != "" {
			return []byte(s.out), nil
		}
		return []byte(inst.Name + "\n"), nil
	case SwitchRemove:
		token, err := ReadToken(bytes.NewReader(stdin))
		if err != nil {
			return nil, err
		}
		return nil, s.child.RemoveLocal(ctx, args[2], true, func(context.Context) (string, error) { return token, nil })
	case SwitchForget:
		return nil, s.child.RemoveLocal(ctx, args[2], false, nil)
	}
	s.t.Fatalf("知らない操作: %q", args)
	return nil, nil
}

// newSwitchManager は、ランナーの操作を fakeSwitcher 越しに行う Manager を返す。親はコマンドを実行しない (Cmd を持たない)。
func newSwitchManager(t *testing.T) (*Manager, *fakeSwitcher, *fakeCommander, *fakeGitHub) {
	t.Helper()
	child, gh, cmd := newTestManager(t)
	parent := *child
	parent.Cmd = nil
	sw := &fakeSwitcher{t: t, child: child}
	parent.AsRunner = sw
	return &parent, sw, cmd, gh
}

// 登録トークンは親が取り、標準入力で渡す。argv には載せない。
func TestAddSwitchesToRunnerUser(t *testing.T) {
	m, sw, cmd, gh := newSwitchManager(t)
	inst := mustAdd(t, m, testSpec())

	if len(sw.args) != 1 || !slices.Equal(sw.args[0], []string{"runner-user", "add"}) {
		t.Fatalf("切り替えの argv = %q", sw.args)
	}
	req, err := ReadAddRequest(bytes.NewReader(sw.stdin[0]))
	if err != nil {
		t.Fatal(err)
	}
	want := AddRequest{MachineID: "mac-mini-1", Scope: "org:mylab", Group: "lab-default", Labels: []string{"macos", "gpu"}, Token: testRegToken}
	if fmt.Sprint(req) != fmt.Sprint(want) {
		t.Errorf("標準入力の指定 = %+v\nwant          %+v", req, want)
	}
	if n := gh.hit(regTokenPath); n != 1 {
		t.Errorf("registration-token の取得が %d 回", n)
	}
	// 返した名前から、印を読み直す
	if inst.Name != "mac-mini-1-1" || !inst.Registered || inst.Scope != "org:mylab" {
		t.Errorf("Add = %+v", inst)
	}
	// config.sh は子 (ランナーのユーザー) が実行する
	if len(cmd.calls) != 1 || !slices.Contains(cmd.calls[0].Argv, testRegToken) {
		t.Errorf("子の config.sh の実行 = %+v", cmd.calls)
	}
	// hook のスクリプトは親 (エージェントのユーザー) が置く
	if _, err := os.Stat(jobhook.ScriptPaths(m.Layout.HooksDir).Started); err != nil {
		t.Errorf("hook のスクリプトが置かれていない: %v", err)
	}
}

// 切り替えた先が、ランナー名でないものを返したら、それを読みに行かない。
func TestAddSwitchRejectsBadName(t *testing.T) {
	for _, out := range []string{"../../secrets\n", "\n", "mac-mini-1-1 extra\n"} {
		m, sw, _, _ := newSwitchManager(t)
		sw.out = out
		_, err := m.Add(context.Background(), testSpec())
		mustContain(t, err, "ランナー名でない")
	}
}

func TestAddSwitchFailure(t *testing.T) {
	m, sw, _, _ := newSwitchManager(t)
	sw.fail = errors.New("sudo: a password is required")
	_, err := m.Add(context.Background(), testSpec())
	mustContain(t, err, "ランナーのユーザーとして導入できない", "password")
}

// 登録の解除は削除トークンを標準入力で渡す remove、解除しないときと作りかけは forget。
func TestRemoveSwitchesToRunnerUser(t *testing.T) {
	m, sw, cmd, gh := newSwitchManager(t)
	inst := mustAdd(t, m, testSpec())
	other := mustAdd(t, m, testSpec())
	sw.args, sw.stdin, cmd.calls = nil, nil, nil

	if err := m.Remove(context.Background(), inst.Name); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if len(sw.args) != 1 || !slices.Equal(sw.args[0], []string{"runner-user", "remove", inst.Name}) {
		t.Fatalf("切り替えの argv = %q", sw.args)
	}
	if string(sw.stdin[0]) != testRemoveToken+"\n" {
		t.Errorf("標準入力 = %q", sw.stdin[0])
	}
	if n := gh.hit(removeTokenPath); n != 1 {
		t.Errorf("remove-token の取得が %d 回", n)
	}
	if len(cmd.calls) != 1 || !slices.Contains(cmd.calls[0].Argv, testRemoveToken) {
		t.Errorf("子の config.sh remove の実行 = %+v", cmd.calls)
	}
	mustNotExist(t, inst.Dir)

	// 解除しない
	sw.args, sw.stdin = nil, nil
	before := gh.hit(removeTokenPath)
	if err := m.Forget(other.Name); err != nil {
		t.Fatalf("Forget: %v", err)
	}
	if len(sw.args) != 1 || !slices.Equal(sw.args[0], []string{"runner-user", "forget", other.Name}) || len(sw.stdin[0]) != 0 {
		t.Errorf("切り替えの argv = %q、標準入力 = %q", sw.args, sw.stdin)
	}
	if gh.hit(removeTokenPath) != before {
		t.Error("解除しないのに削除トークンを取った")
	}
	mustNotExist(t, other.Dir)
}

// 登録の済んでいない作りかけは、Remove でも削除トークンを取らずに forget で消す。
func TestRemoveSwitchUnregisteredLeftover(t *testing.T) {
	m, sw, _, gh := newSwitchManager(t)
	inst := Instance{Name: "mac-mini-1-1", MachineID: "mac-mini-1", Scope: "org:mylab", Group: "Default",
		Dir: filepath.Join(m.Layout.RunnersDir, "mac-mini-1-1")}
	if err := os.Mkdir(inst.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := m.provision(inst); err != nil {
		t.Fatal(err)
	}
	sw.args = nil
	if err := m.Remove(context.Background(), inst.Name); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if len(sw.args) != 1 || sw.args[0][1] != SwitchForget {
		t.Errorf("切り替えの argv = %q", sw.args)
	}
	if gh.hit(removeTokenPath) != 0 {
		t.Error("作りかけなのに削除トークンを取った")
	}
}

func TestReadAddRequest(t *testing.T) {
	good := `{"machine_id":"mac-mini-1","scope":"org:mylab","group":"g","labels":["a"],"token":"T"}`
	req, err := ReadAddRequest(strings.NewReader(good))
	if err != nil || req.Token != "T" || req.Spec().Scope != "org:mylab" {
		t.Errorf("ReadAddRequest = %+v, %v", req, err)
	}
	for name, in := range map[string]string{
		"トークンが無い":   `{"machine_id":"mac-mini-1","scope":"org:mylab"}`,
		"知らない項目":    `{"machine_id":"mac-mini-1","scope":"org:mylab","token":"T","dir":"/etc"}`,
		"JSON でない":  `token`,
		"空":         ``,
		"大きすぎて読めない": `{"token":"` + strings.Repeat("x", 70<<10) + `"}`,
	} {
		if _, err := ReadAddRequest(strings.NewReader(in)); err == nil {
			t.Errorf("%s: 受け付けた", name)
		}
	}
}

func TestReadToken(t *testing.T) {
	for in, want := range map[string]string{"T\n": "T", "T": "T", " T \nrest\n": "T"} {
		if got, err := ReadToken(strings.NewReader(in)); err != nil || got != want {
			t.Errorf("ReadToken(%q) = %q, %v", in, got, err)
		}
	}
	for _, in := range []string{"", "\n", "  \n"} {
		if _, err := ReadToken(strings.NewReader(in)); err == nil {
			t.Errorf("ReadToken(%q): 受け付けた", in)
		}
	}
}

// 選んだ道具は、標準入力の指定でランナーのユーザーの側へ渡す (確かめる項目に入る)。
func TestAddSwitchPassesTools(t *testing.T) {
	m, sw, _, _ := newSwitchManager(t)
	m.Tools = []string{"ffmpeg"}
	var got []string
	sw.child.Probe = func(ctx context.Context, env envprobe.Env, items []runnerenv.Item) envprobe.Result {
		for _, it := range items {
			got = append(got, string(it.ID))
		}
		return okProbe(ctx, env, items)
	}
	mustAdd(t, m, testSpec())
	if !slices.Contains(got, "ffmpeg") {
		t.Errorf("確かめる項目に選んだ道具が無い: %v", got)
	}
	if !strings.Contains(string(sw.stdin[0]), `"tools":["ffmpeg"]`) {
		t.Errorf("標準入力 = %s", sw.stdin[0])
	}
}
