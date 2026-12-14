// Package jobhook は、actions/runner の job hooks でジョブの開始・終了を受け取る (docs/decisions/0007・0018)。
//
// 流れは一方向で、hook スクリプト (hook.sh) がランナーから呼ばれて、受け口のディレクトリにあるそのランナーのファイルへ 1 行の JSON を追記し、
// エージェントが Reader でそれを読んで Event にする。
//
//   - ランナーを登録する側 (#6) は Install でスクリプトを置き、WriteEnv でランナーの .env に設定する
//   - エージェント (#15) は EnsureInbox で受け口を用意し、Reader.Poll を定期的に呼ぶ
//
// hook は追記のあとで、ジョブの作業領域の片付け (`pochi job-clean`。internal/jobclean・docs/decisions/0040) も呼ぶ。
// 開始の hook は、片付けられなければ 0 以外で終わり、そのジョブのステップを始めさせない。
//
// 結果 (conclusion)・ジョブ名・URL は hook からは取れないので、API で補う (#13)。
package jobhook

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"
)

// Kind はイベントの種別。値は受け口の行の kind に載る文字列そのもの。
type Kind string

const (
	// Started はランナーがジョブを受け取った (最初のステップの前)。
	Started Kind = "started"
	// Completed はジョブのステップがすべて終わった。成功か失敗かは分からない。
	Completed Kind = "completed"
)

// lineVersion は受け口の行の版。キーの追加では上げず、意味を変えるときに上げる。
const lineVersion = 1

// Event は hook が書いた 1 行ぶんのイベント。
// Kind 以外は、hook が値を取れなかったときにゼロ値になる (文字列は空、数は 0、時刻は IsZero)。
type Event struct {
	Kind Kind
	// At は hook が走った時刻 (UTC・秒単位)。
	At time.Time
	// Runner はランナーのインスタンス名 (RUNNER_NAME)。snapshot の runners[].name と突き合わせる。
	Runner string
	// Repo は owner/name (GITHUB_REPOSITORY)。
	Repo string
	// Workflow はワークフローの名前 (GITHUB_WORKFLOW)。
	Workflow string
	// RunID と RunAttempt は API でジョブを引くための鍵 (GITHUB_RUN_ID・GITHUB_RUN_ATTEMPT)。
	RunID      int64
	RunAttempt int
	// JobKey はワークフローの YAML でのジョブのキー (GITHUB_JOB)。API が返すジョブ名とは別物で、
	// matrix の組み合わせも区別できない。API のジョブとは Runner で突き合わせる。
	JobKey string
	// Actor・EventName・Ref は誰が・何をきっかけに・どのブランチで起こしたジョブか。
	// 状態プロトコルの actor・event・ref にそのまま載る (docs/design/state-protocol.md の「誰のジョブか」)。
	Actor     string
	EventName string
	Ref       string
	// SHA はジョブが対象にしたコミット (GITHUB_SHA)。
	SHA string
}

// parseLine は受け口の 1 行を Event に直す。JSON として壊れている・種別が分からない・版が違う行は ok が false になる。
// 知らないキーは無視し、値の型が違うキー (文字列のはずが配列など) は無かったものとして扱う。
func parseLine(line []byte) (ev Event, ok bool) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(line, &raw); err != nil {
		return Event{}, false
	}
	// 版が無い行は 1 として読む。違う版は意味が変わっているので読まない
	if v, present := raw["v"]; present && scalar(v) != strconv.Itoa(lineVersion) {
		return Event{}, false
	}
	kind := Kind(scalar(raw["kind"]))
	if kind != Started && kind != Completed {
		return Event{}, false
	}
	ev = Event{
		Kind:      kind,
		Runner:    scalar(raw["runner"]),
		Repo:      scalar(raw["repo"]),
		Workflow:  scalar(raw["workflow"]),
		JobKey:    scalar(raw["jobKey"]),
		Actor:     scalar(raw["actor"]),
		EventName: scalar(raw["event"]),
		Ref:       scalar(raw["ref"]),
		SHA:       scalar(raw["sha"]),
	}
	if at, err := time.Parse(time.RFC3339, scalar(raw["at"])); err == nil {
		ev.At = at.UTC()
	}
	if id, err := strconv.ParseInt(scalar(raw["runId"]), 10, 64); err == nil && id > 0 {
		ev.RunID = id
	}
	if attempt, err := strconv.Atoi(scalar(raw["runAttempt"])); err == nil && attempt > 0 {
		ev.RunAttempt = attempt
	}
	return ev, true
}

// scalar は JSON の文字列か数を文字列にして返す。それ以外 (null・真偽値・配列・オブジェクト・キーが無い) は空文字列。
// hook は数も文字列で書くが、手で書かれた行が数で持っていても読めるようにする。
func scalar(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return strings.TrimSpace(s)
	}
	var n json.Number
	if err := json.Unmarshal(raw, &n); err == nil {
		return n.String()
	}
	return ""
}
