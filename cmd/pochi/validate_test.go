package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/shinyaoguri/pochi/internal/config"
)

// writeConfig は一時ディレクトリに設定リポジトリを作り、その場所を返す。
func writeConfig(t *testing.T, pochiYAML string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "pochi.yaml"), []byte(pochiYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// writeDisplay は、設定リポジトリ dir の display/ にファイルを置く。
func writeDisplay(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, data := range files {
		path := filepath.Join(dir, "display", filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

const validConfig = `version: 1
id: mac-mini-1
github:
  app_id: 123456
runners:
  - scope: org:mylab
    count: 2
`

func TestValidateOK(t *testing.T) {
	dir := writeConfig(t, validConfig)
	var stdout, stderr bytes.Buffer
	if code := run([]string{"validate", dir}, &stdout, &stderr); code != exitOK {
		t.Fatalf("終了コード = %d, want %d (stderr: %s)", code, exitOK, stderr.String())
	}
	check(t, "stdout", stdout.String(), filepath.Join(dir, "pochi.yaml")+": 問題は見つかりませんでした")
	check(t, "stderr", stderr.String(), "")
}

// 引数を省くと、カレントディレクトリを検査する。
func TestValidateDefaultsToCurrentDir(t *testing.T) {
	t.Chdir(writeConfig(t, validConfig))
	var stdout, stderr bytes.Buffer
	if code := run([]string{"validate"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("終了コード = %d, want %d (stderr: %s)", code, exitOK, stderr.String())
	}
	check(t, "stdout", stdout.String(), "pochi.yaml: 問題は見つかりませんでした")
}

// 問題は 1 行に 1 件ずつ、どのファイルのどこかが分かる形で列挙し、0 以外で終わる。
func TestValidateListsProblems(t *testing.T) {
	// 秘密情報らしき文字列は、リポジトリに置かないようここで組み立てる (明らかなダミー)
	token := "ghp" + "_" + strings.Repeat("0", 36)
	dir := writeConfig(t, strings.Replace(validConfig, "org:mylab", "repo:mylab/app", 1)+"# "+token+"\n")
	pem := strings.Repeat("-", 5) + "BEGIN PRIVATE KEY" + strings.Repeat("-", 5)
	writeDisplay(t, dir, map[string]string{
		"key.txt":      "\n" + pem + "\n",
		"display.json": "{\n  \"version\": 2\n}\n",
	})

	var stdout, stderr bytes.Buffer
	if code := run([]string{"validate", dir}, &stdout, &stderr); code != exitError {
		t.Fatalf("終了コード = %d, want %d", code, exitError)
	}
	check(t, "stdout", stdout.String(), "")
	got := stderr.String()
	for _, want := range []string{
		filepath.Join(dir, "pochi.yaml") + ":6: runners[0].scope: ",
		filepath.Join(dir, "pochi.yaml") + ":8: 秘密情報らしき文字列",
		filepath.Join(dir, "display", "key.txt") + ":2: 秘密情報らしき文字列",
		// pochi.yaml に問題があっても、パックの書式まで一度に見せる
		filepath.Join(dir, "display", "display.json") + ":2: version: ",
		"4 件の問題が見つかりました",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("stderr が %q を含まない:\n%s", want, got)
		}
	}
	if strings.Contains(got, token) {
		t.Errorf("stderr に秘密情報が写っている:\n%s", got)
	}
}

// パックの誤りは pochi validate だけが見つける。エージェントの同期が使う config.LoadDir は通り、
// ランナーの構成の反映を止めない (docs/decisions/0012・0030)。
func TestValidateChecksPacksButLoadDoesNot(t *testing.T) {
	dir := writeConfig(t, validConfig)
	writeDisplay(t, dir, map[string]string{
		"display.json":                   `{"version": 1, "character": "neko"}`,
		"characters/neko/character.json": `{"version": 1, "animations": {"idle": {"image": "../idle.png"}}}`,
	})
	if _, err := config.LoadDir(dir); err != nil {
		t.Errorf("config.LoadDir はパックの中身を見ないはず: %v", err)
	}
	var stdout, stderr bytes.Buffer
	if code := run([]string{"validate", dir}, &stdout, &stderr); code != exitError {
		t.Errorf("終了コード = %d, want %d", code, exitError)
	}
	want := filepath.Join(dir, "display", "characters", "neko", "character.json") + ":1: animations.idle.image: "
	if !strings.Contains(stderr.String(), want) {
		t.Errorf("stderr が %q を含まない:\n%s", want, stderr.String())
	}
}

// display/ に無いパックを指していても、表示側が同梱の素材で描くので失敗にはせず、お知らせを出す。
func TestValidateNotesMissingPack(t *testing.T) {
	dir := writeConfig(t, validConfig)
	writeDisplay(t, dir, map[string]string{"display.json": `{"version": 1, "character": "shiba"}`})
	var stdout, stderr bytes.Buffer
	if code := run([]string{"validate", dir}, &stdout, &stderr); code != exitOK {
		t.Fatalf("終了コード = %d, want %d (stderr: %s)", code, exitOK, stderr.String())
	}
	for _, want := range []string{
		"お知らせ: " + filepath.Join(dir, "display", "display.json") + ":1: character: display/characters/shiba は無い",
		"問題は見つかりませんでした",
	} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("stdout が %q を含まない:\n%s", want, stdout.String())
		}
	}
	check(t, "stderr", stderr.String(), "")
}

// --org を渡すと、runners[].scope がその organization を指しているかも調べる (#62)
func TestValidateOrg(t *testing.T) {
	twoRunners := validConfig + "  - scope: org:otherlab\n    count: 1\n"
	tests := []struct {
		name       string
		yaml       string
		args       []string
		wantCode   int
		wantStderr []string
	}{
		{"一致", validConfig, []string{"--org", "mylab"}, exitOK, nil},
		{"大文字と小文字は区別しない", validConfig, []string{"--org", "MyLab"}, exitOK, nil},
		{"--org が無ければ調べない", twoRunners, nil, exitOK, nil},
		{"別の organization", twoRunners, []string{"--org", "mylab"}, exitError, []string{
			"pochi.yaml:8: runners[1].scope: organization mylab を指してください", "1 件の問題",
		}},
		{"スキーマの問題が先", strings.Replace(twoRunners, "org:mylab", "repo:mylab/app", 1), []string{"--org", "mylab"}, exitError, []string{
			"runners[0].scope: ", "1 件の問題",
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := writeConfig(t, tt.yaml)
			var stdout, stderr bytes.Buffer
			args := append(append([]string{"validate"}, tt.args...), dir)
			if code := run(args, &stdout, &stderr); code != tt.wantCode {
				t.Fatalf("終了コード = %d, want %d (stderr: %s)", code, tt.wantCode, stderr.String())
			}
			for _, want := range tt.wantStderr {
				if !strings.Contains(stderr.String(), want) {
					t.Errorf("stderr が %q を含まない:\n%s", want, stderr.String())
				}
			}
			if tt.wantStderr == nil && stderr.Len() > 0 {
				t.Errorf("stderr = %q", stderr.String())
			}
		})
	}
}

func TestValidateErrors(t *testing.T) {
	empty := t.TempDir()
	tests := []struct {
		name       string
		args       []string
		wantCode   int
		wantStdout string
		wantStderr string
	}{
		{"pochi.yaml が無い", []string{"validate", empty}, exitError, "", "pochi.yaml: ファイルがありません"},
		{"ディレクトリが無い", []string{"validate", filepath.Join(empty, "nope")}, exitError, "", "pochi validate: "},
		{"引数が多い", []string{"validate", empty, empty}, exitUsage, "", "1 つだけ"},
		{"未知のフラグ", []string{"validate", "--nope"}, exitUsage, "", "nope"},
		{"ヘルプ", []string{"validate", "--help"}, exitOK, "pochi validate [--org <org>] [<dir>]", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if code := run(tt.args, &stdout, &stderr); code != tt.wantCode {
				t.Errorf("終了コード = %d, want %d (stderr: %s)", code, tt.wantCode, stderr.String())
			}
			check(t, "stdout", stdout.String(), tt.wantStdout)
			check(t, "stderr", stderr.String(), tt.wantStderr)
		})
	}
}
