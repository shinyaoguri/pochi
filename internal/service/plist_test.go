package service

import (
	"bytes"
	"encoding/xml"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// decodePlist は plist の最上位の辞書を、キーの順を保った「キー, 値」の列に直す。
// 値は string・bool・[]string (array)・[][2]string (入れ子の dict) のどれか。integer は文字列のまま返す。
func decodePlist(t *testing.T, data []byte) [][2]any {
	t.Helper()
	dec := xml.NewDecoder(bytes.NewReader(data))
	// DOCTYPE があっても読めるようにする
	dec.Strict = false
	var out [][2]any
	var key string
	depth := 0
	next := func() xml.Token {
		tok, err := dec.Token()
		if err != nil {
			t.Fatalf("plist を XML として読めない: %v\n%s", err, data)
		}
		return tok
	}
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatalf("plist を XML として読めない: %v\n%s", err, data)
		}
		start, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		switch start.Name.Local {
		case "plist":
		case "dict":
			depth++
			if depth == 1 {
				continue
			}
			// 入れ子の dict (EnvironmentVariables) は中身が string だけ
			var pairs [][2]string
			var k string
			for {
				inner := next()
				if end, ok := inner.(xml.EndElement); ok && end.Name.Local == "dict" {
					break
				}
				el, ok := inner.(xml.StartElement)
				if !ok {
					continue
				}
				var s string
				if err := dec.DecodeElement(&s, &el); err != nil {
					t.Fatalf("要素を読めない: %v", err)
				}
				if el.Name.Local == "key" {
					k = s
				} else {
					pairs = append(pairs, [2]string{k, s})
				}
			}
			depth--
			out = append(out, [2]any{key, pairs})
		case "key":
			var s string
			if err := dec.DecodeElement(&s, &start); err != nil {
				t.Fatalf("key を読めない: %v", err)
			}
			key = s
		case "string", "integer":
			var s string
			if err := dec.DecodeElement(&s, &start); err != nil {
				t.Fatalf("値を読めない: %v", err)
			}
			out = append(out, [2]any{key, s})
		case "true":
			out = append(out, [2]any{key, true})
		case "false":
			out = append(out, [2]any{key, false})
		case "array":
			var arr struct {
				Items []string `xml:"string"`
			}
			if err := dec.DecodeElement(&arr, &start); err != nil {
				t.Fatalf("array を読めない: %v", err)
			}
			out = append(out, [2]any{key, arr.Items})
		default:
			t.Fatalf("知らない要素 <%s>", start.Name.Local)
		}
	}
}

// want を変えると、導入済みのランナーの入れ直しが要る版になる。PR で行うことは docs/decisions/0422。
func TestRunnerJobPlist(t *testing.T) {
	l := DefaultLayout()
	job, err := l.RunnerJob("mac-01", "/var/pochi/runners/mac-01")
	if err != nil {
		t.Fatal(err)
	}
	data, err := job.Plist()
	if err != nil {
		t.Fatal(err)
	}
	want := [][2]any{
		{"Label", "io.github.shinyaoguri.pochi.runner.mac-01"},
		{"ProgramArguments", []string{"/var/pochi/runners/mac-01/run.sh"}},
		// ジョブはエージェントと別のユーザーで動かす (docs/decisions/0036)
		{"UserName", "_pochirunner"},
		{"GroupName", "_pochirunner"},
		{"WorkingDirectory", "/var/pochi/runners/mac-01"},
		// HOME と TMPDIR はランナーごとの作業領域 (docs/decisions/0040)。NSHomeDirectory() も HOME と同じ場所にする (#240)
		{"EnvironmentVariables", [][2]string{
			{"CFFIXED_USER_HOME", "/var/pochi/jobs/mac-01/home"},
			{"HOME", "/var/pochi/jobs/mac-01/home"},
			{"LOGNAME", "_pochirunner"},
			{"PATH", "/opt/homebrew/bin:/opt/homebrew/sbin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin"},
			{"RUNNER_MANUALLY_TRAP_SIG", "1"},
			{"TMPDIR", "/var/pochi/jobs/mac-01/tmp"},
			{"USER", "_pochirunner"},
		}},
		{"RunAtLoad", true},
		{"KeepAlive", true},
		{"ThrottleInterval", "30"},
		{"ProcessType", "Interactive"},
		// 0o077 の 10 進
		{"Umask", "63"},
		{"StandardOutPath", "/Library/Logs/pochi/runner.mac-01.log"},
		{"StandardErrorPath", "/Library/Logs/pochi/runner.mac-01.log"},
	}
	if got := decodePlist(t, data); !reflect.DeepEqual(got, want) {
		t.Errorf("plist の中身が違う:\n got %v\nwant %v\n%s", got, want, data)
	}
	if !bytes.HasPrefix(data, []byte(`<?xml version="1.0" encoding="UTF-8"?>`+"\n"+`<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN"`)) {
		t.Errorf("XML 宣言と DOCTYPE で始まっていない:\n%s", data)
	}
}

func TestAgentJobPlist(t *testing.T) {
	data, err := DefaultLayout().AgentJob("/opt/homebrew/bin/pochi").Plist()
	if err != nil {
		t.Fatal(err)
	}
	want := [][2]any{
		{"Label", "io.github.shinyaoguri.pochi.agent"},
		{"ProgramArguments", []string{"/opt/homebrew/bin/pochi", "agent"}},
		{"UserName", "_pochi"},
		{"GroupName", "_pochi"},
		// 補助グループ (_pochirunner) で、ランナーの印と受け口を読む
		{"InitGroups", true},
		{"WorkingDirectory", "/var/pochi/home"},
		{"EnvironmentVariables", [][2]string{
			{"HOME", "/var/pochi/home"},
			{"LOGNAME", "_pochi"},
			{"PATH", "/opt/homebrew/bin:/opt/homebrew/sbin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin"},
			{"USER", "_pochi"},
		}},
		{"RunAtLoad", true},
		{"KeepAlive", true},
		{"Umask", "63"},
		{"StandardOutPath", "/Library/Logs/pochi/agent.log"},
		{"StandardErrorPath", "/Library/Logs/pochi/agent.log"},
	}
	if got := decodePlist(t, data); !reflect.DeepEqual(got, want) {
		t.Errorf("plist の中身が違う:\n got %v\nwant %v\n%s", got, want, data)
	}
}

// 最小の定義では、任意の項目を出さない。XML の特別な文字はエスケープして、読み戻すと元に戻る。
func TestPlistMinimalAndEscaping(t *testing.T) {
	job := Job{
		Label:            "example.job",
		ProgramArguments: []string{"/bin/echo", `a<b>&"c"`, "日本語 と 空白"},
		UserName:         "_pochi",
		LogPath:          "/tmp/a&b.log",
	}
	data, err := job.Plist()
	if err != nil {
		t.Fatal(err)
	}
	want := [][2]any{
		{"Label", "example.job"},
		{"ProgramArguments", []string{"/bin/echo", `a<b>&"c"`, "日本語 と 空白"}},
		{"UserName", "_pochi"},
		{"RunAtLoad", true},
		{"KeepAlive", true},
		{"StandardOutPath", "/tmp/a&b.log"},
		{"StandardErrorPath", "/tmp/a&b.log"},
	}
	if got := decodePlist(t, data); !reflect.DeepEqual(got, want) {
		t.Errorf("plist の中身が違う:\n got %v\nwant %v\n%s", got, want, data)
	}
	if strings.Contains(string(data), "a<b>") {
		t.Errorf("エスケープされていない:\n%s", data)
	}
}

func TestPlistIsDeterministic(t *testing.T) {
	job, err := DefaultLayout().RunnerJob("a", "/var/pochi/runners/a")
	if err != nil {
		t.Fatal(err)
	}
	first, err := job.Plist()
	if err != nil {
		t.Fatal(err)
	}
	// map の順に左右されないこと
	for range 20 {
		again, err := job.Plist()
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(first, again) {
			t.Fatalf("同じ定義から違う plist ができた:\n%s\n%s", first, again)
		}
	}
}

func TestJobValidate(t *testing.T) {
	valid := func() Job {
		return Job{
			Label:            "example.job",
			ProgramArguments: []string{"/bin/echo"},
			UserName:         "_pochi",
			LogPath:          "/tmp/x.log",
		}
	}
	tests := []struct {
		name    string
		mutate  func(*Job)
		wantErr string // 空なら正しい定義
	}{
		{"最小の定義", func(*Job) {}, ""},
		{"Umask の上限", func(j *Job) { j.Umask = 0o777 }, ""},
		{"ラベルが空", func(j *Job) { j.Label = "" }, "ラベル"},
		{"ラベルにパスの区切り", func(j *Job) { j.Label = "../evil" }, "ラベル"},
		{"コマンドが空", func(j *Job) { j.ProgramArguments = nil }, "ProgramArguments が空"},
		{"コマンドが相対パス", func(j *Job) { j.ProgramArguments = []string{"run.sh"} }, "絶対パスでない"},
		{"ユーザーが空", func(j *Job) { j.UserName = "" }, "UserName が空"},
		{"root では動かさない", func(j *Job) { j.UserName = "root" }, "root では動かさない"},
		{"ログが相対パス", func(j *Job) { j.LogPath = "x.log" }, "ログの出力先"},
		{"作業ディレクトリが相対パス", func(j *Job) { j.WorkingDirectory = "work" }, "作業ディレクトリ"},
		{"間隔が負", func(j *Job) { j.ThrottleInterval = -1 }, "ThrottleInterval"},
		{"Umask が範囲外", func(j *Job) { j.Umask = 0o1000 }, "Umask"},
		{"引数に改行", func(j *Job) { j.ProgramArguments = []string{"/bin/echo", "a\nb"} }, "制御文字"},
		{"環境変数に NUL", func(j *Job) { j.Environment = map[string]string{"K": "a\x00b"} }, "制御文字"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			job := valid()
			tt.mutate(&job)
			_, err := job.Plist()
			switch {
			case tt.wantErr == "" && err != nil:
				t.Errorf("誤りになった: %v", err)
			case tt.wantErr != "" && err == nil:
				t.Errorf("誤りにならなかった")
			case tt.wantErr != "" && !strings.Contains(err.Error(), tt.wantErr):
				t.Errorf("誤り %q が %q を含まない", err, tt.wantErr)
			}
		})
	}
}

// macOS では、できた plist を plutil に通して launchd が読める形式かを確かめる。
func TestPlistLint(t *testing.T) {
	plutil, err := exec.LookPath("plutil")
	if err != nil {
		t.Skip("plutil が無い (macOS 以外)")
	}
	l := DefaultLayout()
	runner, err := l.RunnerJob("mac-01", l.RunnerDir("mac-01"))
	if err != nil {
		t.Fatal(err)
	}
	for _, job := range []Job{l.AgentJob("/opt/homebrew/bin/pochi"), runner} {
		data, err := job.Plist()
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(t.TempDir(), job.Label+".plist")
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command(plutil, "-lint", path).CombinedOutput(); err != nil {
			t.Errorf("plutil -lint が失敗: %v\n%s", err, out)
		}
	}
}
