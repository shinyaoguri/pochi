package service

import (
	"path/filepath"
	"strings"
	"testing"
)

// 既定の置き場は、どれもデータの根の下にあり、hook のスクリプトと受け口はランナーの置き場の外にある。
func TestDefaultLayoutPaths(t *testing.T) {
	l := DefaultLayout()
	for name, path := range map[string]string{
		"HomeDir": l.HomeDir, "RunnersDir": l.RunnersDir, "SecretsDir": l.SecretsDir,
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
	if l.HooksDir != "/var/pochi/hooks" || l.HookInboxDir != "/var/pochi/hooks/inbox" || l.MachineFile != "/var/pochi/machine.json" {
		t.Errorf("既定の置き場が変わった: %+v", l)
	}
	// 秘密情報の置き場に、秘密でないものを混ぜない
	if strings.HasPrefix(l.MachineFile, l.SecretsDir) {
		t.Errorf("マシン側の設定が秘密情報の置き場にある: %s", l.MachineFile)
	}
}
