package service

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 既定の置き場は、どれもデータの根の下にあり、hook のスクリプトと受け口はランナーの置き場の外にある。
func TestDefaultLayoutPaths(t *testing.T) {
	l := DefaultLayout()
	for name, path := range map[string]string{
		"HomeDir": l.HomeDir, "RunnersDir": l.RunnersDir, "SecretsDir": l.SecretsDir, "ConfigDir": l.ConfigDir,
		"HooksDir": l.HooksDir, "HookInboxDir": l.HookInboxDir, "MachineFile": l.MachineFile,
	} {
		if rel, err := filepath.Rel(l.DataDir, path); err != nil || rel == "." || strings.HasPrefix(rel, "..") {
			t.Errorf("%s (%s) がデータの根 %s の下に無い", name, path, l.DataDir)
		}
	}
	// actions/runner の文書が、hook のスクリプトをランナーのディレクトリの中に置かないよう求めている
	for name, path := range map[string]string{"HooksDir": l.HooksDir, "HookInboxDir": l.HookInboxDir} {
		if rel, err := filepath.Rel(l.RunnersDir, path); err != nil || !strings.HasPrefix(rel, "..") {
			t.Errorf("%s (%s) がランナーの置き場 %s の中にある", name, path, l.RunnersDir)
		}
	}
	// 値を固定する (エージェントの既定・ADR 0017・0025 と合わせる)
	if l.HooksDir != "/var/pochi/hooks" || l.HookInboxDir != "/var/pochi/hooks/inbox" || l.MachineFile != "/var/pochi/machine.json" ||
		l.ConfigDir != "/var/pochi/config" {
		t.Errorf("既定の置き場が変わった: %+v", l)
	}
	// 秘密情報の置き場に、秘密でないものを混ぜない
	if strings.HasPrefix(l.MachineFile, l.SecretsDir) {
		t.Errorf("マシン側の設定が秘密情報の置き場にある: %s", l.MachineFile)
	}
}

// 用意した置き場は、Placement.Check を通る。緩い権限・別の所有者・別の種類は通らない。
func TestPlacementCheck(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "secrets")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	p := Placement{Path: dir, Owner: "_pochi", Group: "_pochirunner", Mode: fs.ModeDir | 0o700}
	gid := os.Getgid()
	if info, err := os.Lstat(dir); err == nil {
		gid, _ = ownerGID(info) // 作ったディレクトリのグループは、親のものを継ぐ
	}
	for _, tt := range []struct {
		name     string
		mode     fs.FileMode
		uid, gid int
		want     string // 空なら通る
	}{
		{"想定どおり", 0o700, os.Getuid(), gid, ""},
		{"想定より厳しい", 0o500, os.Getuid(), gid, ""},
		{"ほかの人が入れる", 0o701, os.Getuid(), gid, "0701"},
		{"所有者が違う", 0o700, os.Getuid() + 1, gid, "所有者が _pochi でない"},
		{"グループが違う", 0o700, os.Getuid(), gid + 1, "グループが _pochirunner でない"},
	} {
		if err := os.Chmod(dir, tt.mode); err != nil {
			t.Fatal(err)
		}
		info, err := os.Lstat(dir)
		if err != nil {
			t.Fatal(err)
		}
		err = p.Check(info, tt.uid, tt.gid)
		if tt.want == "" && err != nil || tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)) {
			t.Errorf("%s: Check = %v, want %q", tt.name, err, tt.want)
		}
	}

	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Check(info, os.Getuid(), gid); err == nil {
		t.Error("ディレクトリのはずの場所にあるファイルを通した")
	}
}

// actions/runner は、ランナーのディレクトリから / までの各ディレクトリを一覧できることを求める
// (IOUtil.ValidateExecutePermission。config.sh・起動時・ジョブごとに確かめる)。pochi が作るディレクトリのうち、
// ランナーの置き場とその親は、ランナーのユーザーが (所有者かグループとして) 読めて通り抜けられる。ほかの人には一覧させない (#94)。
func TestRunnerUserCanListRunnersAncestors(t *testing.T) {
	l := DefaultLayout()
	checked := 0
	for _, p := range l.Dirs() {
		rel, err := filepath.Rel(p.Path, l.RunnersDir)
		if err != nil || strings.HasPrefix(rel, "..") {
			continue
		}
		checked++
		perm := p.Mode.Perm()
		var bits fs.FileMode
		switch {
		case p.Owner == l.RunnerUser:
			bits = perm >> 6 & 0o7
		case p.Group == l.RunnerGroup:
			bits = perm >> 3 & 0o7
		default:
			bits = perm & 0o7
		}
		if bits&0o5 != 0o5 {
			t.Errorf("%s (%s:%s %04o) を %s が一覧できない", p.Path, p.Owner, p.Group, perm, l.RunnerUser)
		}
		if perm&0o4 != 0 {
			t.Errorf("%s (%04o) をほかの人が一覧できる", p.Path, perm)
		}
	}
	// データの根とランナーの置き場の 2 つ
	if checked != 2 {
		t.Errorf("確かめたディレクトリが %d 個 (データの根とランナーの置き場の 2 つのはず)", checked)
	}
}

// ログファイルの持ち主は、launchd がログを開くユーザー (LaunchDaemon の UserName) と一致させる。
// PlanInstall はジョブの UserName で作り、doctor は LogPlacement で確かめるので、食い違うと警告が消えない。
func TestLogPlacementMatchesJobUser(t *testing.T) {
	l := DefaultLayout()
	runner, err := l.RunnerJob("mac-1-1", l.RunnerDir("mac-1-1"))
	if err != nil {
		t.Fatal(err)
	}
	for _, job := range []Job{l.AgentJob("/usr/local/bin/pochi"), runner} {
		p := l.LogPlacement(job.Label)
		if p.Path != job.LogPath || p.Owner != job.UserName || p.Group != job.GroupName {
			t.Errorf("%s: LogPlacement = %s %s:%s, want %s %s:%s", job.Label, p.Path, p.Owner, p.Group, job.LogPath, job.UserName, job.GroupName)
		}
		if !p.Mode.IsRegular() || p.Mode.Perm() != 0o644 {
			t.Errorf("%s: mode = %v, want 通常のファイルの 0644", job.Label, p.Mode)
		}
	}
}

// ランナーのジョブには、HOME と同じ値の CFFIXED_USER_HOME を渡す。macOS の NSHomeDirectory() (と、それを使う JDK の user.home)
// は HOME を見ず、無いとアカウントのホーム (RunnerHomeDir) を返す。そこはランナーをまたいで共有され、片付けられない (#240)。
func TestRunnerJobFixesCFUserHome(t *testing.T) {
	l := DefaultLayout()
	job, err := l.RunnerJob("mac-1-1", l.RunnerDir("mac-1-1"))
	if err != nil {
		t.Fatal(err)
	}
	home := l.JobArea("mac-1-1").Home
	if got := job.Environment["HOME"]; got != home {
		t.Fatalf("HOME = %q, want %q", got, home)
	}
	if got, ok := job.Environment["CFFIXED_USER_HOME"]; !ok || got != home {
		t.Errorf("CFFIXED_USER_HOME = %q (ある: %v), want HOME と同じ %q", got, ok, home)
	}
	// エージェントの HOME はアカウントのホームそのものなので、渡さない
	if v, ok := l.AgentJob("/usr/local/bin/pochi").Environment["CFFIXED_USER_HOME"]; ok {
		t.Errorf("エージェントに CFFIXED_USER_HOME = %q を渡している", v)
	}
}
