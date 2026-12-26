package protocol

import "time"

const (
	// Version は状態プロトコルの版。snapshot の v と、パスの /v1/ に対応する。
	Version = 1
	// TypeSnapshot は snapshot の type に載る文字列。
	TypeSnapshot = "snapshot"
	// EventSnapshot は Server-Sent Events の event 名。
	EventSnapshot = "snapshot"
)

// Snapshot は、ある時点のマシン 1 台ぶんの状態。GET /v1/state の本文と、GET /v1/events の data に載る
// (docs/design/state-protocol.md の「メッセージ」)。JSON のキーは schema/v1/snapshot.schema.json と一致させる。
//
// 値が無いことを null で表すフィールドはポインタにしてある。キーは省かない。
type Snapshot struct {
	// Type は常に TypeSnapshot。
	Type string `json:"type"`
	// V は常に Version。
	V int `json:"v"`
	// Machine はこのマシン。
	Machine Machine `json:"machine"`
	// State はマシン全体の状態 (ランナーが複数あっても 1 つ)。
	State MachineState `json:"state"`
	// Runners はランナー 1 つずつの状態。無いときも null ではなく空の配列にする。
	Runners []Runner `json:"runners"`
	// Recent は最近終わったジョブ (新しい順)。無いときも null ではなく空の配列にする。
	Recent []RecentJob `json:"recent"`
	// Queue は研究室で待機中のジョブの依頼者。未確認なら省略、0件なら空配列。
	Queue *[]string `json:"queue,omitempty"`
	// Room は研究室の成長とおやつ (docs/decisions/0071)。覚えない動かし方と古いエージェントでは省略。
	Room *Room `json:"room,omitempty"`
	// Host はマシンの負荷。値が無いときは null。
	Host *Host `json:"host"`
	// Sync は設定リポジトリとの同期の状態。
	Sync Sync `json:"sync"`
	// Doctor は設定の抜けの検査 (pochi doctor) の結果。まだ調べていない・調べない動かし方のときは null。
	Doctor *Doctor `json:"doctor"`
	// Agent は、この snapshot を配っているエージェントのプロセス。pochi install が、起こし直した版が動いているかを確かめるのに使う
	// (docs/decisions/0028)。分からない動かし方のときは null。
	Agent *Agent `json:"agent"`
	// RunnerList は、organization のランナーの一覧を GitHub API で読んでいる様子。API でランナーを見ない動かし方
	// (マシン側の設定が無い) のときは null。v1 を確定させたあとに足したもので、古いエージェントの snapshot にはキーが無い。
	RunnerList *RunnerList `json:"runnerList"`
}

// Room は研究室の成長とおやつ。
type Room struct {
	// Machines は、これまでにいちばん多く集まった Mac の数 (自分を含む。1〜16)。仲間が減っても小さくならない。
	Machines int `json:"machines"`
	// TreatAt は、部屋の誰かが最後におやつをあげた時刻 (UTC・秒単位)。まだ無ければ省略。
	TreatAt *time.Time `json:"treatAt,omitempty"`
}

// RunnerList は、ランナーの一覧を GitHub API で読んでいる様子。設定リポジトリの同期 (Sync) とは別に数える。
type RunnerList struct {
	// CheckedAt は一覧を最後に読めた時刻。まだ 1 度も読めていなければ null。
	CheckedAt *time.Time `json:"checkedAt"`
}

// NewSnapshot は、type と v を埋め、配列を空にした Snapshot を返す。
func NewSnapshot() Snapshot {
	return Snapshot{
		Type:    TypeSnapshot,
		V:       Version,
		State:   Idle,
		Runners: []Runner{},
		Recent:  []RecentJob{},
		Sync:    Sync{Status: SyncSyncing},
	}
}

// Machine はマシンの名前。設定 (pochi.yaml) をまだ取れていない間は、どちらも空文字列になる。
type Machine struct {
	// ID はマシン ID (pochi.yaml の id)。
	ID string `json:"id"`
	// DisplayName は人が読む名前 (pochi.yaml の display_name。省略されていれば ID と同じ)。
	DisplayName string `json:"displayName"`
}

// RunnerStatus はランナー 1 つの状態。値は snapshot の runners[].status に載る文字列そのもの。
type RunnerStatus string

const (
	// RunnerIdle はジョブ待ち。
	RunnerIdle RunnerStatus = "idle"
	// RunnerBusy はジョブ実行中。
	RunnerBusy RunnerStatus = "busy"
	// RunnerOffline は GitHub に接続していない。
	RunnerOffline RunnerStatus = "offline"
	// RunnerUnknown は、GitHub に接続しているかをまだ確かめていない (ランナーの一覧をまだ読めていない・
	// 読めないまま古くなった・一覧に載っていない)。確かめた空き (idle) には数えない。v1 を確定させたあとに足した値。
	RunnerUnknown RunnerStatus = "unknown"
)

// RunnerStatuses は語彙のすべてのランナーの状態を返す。
func RunnerStatuses() []RunnerStatus {
	return []RunnerStatus{RunnerIdle, RunnerBusy, RunnerOffline, RunnerUnknown}
}

// Runner はランナー 1 つの状態。
type Runner struct {
	// Name はランナーのインスタンス名。
	Name string `json:"name"`
	// Scope は登録先 (org:<org>)。分からないとき (設定に無いランナーを hook だけで知ったとき) は空文字列。
	Scope string `json:"scope"`
	// Status は idle / busy / offline / unknown。
	Status RunnerStatus `json:"status"`
	// Job は実行中のジョブ。busy でも、hook が届かず中身が分からないときは null。
	Job *Job `json:"job"`
}

// Job は実行中のジョブ。
type Job struct {
	// Repo は owner/name。
	Repo string `json:"repo"`
	// Workflow はワークフローの名前。
	Workflow string `json:"workflow"`
	// Job はジョブ名。API の補完が済むまで null。
	Job *string `json:"job"`
	// Actor・Event・Ref は誰が・何をきっかけに・どのブランチで起こしたジョブか。hook が取れなかった値は空文字列。
	Actor string `json:"actor"`
	Event string `json:"event"`
	Ref   string `json:"ref"`
	// StartedAt はランナーがジョブを受け取った時刻 (UTC・秒単位)。
	StartedAt time.Time `json:"startedAt"`
	// URL はジョブのページ。API の補完が済むまで null。
	URL *string `json:"url"`
}

// Conclusion は終わったジョブの結果。値は GitHub API のジョブの conclusion そのままで、snapshot の recent[].conclusion に載る。
// GitHub が値を足すことがあるので、ここに無い値も通す (語彙を閉じない)。
type Conclusion string

const (
	// ConclusionSuccess は成功。
	ConclusionSuccess Conclusion = "success"
	// ConclusionFailure は失敗。
	ConclusionFailure Conclusion = "failure"
	// ConclusionCancelled はキャンセル。
	ConclusionCancelled Conclusion = "cancelled"
	// ConclusionTimedOut は時間切れ。
	ConclusionTimedOut Conclusion = "timed_out"
	// ConclusionSkipped は実行されなかった。
	ConclusionSkipped Conclusion = "skipped"
)

// State は、結果が出た直後にマシン全体の state として出す一瞬の状態を返す。
// 成功でも失敗でもない結果 (skipped・neutral・action_required や、知らない値) では ok が false になり、一瞬の状態は出さない。
func (c Conclusion) State() (state MachineState, ok bool) {
	switch c {
	case ConclusionSuccess:
		return Success, true
	case ConclusionFailure, ConclusionTimedOut:
		return Failure, true
	case ConclusionCancelled:
		return Cancelled, true
	}
	return "", false
}

// RecentJob は最近終わったジョブ。
type RecentJob struct {
	Repo     string `json:"repo"`
	Workflow string `json:"workflow"`
	Actor    string `json:"actor"`
	Event    string `json:"event"`
	Ref      string `json:"ref"`
	// Conclusion は結果 (GitHub API の値のまま)。hook からは分からないので、API の補完が済むまで (補完できなければずっと) null。
	Conclusion *Conclusion `json:"conclusion"`
	// FinishedAt はジョブのステップがすべて終わった時刻 (UTC・秒単位)。
	FinishedAt time.Time `json:"finishedAt"`
	// ConcludedAt は、エージェントが結果を知って recent に載せた時刻 (UTC・秒単位)。Conclusion が null の間は null。
	// 結果の訂正では変わらない。renderer はここから数秒、カードに結果を見せる (docs/design/state-protocol.md の「結果が分かるまで」)。
	// v1 にあとから足したので、古いエージェントの snapshot には無い。
	ConcludedAt *time.Time `json:"concludedAt"`
}

// Agent は、snapshot を配っているエージェントのプロセス。
type Agent struct {
	// Version は pochi の版 (先頭の v は付けない。pochi --version と同じ)。版の分からないビルドは 0.0.0。
	Version string `json:"version"`
	// StartedAt はプロセスが動き始めた時刻 (UTC・秒単位)。
	StartedAt time.Time `json:"startedAt"`
	// Update は pochi 本体の更新の様子 (docs/decisions/0045)。マシン側の設定が無いなど、更新を扱わない動かし方では null。
	// v1 にあとから足したので、古いエージェントの snapshot には無い。
	Update *Update `json:"update"`
}

// Update は、設定リポジトリの update.version による pochi 本体の更新の様子 (docs/decisions/0045)。
// 別の端末にも配るので、人が読む説明 (誤りの文言) は載せない。知りたい人はその Mac で pochi update status を打つ。
type Update struct {
	Mode UpdateMode `json:"mode"`
	// Target は適用する版 (先頭の v は付けない)。手動のときと、最新の版をまだ調べられていないときは null。
	Target *string      `json:"target"`
	Status UpdateStatus `json:"status"`
	// Last は更新ジョブの最後の結果。まだ 1 度も更新していなければ null。
	Last *UpdateResult `json:"last"`
}

// UpdateMode は update.version で選んだ更新のしかた。
type UpdateMode string

const (
	UpdateManual UpdateMode = "manual"
	UpdatePinned UpdateMode = "pinned"
	UpdateLatest UpdateMode = "latest"
)

// UpdateStatus は、エージェントがいま更新をどう扱っているか (internal/selfupdate の Status と同じ語彙)。
type UpdateStatus string

const (
	// UpdateIdle は、することが無い (手動・適用する版が動いている・最新がいまより古い)。
	UpdateIdle UpdateStatus = "idle"
	// UpdateWaiting は、ランナーが空くのか、やり直しの待ち時間が過ぎるのを待っている。
	UpdateWaiting UpdateStatus = "waiting"
	// UpdateApplying は、要求した・更新ジョブが動いている。
	UpdateApplying UpdateStatus = "applying"
	// UpdateHeld は、この版では自動で要求しない (やり直さない失敗・手元のビルド)。
	UpdateHeld UpdateStatus = "held"
	// UpdateUnknown は、適用する版がまだ分からない。
	UpdateUnknown UpdateStatus = "unknown"
)

// UpdateModes は語彙のすべての更新のしかたを返す。
func UpdateModes() []UpdateMode {
	return []UpdateMode{UpdateManual, UpdatePinned, UpdateLatest}
}

// UpdateStatuses は語彙のすべての更新の様子を返す。
func UpdateStatuses() []UpdateStatus {
	return []UpdateStatus{UpdateIdle, UpdateWaiting, UpdateApplying, UpdateHeld, UpdateUnknown}
}

// UpdateResult は、更新ジョブの最後の結果。
type UpdateResult struct {
	// Target は要求された版 (先頭の v は付けない)。
	Target string `json:"target"`
	// Outcome は running・applied・deferred・failed。
	Outcome string `json:"outcome"`
	// Reason は deferred・failed の種類 (docs/decisions/0045 の表)。それ以外は null。種類は増えることがある。
	Reason *string `json:"reason"`
	// At は終わった時刻 (UTC・秒単位)。running の間は始まった時刻。
	At time.Time `json:"at"`
}

// Doctor は設定の抜けの検査の結果。読み取り専用で広く配るものなので、説明・パス・直し方は載せない (docs/decisions/0032)。
type Doctor struct {
	// Warnings は警告になった項目の id (pochi doctor の表示順)。無いときも null ではなく空の配列にする。
	// 件数はこの長さ。調べられなかった項目は入らない。
	Warnings []string `json:"warnings"`
}

// SyncStatus は設定リポジトリとの同期の状態。値は snapshot の sync.status に載る文字列そのもの。
type SyncStatus string

const (
	// SyncOK は、有効な設定があり、反映できていないコミットも無い。
	SyncOK SyncStatus = "ok"
	// SyncSyncing は、新しいコミットを取得・検証している間と、まだ 1 度も設定を取れていない間。
	SyncSyncing SyncStatus = "syncing"
	// SyncError は、設定を反映できず last-known-good で動いている。
	SyncError SyncStatus = "error"
)

// SyncStatuses は語彙のすべての同期の状態を返す。
func SyncStatuses() []SyncStatus {
	return []SyncStatus{SyncOK, SyncSyncing, SyncError}
}

// Sync は設定リポジトリとの同期の状態。
type Sync struct {
	// Status は ok / syncing / error。
	Status SyncStatus `json:"status"`
	// Revision はいま有効な設定のリビジョン。まだ無ければ null。
	// 中身を解釈せず、変わったことだけを見る (display/ を読み直すきっかけ)。
	Revision *string `json:"revision"`
	// CheckedAt は、設定リポジトリの先頭を最後に確かめられた時刻。まだ確かめられていなければ null。
	CheckedAt *time.Time `json:"checkedAt"`
}
