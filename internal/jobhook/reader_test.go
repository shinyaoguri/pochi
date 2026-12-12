package jobhook

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// appendInbox は hook と同じように、受け口の末尾へ書き足す。
func appendInbox(t *testing.T, path, s string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(s); err != nil {
		t.Fatal(err)
	}
}

// inboxPath は、ランナー runner の hook が追記するファイルのパスを返す。
func inboxPath(dir, runner string) string {
	return filepath.Join(dir, runner+inboxSuffix)
}

// line は repo だけを変えた開始イベントの行 (改行つき) を返す。
func line(repo string) string {
	return fmt.Sprintf(`{"v":1,"kind":"started","at":"2026-12-02T12:34:56Z","repo":%q}`+"\n", repo)
}

// repos は Poll を呼び、返ったイベントの repo を並べて返す。
func repos(t *testing.T, r *Reader) []string {
	t.Helper()
	events, err := r.Poll()
	if err != nil {
		t.Fatal(err)
	}
	got := []string{}
	for _, ev := range events {
		got = append(got, ev.Repo)
	}
	return got
}

func assertRepos(t *testing.T, r *Reader, want ...string) {
	t.Helper()
	got := repos(t, r)
	if strings.Join(got, ",") != strings.Join(want, ",") || len(got) != len(want) {
		t.Fatalf("Poll の repo = %q、want %q", got, want)
	}
}

func TestParseLine(t *testing.T) {
	at := time.Date(2026, 12, 2, 12, 34, 56, 0, time.UTC)
	tests := []struct {
		name   string
		line   string
		want   Event
		wantOK bool
	}{
		{
			"hook が書く形",
			`{"v":1,"kind":"completed","at":"2026-12-02T12:34:56Z","runner":"mac-mini-1-1","repo":"mylab/paper","workflow":"build","runId":"1","runAttempt":"3","jobKey":"latex","actor":"alice","event":"push","ref":"main","sha":"abc"}`,
			Event{Kind: Completed, At: at, Runner: "mac-mini-1-1", Repo: "mylab/paper", Workflow: "build", RunID: 1, RunAttempt: 3, JobKey: "latex", Actor: "alice", EventName: "push", Ref: "main", SHA: "abc"},
			true,
		},
		{"未知のキーは無視する", `{"kind":"started","repo":"a/b","future":{"x":[1,2]},"note":null}`, Event{Kind: Started, Repo: "a/b"}, true},
		{"版が無ければ 1 として読む", `{"kind":"started"}`, Event{Kind: Started}, true},
		{"数で書かれた値も読む", `{"v":"1","kind":"started","runId":12345678901234,"runAttempt":2}`, Event{Kind: Started, RunID: 12345678901234, RunAttempt: 2}, true},
		{"時刻は UTC に直す", `{"kind":"started","at":"2026-12-02T21:34:56+09:00"}`, Event{Kind: Started, At: at}, true},
		{
			"型の違う値・読めない値は無かったことにする",
			`{"kind":"started","at":"きのう","repo":["a"],"workflow":{"n":1},"runId":"abc","runAttempt":-1,"actor":true,"ref":null}`,
			Event{Kind: Started},
			true,
		},
		{"違う版は読まない", `{"v":2,"kind":"started"}`, Event{}, false},
		{"種別が無い", `{"repo":"a/b"}`, Event{}, false},
		{"知らない種別", `{"kind":"paused"}`, Event{}, false},
		{"種別が文字列でない", `{"kind":1}`, Event{}, false},
		{"JSON として壊れている", `{"kind":"started","repo":"a/b`, Event{}, false},
		{"オブジェクトでない", `["started"]`, Event{}, false},
		{"JSON でない", `started mylab/paper`, Event{}, false},
		{"空", ``, Event{}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := parseLine([]byte(tt.line))
			if ok != tt.wantOK || got != tt.want {
				t.Errorf("parseLine = %+v, %v\nwant %+v, %v", got, ok, tt.want, tt.wantOK)
			}
		})
	}
}

// 受け口がまだ無い (ディレクトリごと無い) のはエラーではない。
func TestPollWithoutInbox(t *testing.T) {
	r := NewReader(filepath.Join(t.TempDir(), "missing"))
	events, err := r.Poll()
	if err != nil || len(events) != 0 {
		t.Errorf("Poll = %v, %v、want 空, nil", events, err)
	}
}

// 追記された分だけを、前回の続きから返す。
func TestPollFollowsAppends(t *testing.T) {
	dir := t.TempDir()
	r := NewReader(dir)
	assertRepos(t, r)

	appendInbox(t, inboxPath(dir, "r1"), line("a/1")+line("a/2"))
	assertRepos(t, r, "a/1", "a/2")
	assertRepos(t, r)

	appendInbox(t, inboxPath(dir, "r1"), line("a/3"))
	assertRepos(t, r, "a/3")
}

// lineAt は時刻 (その日の時:分:秒) と repo を変えた開始イベントの行を返す。
func lineAt(clock, repo string) string {
	return fmt.Sprintf(`{"kind":"started","at":"2026-12-02T%sZ","repo":%q}`+"\n", clock, repo)
}

// ランナーごとのファイルを 1 本にまとめる。ランナーをまたぐ順序は時刻、同じ時刻ならファイル名の順。
func TestPollMergesRunners(t *testing.T) {
	dir := t.TempDir()
	appendInbox(t, inboxPath(dir, "r2"), lineAt("10:00:00", "r2/1")+lineAt("10:00:05", "r2/2"))
	appendInbox(t, inboxPath(dir, "r1"), lineAt("10:00:03", "r1/1")+lineAt("10:00:05", "r1/2")+lineAt("10:00:09", "r1/3"))
	// 退かした世代しか残っていないランナーも読む
	appendInbox(t, inboxPath(dir, "r3")+rotatedSuffix, lineAt("10:00:01", "r3/1"))
	// 受け口のファイルでないものは読まない
	appendInbox(t, filepath.Join(dir, "notes.txt"), lineAt("10:00:00", "x/1"))
	appendInbox(t, filepath.Join(dir, "r4.jsonl.2"), lineAt("10:00:00", "x/2"))
	appendInbox(t, filepath.Join(dir, "jsonl"), lineAt("10:00:00", "x/3"))

	r := NewReader(dir)
	assertRepos(t, r, "r2/1", "r3/1", "r1/1", "r1/2", "r2/2", "r1/3")
	assertRepos(t, r)

	// 後から現れたランナーも拾う
	appendInbox(t, inboxPath(dir, "r0"), lineAt("11:00:00", "r0/1"))
	appendInbox(t, inboxPath(dir, "r2"), lineAt("10:59:00", "r2/3"))
	assertRepos(t, r, "r2/3", "r0/1")
}

// 1 つのランナーの中では、時刻が前後していても (時計が戻った・時刻が読めない) 書かれた順を保つ。
func TestPollKeepsOrderWithinRunner(t *testing.T) {
	dir := t.TempDir()
	appendInbox(t, inboxPath(dir, "r1"),
		lineAt("10:00:10", "r1/1")+lineAt("10:00:02", "r1/2")+`{"kind":"completed","repo":"r1/3"}`+"\n"+lineAt("10:00:20", "r1/4"))
	appendInbox(t, inboxPath(dir, "r2"), lineAt("10:00:05", "r2/1"))

	assertRepos(t, NewReader(dir), "r2/1", "r1/1", "r1/2", "r1/3", "r1/4")
}

// ファイルが消えたランナーの読んだ位置は忘れる (ランナーを作り直すたびに溜まらない)。
func TestPollForgetsVanishedRunners(t *testing.T) {
	dir := t.TempDir()
	r := NewReader(dir)
	appendInbox(t, inboxPath(dir, "r1"), line("a/1"))
	appendInbox(t, inboxPath(dir, "r2"), line("a/2"))
	assertRepos(t, r, "a/1", "a/2")
	if len(r.streams) != 2 {
		t.Fatalf("streams = %d、want 2", len(r.streams))
	}

	if err := os.Remove(inboxPath(dir, "r1")); err != nil {
		t.Fatal(err)
	}
	assertRepos(t, r)
	if _, ok := r.streams["r1.jsonl"]; ok || len(r.streams) != 1 {
		t.Errorf("消えたランナーを覚えたまま: %d 件", len(r.streams))
	}

	// 同じ名前で作り直されたら、先頭から読む
	appendInbox(t, inboxPath(dir, "r1"), line("b/1"))
	assertRepos(t, r, "b/1")
}

// 壊れた行は飛ばして、前後の行は読む。
func TestPollSkipsBrokenLines(t *testing.T) {
	dir := t.TempDir()
	appendInbox(t, inboxPath(dir, "r1"), strings.Join([]string{
		line("a/1"),
		"{\"kind\":\"started\",\"repo\":\"壊れ\n", // 閉じていない
		"\n", // 空行は数えない
		"   \r\n",
		"これは JSON ではない\n",
		"\x00\xff\xfe\n",
		`{"kind":"unknown"}` + "\n",
		strings.TrimSuffix(line("a/2"), "\n") + "\r\n", // CRLF でも読む
	}, ""))

	r := NewReader(dir)
	assertRepos(t, r, "a/1", "a/2")
	if r.Skipped() != 4 {
		t.Errorf("Skipped = %d、want 4", r.Skipped())
	}
}

// 途中まで書かれた行は、改行が来るまで待つ。
func TestPollWaitsForPartialLine(t *testing.T) {
	dir := t.TempDir()
	r := NewReader(dir)
	full := line("a/2")

	appendInbox(t, inboxPath(dir, "r1"), line("a/1")+full[:20])
	assertRepos(t, r, "a/1")
	assertRepos(t, r) // 何度読んでも、書きかけは出てこない

	appendInbox(t, inboxPath(dir, "r1"), full[20:])
	assertRepos(t, r, "a/2")
	if r.Skipped() != 0 {
		t.Errorf("Skipped = %d、want 0", r.Skipped())
	}
}

// 長すぎる行は、改行を待たずに読み捨てて、次の行から読み直す。
func TestPollSkipsOversizedLine(t *testing.T) {
	dir := t.TempDir()
	r := NewReader(dir)
	huge := strings.Repeat("x", maxLineSize+1)

	// 改行つきで一度に現れる場合
	appendInbox(t, inboxPath(dir, "r1"), line("a/1")+huge+"\n"+line("a/2"))
	assertRepos(t, r, "a/1", "a/2")
	if r.Skipped() != 1 {
		t.Fatalf("Skipped = %d、want 1", r.Skipped())
	}

	// 改行の無いまま育ち、後から改行が来る場合。読み捨ての途中の断片をイベントにしない
	appendInbox(t, inboxPath(dir, "r1"), huge)
	assertRepos(t, r)
	appendInbox(t, inboxPath(dir, "r1"), strings.TrimSuffix(line("a/3"), "\n"))
	assertRepos(t, r)
	appendInbox(t, inboxPath(dir, "r1"), "\n"+line("a/4"))
	assertRepos(t, r, "a/4")
	if r.Skipped() != 2 {
		t.Errorf("Skipped = %d、want 2", r.Skipped())
	}

	// 1 回で読む上限より長い、改行の無いかたまりがあっても、そこで止まり続けない
	appendInbox(t, inboxPath(dir, "r1"), strings.Repeat("x", maxReadSize+1))
	assertRepos(t, r)
	appendInbox(t, inboxPath(dir, "r1"), "\n"+line("a/5"))
	assertRepos(t, r, "a/5")
	if r.Skipped() != 3 {
		t.Errorf("Skipped = %d、want 3", r.Skipped())
	}
}

// 1 回で読む上限を超える分は、次の Poll で続きから読む。
func TestPollReadsLargeBacklogAcrossPolls(t *testing.T) {
	dir := t.TempDir()
	one := line("a/1")
	n := maxReadSize/len(one) + 10
	appendInbox(t, inboxPath(dir, "r1"), strings.Repeat(one, n))

	r := NewReader(dir)
	r.rotateSize = 1 << 40
	first := len(repos(t, r))
	if first == 0 || first >= n {
		t.Fatalf("1 回目は上限まで読むはず: %d / %d", first, n)
	}
	if second := len(repos(t, r)); first+second != n {
		t.Errorf("2 回で %d 件、want %d", first+second, n)
	}
	if r.Skipped() != 0 {
		t.Errorf("Skipped = %d、want 0", r.Skipped())
	}
}

// 退かした世代に読み残しがあるうちは、次を退かして上書きしない。
func TestPollDoesNotRotateOverUnreadBacklog(t *testing.T) {
	dir := t.TempDir()
	one := line("old/1")
	n := maxReadSize/len(one) + 10
	appendInbox(t, inboxPath(dir, "r1")+rotatedSuffix, strings.Repeat(one, n))
	appendInbox(t, inboxPath(dir, "r1"), line("new/1"))

	r := NewReader(dir)
	r.rotateSize = 1
	total := 0
	for range 3 {
		total += len(repos(t, r))
	}
	if total != n+1 {
		t.Errorf("3 回で %d 件、want %d (読み残しを上書きした)", total, n+1)
	}
}

// 大きくなった受け口は読み終えたら退かし、1 世代だけ残す。退かしても行を落とさない。
func TestPollRotates(t *testing.T) {
	dir := t.TempDir()
	inbox := inboxPath(dir, "r1")
	rotated := inbox + rotatedSuffix
	r := NewReader(dir)
	r.rotateSize = int64(len(line("a/1")) * 2)

	// 境界: しきい値に届かないうちは退かさない
	appendInbox(t, inbox, line("a/1"))
	assertRepos(t, r, "a/1")
	if _, err := os.Stat(rotated); err == nil {
		t.Fatal("しきい値に届く前に退かした")
	}

	// hook が退かす前のファイルを開いたまま、退かした後に書くことがある
	late, err := os.OpenFile(inbox, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer late.Close()

	appendInbox(t, inbox, line("a/2"))
	assertRepos(t, r, "a/2")
	if _, err := os.Stat(inbox); err == nil {
		t.Fatal("しきい値に届いたのに退かしていない")
	}
	if _, err := os.Stat(rotated); err != nil {
		t.Fatalf("退かしたファイルが無い: %v", err)
	}

	// 退かした後に、古いファイルと新しいファイルの両方へ書かれる。古い方が先に返る
	if _, err := late.WriteString(line("a/3")); err != nil {
		t.Fatal(err)
	}
	appendInbox(t, inbox, line("a/4"))
	assertRepos(t, r, "a/3", "a/4")
	assertRepos(t, r) // 退かしたファイルを読み直して重複させない

	// 次に退かすと、前の世代は消える (育ち続けない)
	appendInbox(t, inbox, line("a/5"))
	assertRepos(t, r, "a/5")
	data, err := os.ReadFile(rotated)
	if err != nil {
		t.Fatal(err)
	}
	if want := line("a/4") + line("a/5"); string(data) != want {
		t.Errorf("残った世代 = %q、want %q", data, want)
	}
	if _, err := os.Stat(inbox); err == nil {
		t.Error("退かした後に受け口が残っている")
	}
}

// 書きかけの行が末尾に残っていても退かし、続きは退かしたファイルから読む。
func TestPollRotatesWithPartialLine(t *testing.T) {
	dir := t.TempDir()
	inbox := inboxPath(dir, "r1")
	r := NewReader(dir)
	r.rotateSize = 1
	full := line("a/2")

	late, err := os.OpenFile(inbox, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer late.Close()
	if _, err := late.WriteString(line("a/1") + full[:10]); err != nil {
		t.Fatal(err)
	}
	assertRepos(t, r, "a/1")
	if _, err := late.WriteString(full[10:]); err != nil {
		t.Fatal(err)
	}
	assertRepos(t, r, "a/2")
}

// 作り直した Reader (エージェントの再起動) は、退かした世代から順に読み直す。
func TestNewReaderReplays(t *testing.T) {
	dir := t.TempDir()
	appendInbox(t, inboxPath(dir, "r1")+rotatedSuffix, line("a/1"))
	appendInbox(t, inboxPath(dir, "r1"), line("a/2"))

	assertRepos(t, NewReader(dir), "a/1", "a/2")
	assertRepos(t, NewReader(dir), "a/1", "a/2")
}

// 受け口が外から切り詰められた・作り直されたときは、先頭から読み直す。
func TestPollAfterTruncateAndReplace(t *testing.T) {
	dir := t.TempDir()
	inbox := inboxPath(dir, "r1")
	r := NewReader(dir)

	appendInbox(t, inbox, line("a/1")+line("a/2"))
	assertRepos(t, r, "a/1", "a/2")

	if err := os.Truncate(inbox, 0); err != nil {
		t.Fatal(err)
	}
	assertRepos(t, r)
	appendInbox(t, inbox, line("b/1"))
	assertRepos(t, r, "b/1")

	// 同じ長さの別のファイルに替わっても、中身を読み直す
	replacement := filepath.Join(dir, "replacement")
	appendInbox(t, replacement, line("c/1"))
	if err := os.Rename(replacement, inbox); err != nil {
		t.Fatal(err)
	}
	assertRepos(t, r, "c/1")

	// 消えた後に作り直されたとき
	if err := os.Remove(inbox); err != nil {
		t.Fatal(err)
	}
	assertRepos(t, r)
	appendInbox(t, inbox, line("d/1"))
	assertRepos(t, r, "d/1")
}

// 受け口が読めないときはエラーを返すが、落ちない。直れば続きから読める。
func TestPollReportsUnreadableInbox(t *testing.T) {
	dir := t.TempDir()
	inbox := inboxPath(dir, "r1")
	r := NewReader(dir)

	// 通常のファイルでない
	if err := os.Mkdir(inbox, 0o700); err != nil {
		t.Fatal(err)
	}
	if events, err := r.Poll(); err == nil || len(events) != 0 {
		t.Errorf("Poll = %v, %v、want エラー", events, err)
	}
	if err := os.Remove(inbox); err != nil {
		t.Fatal(err)
	}

	// 退かした世代が読めなくても、いまの受け口のイベントは返す
	if err := os.Mkdir(inbox+rotatedSuffix, 0o700); err != nil {
		t.Fatal(err)
	}
	appendInbox(t, inbox, line("a/1"))
	events, err := r.Poll()
	if err == nil {
		t.Error("退かした世代が読めないのにエラーが無い")
	}
	if len(events) != 1 || events[0].Repo != "a/1" {
		t.Errorf("events = %+v、want a/1 の 1 件", events)
	}
}

// 受け口はジョブのユーザーも書けるので、名前付きパイプやシンボリックリンクに差し替えられうる (#89)。
// パイプで止まらず、リンクの先を読まず、ほかのランナーのイベントは読み続ける。
func TestPollRejectsSwappedInbox(t *testing.T) {
	dir := t.TempDir()
	r := NewReader(dir)
	appendInbox(t, inboxPath(dir, "ok"), line("ok/1"))

	// 書き手の現れない名前付きパイプ
	if err := syscall.Mkfifo(inboxPath(dir, "fifo"), 0o600); err != nil {
		t.Fatal(err)
	}
	// エージェントだけが読める (ジョブは読めない) ファイルを指すリンク。読めてしまえばイベントとして出てくる
	secret := filepath.Join(t.TempDir(), "secret.jsonl")
	appendInbox(t, secret, line("secret/1"))
	if err := os.Symlink(secret, inboxPath(dir, "link")); err != nil {
		t.Fatal(err)
	}
	// 退かした世代の名前も同じ
	if err := os.Symlink(secret, inboxPath(dir, "old")+rotatedSuffix); err != nil {
		t.Fatal(err)
	}

	type result struct {
		events []Event
		err    error
	}
	done := make(chan result, 1)
	go func() {
		events, err := r.Poll()
		done <- result{events, err}
	}()
	var got result
	select {
	case got = <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Poll が名前付きパイプを開いて止まった")
	}
	if got.err == nil {
		t.Error("通常でないファイルがあるのにエラーが無い")
	}
	for _, name := range []string{"fifo", "link", "old"} {
		if got.err != nil && !strings.Contains(got.err.Error(), name+inboxSuffix) {
			t.Errorf("エラー %q に %s が無い", got.err, name)
		}
	}
	if len(got.events) != 1 || got.events[0].Repo != "ok/1" {
		t.Errorf("events = %+v、want ok/1 の 1 件 (リンクの先を読まない)", got.events)
	}
}

func TestEnsureInbox(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "a", "inbox")
	// すでにあって権限が緩いときも直す
	for range 2 {
		if err := EnsureInbox(dir, -1); err != nil {
			t.Fatal(err)
		}
		st, err := os.Stat(dir)
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode().Perm() != InboxMode {
			t.Errorf("権限 = %o、want %o", st.Mode().Perm(), InboxMode)
		}
		if err := os.Chmod(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	// グループを渡すと付け替える。自分の属するグループ (いまの gid) なら、root でなくても付けられる
	if err := EnsureInbox(dir, os.Getgid()); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Lstat(dir); err != nil {
		t.Fatal(err)
	} else if gid := st.Sys().(*syscall.Stat_t).Gid; int(gid) != os.Getgid() {
		t.Errorf("グループ = %d、want %d", gid, os.Getgid())
	}
	// 付けられないグループなら誤り (黙って hook が書けない受け口にしない)
	if groups, err := os.Getgroups(); err == nil && os.Geteuid() != 0 && !slices.Contains(groups, 0) && os.Getgid() != 0 {
		if err := EnsureInbox(dir, 0); err == nil {
			t.Error("属していないグループを付けられたことになっている")
		}
	}

	// 失敗系: 途中がファイルで作れない
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := EnsureInbox(filepath.Join(file, "inbox"), -1); err == nil {
		t.Error("作れないはずの場所でエラーにならない")
	}
}
