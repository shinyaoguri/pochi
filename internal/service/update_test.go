package service

import (
	"strings"
	"testing"
)

// 更新ジョブは root で動く唯一の LaunchDaemon。kickstart されたときだけ動く (docs/decisions/0045)。
func TestUpdateJob(t *testing.T) {
	l := DefaultLayout()
	job := l.UpdateJob(testBin)
	data, err := job.Plist()
	if err != nil {
		t.Fatal(err)
	}
	plist := string(data)
	for _, want := range []string{
		"<key>Label</key>\n\t<string>io.github.shinyaoguri.pochi.update</string>",
		"<string>/usr/local/bin/pochi</string>\n\t\t<string>update</string>\n\t\t<string>run</string>\n\t</array>",
		"<key>UserName</key>\n\t<string>root</string>",
		"<key>POCHI_UPDATE_JOB</key>\n\t\t<string>1</string>",
		"<string>/Library/Logs/pochi/update.log</string>",
	} {
		if !strings.Contains(plist, want) {
			t.Errorf("plist に %q が無い:\n%s", want, plist)
		}
	}
	for _, ng := range []string{"RunAtLoad", "KeepAlive"} {
		if strings.Contains(plist, ng) {
			t.Errorf("plist に %s がある (読み込んだだけで root の更新が動く)", ng)
		}
	}
	if p := l.LogPlacement(UpdateLabel()); p.Owner != "root" || p.Group != "wheel" || p.Path != job.LogPath {
		t.Errorf("ログの置き方 = %+v", p)
	}
	for _, path := range []string{l.UpdateRequestPath(), l.UpdateResultPath(), l.UpdateLockPath()} {
		if !strings.HasPrefix(path, l.LogDir+"/") {
			t.Errorf("%s が root の所有の置き場 (%s) の外にある", path, l.LogDir)
		}
	}
	if Target(UpdateLabel()) != "update" {
		t.Errorf("Target = %q", Target(UpdateLabel()))
	}
}

// root で動かす例外は、更新ジョブの、kickstart されたときだけ動く形に限る。
func TestRootOnlyForUpdateJob(t *testing.T) {
	l := DefaultLayout()
	agent := l.AgentJob(testBin)
	agent.UserName = "root"
	if _, err := agent.Plist(); err == nil {
		t.Error("エージェントを root で動かせてしまう")
	}
	agent.OnDemand = true
	if _, err := agent.Plist(); err == nil {
		t.Error("OnDemand なら、更新ジョブでなくても root で動かせてしまう")
	}
	update := l.UpdateJob(testBin)
	update.OnDemand = false
	if _, err := update.Plist(); err == nil {
		t.Error("更新ジョブを、RunAtLoad・KeepAlive 付きの root で動かせてしまう")
	}
}
