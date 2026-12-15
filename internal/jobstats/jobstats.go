// Package jobstats は、ジョブの処理件数・実行時間・ランナーの稼働率を期間ごとに確かめるための、記録と集計 (docs/decisions/0052)。
//
// エージェントは、観測した事実 (hook の開始と終了・API の補完の最終結果・ランナーの状態の積算・設定の構成・起動) を
// JSON Lines で追記するだけで (Recorder)、件数や割合は読むときに集計する (Summarize)。
// 集計の決め方を変えても、記録を書き直さずに済む。
//
// 記録に、リポジトリ・ワークフロー・起こした人・ref・コミット・ジョブ名・URL は入れない。
// hook と API の結果を突き合わせるのには、リポジトリ・run・試行から作った短いハッシュ (JobHash) を使う。
//
// 入力は、このパッケージの型 (Hook・APIResult・RunnerState) で受け取る。ほかの部品 (jobhook・jobinfo・state) の値を写すのは
// エージェントの配線の役目 (docs/decisions/0026)。
package jobstats

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"time"
)

// 記録と集計の数字。根拠は docs/decisions/0052。
const (
	// BucketSize は集計の単位。ランナーの状態はこの長さごとに積算して 1 行にし、期間の端もこの単位に揃える。
	BucketSize = 10 * time.Minute
	// MaxGap は、ランナーの状態の観測の間がこれより空いたら、その間を計測不能にする長さ
	// (スリープ・エージェントの詰まり。観測はふつう 1 秒ごと)。
	MaxGap = 5 * time.Second
	// DefaultMaxFileSize は、記録のファイル 1 世代の大きさの上限。2 世代を持つ。
	DefaultMaxFileSize = 8 << 20
	// DefaultRetention は、記録を集計に使う長さ。これより古い記録は読まない。
	DefaultRetention = 92 * 24 * time.Hour
	// dedupWindow は、同じ hook と API の結果を二度書かないために覚えておく長さ。
	// エージェントは再起動のたびに hook の受け口を先頭から読み直し、API の補完も問い合わせ直す。
	// 受け口と補完が覚えている長さ (jobinfo の maxJobAge は 6 日) より長くする。
	dedupWindow = 7 * 24 * time.Hour
	// lostAfter は、終わりを見ていないジョブを実行中とみなし続ける長さ。セルフホストランナーのジョブは最長 5 日。
	lostAfter = 6 * 24 * time.Hour

	// recordVersion は記録の行の版。キーの追加では上げず、意味を変えるときに上げる。
	recordVersion = 1
	// FileName は記録のファイルの名前。1 つ前の世代は FileName + ".1"。
	FileName   = "stats.jsonl"
	prevSuffix = ".1"
	// DirMode と FileMode は、記録の置き場とファイルの権限。エージェントのユーザーだけが読み書きする。
	DirMode  = 0o700
	FileMode = 0o600
)

// 記録の種類 (行の k)。
const (
	kindBoot  = "boot"  // エージェントの起動。os は OS の起動時刻
	kindStart = "start" // hook の開始
	kindEnd   = "end"   // hook の終了
	kindAPI   = "api"   // API の補完の最終結果
	kindSlots = "slots" // 10 分ごとのランナーの状態の積算
	kindRev   = "rev"   // 設定のリビジョンと枠数
)

// ランナーの状態。値は状態プロトコルの runners[].status と同じ文字列。
const (
	StatusIdle    = "idle"
	StatusBusy    = "busy"
	StatusOffline = "offline"
	StatusUnknown = "unknown"
)

// statusIndex は、記録の rs の配列での状態の位置 (idle・busy・offline・unknown の順)。知らない状態は unknown に数える。
func statusIndex(status string) int {
	switch status {
	case StatusIdle:
		return 0
	case StatusBusy:
		return 1
	case StatusOffline:
		return 2
	default:
		return 3
	}
}

// Hook は、job hook の 1 つのイベント。
type Hook struct {
	// Started は開始 (true) か終了 (false) か。
	Started bool
	// At は hook が走った時刻 (マシンの時計)。
	At time.Time
	// Runner はランナーの名前。
	Runner string
	// Repo・RunID・Attempt は、ジョブを突き合わせるハッシュを作るのに使う。Repo と RunID は記録に残さない。
	Repo    string
	RunID   int64
	Attempt int
}

// APIResult は、API の補完の最終結果 (終わったジョブの結果か、諦めた理由)。
type APIResult struct {
	Runner  string
	Repo    string
	RunID   int64
	Attempt int
	// HookStartedAt と HookCompletedAt は、補完が組にした hook の時刻。受けていなければゼロ値。
	HookStartedAt   time.Time
	HookCompletedAt time.Time
	// StartedAt と CompletedAt は、API が報告したジョブの開始と終了 (GitHub の時計)。無ければゼロ値。
	StartedAt   time.Time
	CompletedAt time.Time
	// Conclusion は API の結果 ("success"・"failure" など)。まだ無ければ空。
	Conclusion string
	// GaveUp は補完を諦めた理由 ("timeout" など)。諦めていなければ空。
	GaveUp string
}

// RunnerState は、ある時点のランナー 1 つの状態。
type RunnerState struct {
	Name string
	// Status は idle・busy・offline・unknown のどれか。ほかの値は unknown として数える。
	Status string
}

// JobHash は、hook と API の結果を突き合わせるための、ジョブの短いハッシュ (16 進 12 文字)。
// リポジトリ・run・試行から作り、元の値は記録に残さない。仮名化であって匿名化ではない (run の ID は時刻に沿った連番なので、
// リポジトリを知る人は総当たりで当てられる)。記録は _pochi だけが読み、集計 (Summary) には出さない (docs/decisions/0052)。
// 同じ試行の別のジョブ (matrix) は同じハッシュになるので、ランナーと hook の時刻で見分ける。
func JobHash(repo string, runID int64, attempt int) string {
	sum := sha256.Sum256([]byte(repo + "\x00" + strconv.FormatInt(runID, 10) + "\x00" + strconv.Itoa(attempt)))
	return hex.EncodeToString(sum[:6])
}

// record は記録の 1 行。種類 (K) によって使う項目が違う。
type record struct {
	V int    `json:"v"`
	K string `json:"k"`
	// T は書いた時刻。slots では積算した 10 分の始まり。
	T time.Time `json:"t"`

	// boot: OS の起動時刻 (取れなければ無し)
	OS *time.Time `json:"os,omitempty"`

	// start・end・api: ランナーの名前とジョブのハッシュ
	R string `json:"r,omitempty"`
	J string `json:"j,omitempty"`
	// start・end: hook の時刻と、run の試行の回数
	At *time.Time `json:"at,omitempty"`
	A  int        `json:"a,omitempty"`
	// api: 組にした hook の開始と終了、API の開始と終了、結果、諦めた理由
	HS *time.Time `json:"hs,omitempty"`
	HE *time.Time `json:"he,omitempty"`
	S  *time.Time `json:"s,omitempty"`
	E  *time.Time `json:"e,omitempty"`
	C  string     `json:"c,omitempty"`
	G  string     `json:"g,omitempty"`

	// slots: 観測できた秒数、ランナーごとの idle・busy・offline・unknown の秒数、同時に busy だった数ごとの秒数
	M  float64               `json:"m,omitempty"`
	RS map[string][4]float64 `json:"rs,omitempty"`
	CC []float64             `json:"cc,omitempty"`

	// rev: 設定のリビジョンと枠数 (runners[].count の合計)
	Rev string `json:"rev,omitempty"`
	N   *int   `json:"n,omitempty"`
}

// timePtr は、ゼロ値なら nil を、そうでなければ秒に揃えた UTC の時刻を指すポインタを返す。
func timePtr(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	t = t.UTC().Truncate(time.Second)
	return &t
}

// deref は p が nil ならゼロ値を返す。
func deref(p *time.Time) time.Time {
	if p == nil {
		return time.Time{}
	}
	return *p
}

// floorBucket と ceilBucket は、t を BucketSize の境目へ切り下げ・切り上げる (UTC で揃える)。
func floorBucket(t time.Time) time.Time {
	return t.UTC().Truncate(BucketSize)
}

func ceilBucket(t time.Time) time.Time {
	f := floorBucket(t)
	if f.Equal(t) {
		return f
	}
	return f.Add(BucketSize)
}
