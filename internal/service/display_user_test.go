package service

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func displayLayout(t *testing.T) Layout {
	t.Helper()
	l := DefaultLayout()
	dir := t.TempDir()
	l.LaunchAgentsDir = filepath.Join(dir, "LaunchAgents")
	l.DisplayApp = filepath.Join(dir, "Application Support", "pochi", "pochi.app")
	if err := os.MkdirAll(l.LaunchAgentsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	return l
}

const displayRecord = `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
<key>dsAttrTypeStandard:UniqueID</key><array><string>502</string></array>
<key>dsAttrTypeStandard:Comment</key><array><string>` + DisplayUserMarker + `</string></array>
</dict></plist>`

func TestPlanDisplayAgentRemoval(t *testing.T) {
	l := displayLayout(t)
	rec, err := ParseRecord([]byte(displayRecord))
	if err != nil {
		t.Fatal(err)
	}
	steps := PlanDisplayAgentRemoval(l, DisplayUserState{Record: rec, Agent: []byte("legacy"), Loaded: true, AppDir: true})
	var got []string
	for _, s := range steps {
		got = append(got, s.String())
	}
	want := []string{launchctlPath + " bootout gui/502/" + DisplayUserLabel(), l.DisplayAgentPath() + " を削除する",
		Quote([]string{l.DisplayAppDir()}) + " を中身ごと削除する"}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("外す操作:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	for _, s := range steps {
		if strings.Contains(s.String(), "sysadminctl") || strings.Contains(s.String(), "-delete") {
			t.Errorf("アカウントに触っている: %v", s)
		}
	}
	if steps := PlanDisplayAgentRemoval(l, DisplayUserState{}); len(steps) != 0 {
		t.Errorf("何も無いのに操作がある: %v", steps)
	}
}
