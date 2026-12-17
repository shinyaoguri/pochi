package peers

import (
	"errors"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestSaveAndLoad(t *testing.T) {
	file := filepath.Join(t.TempDir(), FileName)
	if entries, err := Load(file); err != nil || entries != nil {
		t.Fatalf("無いファイル = %v, %v", entries, err)
	}
	want := []Entry{
		{ID: "mac-mini-3", URL: "http://192.0.2.13:27625/"},
		{ID: "mac-mini-2", URL: "http://mac-mini-2.local:27625/", LastSeen: t0},
	}
	if err := Save(file, want); err != nil {
		t.Fatal(err)
	}
	got, err := Load(file)
	slices.Reverse(want) // マシン ID の順に書く
	if err != nil || !slices.EqualFunc(got, want, func(a, b Entry) bool { return a.ID == b.ID && a.URL == b.URL && a.LastSeen.Equal(b.LastSeen) }) {
		t.Errorf("読み直した名簿 = %+v (%v)", got, err)
	}
	data, _ := os.ReadFile(file)
	if strings.Contains(string(data), "0001-01-01") || strings.Contains(string(data), "token") {
		t.Errorf("名簿に余計なものを書いた: %s", data)
	}
	if err := Save(file, nil); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(file); string(data) != "{\n  \"peers\": []\n}\n" {
		t.Errorf("空の名簿 = %q", data)
	}
	if err := Remove(file); err != nil {
		t.Fatal(err)
	}
	if err := Remove(file); err != nil {
		t.Errorf("無いファイルを消す = %v", err)
	}
}

// 形の正しくない行は飛ばし、ほかの人が書けるファイルとリンクは読まない。
func TestLoadRejectsUntrustedFiles(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, FileName)
	if err := os.WriteFile(file, []byte(`{"peers":[
		{"id":"mac-mini-2","url":"http://192.0.2.12:27625"},
		{"id":"Mac Mini","url":"http://192.0.2.13:27625/"},
		{"id":"mac-mini-4","url":"https://192.0.2.14:27625/"},
		{"id":"mac-mini-5","url":"http://user@192.0.2.15:27625/"}
	]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	entries, err := Load(file)
	if err != nil || len(entries) != 1 || entries[0].URL != "http://192.0.2.12:27625/" {
		t.Errorf("読んだ名簿 = %+v (%v)", entries, err)
	}
	if err := os.Chmod(file, 0o620); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(file); err == nil || !strings.Contains(err.Error(), "0620") {
		t.Errorf("グループが書けるファイル = %v", err)
	}
	link := filepath.Join(dir, "link.json")
	if err := os.Symlink(file, link); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(link); err == nil {
		t.Error("リンクを読んだ")
	}
	if err := os.WriteFile(file, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(file); err == nil {
		t.Error("壊れたファイルを読んだ")
	}
}

func TestNormalizeURL(t *testing.T) {
	for raw, want := range map[string]string{
		"http://192.0.2.12:27625":        "http://192.0.2.12:27625/",
		"http://Mac-Mini-2.local:27625/": "http://mac-mini-2.local:27625/",
		"http://[2001:db8::2]:27625/":    "http://[2001:db8::2]:27625/",
		"http://[fe80::2%25en0]:27625/":  "http://[fe80::2%25en0]:27625/",
		"http://192.0.2.12":              "",
		"http://192.0.2.12:27625/login":  "",
		"http://192.0.2.12:27625/?x=1":   "",
		"http://192.0.2.12:27625/#TOKEN": "",
		"https://192.0.2.12:27625/":      "",
		"http://u:p@192.0.2.12:27625/":   "",
		"ftp://192.0.2.12:27625/":        "",
		"192.0.2.12:27625":               "",
		"":                               "",
	} {
		got, err := NormalizeURL(raw)
		if want == "" {
			if err == nil {
				t.Errorf("NormalizeURL(%q) = %q、誤りにならない", raw, got)
			}
			continue
		}
		if err != nil || got != want {
			t.Errorf("NormalizeURL(%q) = %q, %v、want %q", raw, got, err, want)
		}
	}
}

// 名乗りの接続元のアドレスから、仲間の場所を作る。
func TestAnnounceURL(t *testing.T) {
	tm := newTestManager(t, "")
	tm.t.retryMin, tm.t.retryMax = time.Hour, time.Hour
	tm.run()
	tm.Announce("mac-mini-2", netip.MustParseAddrPort("[::ffff:192.0.2.12]:27625"))
	tm.Announce("mac-mini-3", netip.MustParseAddrPort("[fe80::2%en0]:27626"))
	tm.Manager.mu.Lock()
	defer tm.Manager.mu.Unlock()
	var urls []string
	for key := range tm.tried {
		urls = append(urls, key)
	}
	slices.Sort(urls)
	if want := []string{"mac-mini-2 http://192.0.2.12:27625/", "mac-mini-3 http://[fe80::2%25en0]:27626/"}; !slices.Equal(urls, want) {
		t.Errorf("確かめた場所 = %q、want %q", urls, want)
	}
}

func TestReadEvents(t *testing.T) {
	input := ": keep-alive\n\nevent: snapshot\ndata: {\"a\":1}\n\ndata: x\ndata: y\n\nevent: empty\ndata:\n\nevent: nodata\n\n"
	var got []string
	alive := 0
	err := readEvents(strings.NewReader(input), func() { alive++ }, func(event string, data []byte) error {
		got = append(got, event+"="+string(data))
		return nil
	})
	if !errors.Is(err, io.EOF) {
		t.Errorf("読み終えたとき = %v", err)
	}
	if want := []string{`snapshot={"a":1}`, "message=x\ny", "empty="}; !slices.Equal(got, want) {
		t.Errorf("イベント = %q、want %q", got, want)
	}
	if alive != strings.Count(input, "\n") {
		t.Errorf("alive = %d 回", alive)
	}
	stop := errors.New("stop")
	if err := readEvents(strings.NewReader(input), func() {}, func(string, []byte) error { return stop }); !errors.Is(err, stop) {
		t.Errorf("dispatch の誤り = %v", err)
	}
}
