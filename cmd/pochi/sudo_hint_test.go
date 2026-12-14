package main

import (
	"strings"
	"testing"
)

const (
	hintRetry   = "この Mac で sudo を使えるアカウントなら: "
	hintAskAdm  = "sudo を使えないアカウントなら: この Mac の管理者に、pochi の導入を依頼してください"
	hintNotAdm  = "は、この Mac の管理者グループ (admin) に入っていません"
	hintNothing = "管理者権限が要るので何も実行していません"
)

func adminIs(account string, m adminMembership) adminCheck {
	return func() (string, adminMembership) { return account, m }
}

// checkNeedRoot は、sudo を付け直す道と管理者に頼む道の両方を示し、管理者グループに入っていないと分かったときだけそれを伝えることを確かめる。
func checkNeedRoot(t *testing.T, stderr string, notAdmin bool) {
	t.Helper()
	for _, want := range []string{hintNothing, hintRetry, "sudo を付けて実行し直してください", hintAskAdm} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr に %q が無い:\n%s", want, stderr)
		}
	}
	if got := strings.Contains(stderr, hintNotAdm); got != notAdmin {
		t.Errorf("管理者グループに入っていない旨 = %v, want %v:\n%s", got, notAdmin, stderr)
	}
}

func TestPrintNeedRoot(t *testing.T) {
	for _, tc := range []struct {
		name     string
		admin    adminCheck
		notAdmin bool
		account  string
	}{
		{"分からない", nil, false, ""},
		{"管理者", adminIs("alice", adminMember), false, ""},
		{"管理者でない", adminIs("bob", adminNotMember), true, "このアカウント (bob)"},
		{"管理者でなく名前が分からない", adminIs("", adminNotMember), true, "このアカウント" + hintNotAdm},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var b strings.Builder
			printNeedRoot(&b, "pochi setup", "上の内容", tc.admin)
			checkNeedRoot(t, b.String(), tc.notAdmin)
			if !strings.HasPrefix(b.String(), "\npochi setup: "+hintNothing) {
				t.Errorf("頭が違う:\n%s", b.String())
			}
			if tc.account != "" && !strings.Contains(b.String(), tc.account) {
				t.Errorf("%q が無い:\n%s", tc.account, b.String())
			}
		})
	}
}

// sudo を付けずに打った pochi setup (計画を見せる経路と、版を変える経路) と pochi install が、同じ案内を出す (#178)。
func TestNeedRootHintFromCommands(t *testing.T) {
	for _, notAdmin := range []bool{false, true} {
		admin := adminIs("alice", adminMember)
		if notAdmin {
			admin = adminIs("bob", adminNotMember)
		}

		f := newSetupFixture()
		f.deps.euid = 501
		f.deps.admin = admin
		code, _, stderr := f.setup("--org", "mylab")
		if code != exitError {
			t.Errorf("setup: 終了コード = %d", code)
		}
		checkNeedRoot(t, stderr, notAdmin)

		ff := newFetchFixture("0.3.0")
		ff.deps.euid = 501
		ff.deps.admin = admin
		code, _, stderr = ff.setup()
		if code != exitError {
			t.Errorf("setup (版を変える): 終了コード = %d", code)
		}
		checkNeedRoot(t, stderr, notAdmin)

		fi := newInstallFixture(t)
		fi.deps.euid = 501
		fi.deps.admin = admin
		code, _, stderr = fi.install()
		if code != exitError {
			t.Errorf("install: 終了コード = %d", code)
		}
		checkNeedRoot(t, stderr, notAdmin)
		if got := fi.cmd.mutations(); len(got) != 0 {
			t.Errorf("install: 実行した: %q", got)
		}
	}
}
