package state

import "testing"

func TestLabQueue(t *testing.T) {
	m := New(Options{})
	if m.Snapshot().Queue != nil {
		t.Fatal("未取得")
	}
	names := []string{"mugi"}
	m.SetQueue(names)
	names[0] = "x"
	q := m.Snapshot().Queue
	if q == nil || (*q)[0] != "mugi" {
		t.Fatal("入力の共有")
	}
	(*q)[0] = "x"
	if (*m.Snapshot().Queue)[0] != "mugi" {
		t.Fatal("出力の共有")
	}
	m.SetQueue([]string{})
	if m.Snapshot().Queue == nil {
		t.Fatal("0件")
	}
	m.SetQueue(nil)
	if m.Snapshot().Queue != nil {
		t.Fatal("取得失敗")
	}
}
