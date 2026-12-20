// Package selfupdate は、設定リポジトリから pochi 本体を更新する仕組み (docs/decisions/0045) の、
// 要求と結果のファイルの形を持つ。書くのは root (`pochi update start`・`pochi update run`)、読むのはエージェントと人。
//
// ファイルはどちらも、root の所有のログの置き場 (service.Layout.UpdateRequestPath・UpdateResultPath) にある。
// 読むときは、通常のファイルだけを、大きさの上限を付けて読む (リンクをたどらない)。
package selfupdate

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

// Outcome は、更新ジョブの 1 回の結果。
type Outcome string

const (
	// Running は、更新ジョブが動いている (動いている途中で止まると、これが残る)。
	Running Outcome = "running"
	// Applied は、要求の版が動いている (置いた、か、もともとその版だった)。
	Applied Outcome = "applied"
	// Deferred は、置き換える直前にジョブを実行中のランナーがあったなどで、何も変えずに見送った。
	Deferred Outcome = "deferred"
	// Failed は、何も置かなかったか、置いた版を戻した。理由は Reason。
	Failed Outcome = "failed"
)

// Reason は、Failed と Deferred の種類 (docs/decisions/0045 の表)。
type Reason string

const (
	// ReasonUnavailable は、GitHub に届かない・一時的に応答しない (5xx・回数制限)。待てば通りうる。
	ReasonUnavailable Reason = "unavailable"
	// ReasonNotFound は、その版のリリースか配布物が無い (固定した版がまだ出ていない)。待てば通りうる。
	ReasonNotFound Reason = "not-found"
	// ReasonBroken は、署名・照合が合わない、取り出したものが求めた版を名乗らない。
	ReasonBroken Reason = "broken"
	// ReasonUnsupported は、取り出した版が update を持たない (自動更新で戻れなくなる)・この Mac で起動できない。
	ReasonUnsupported Reason = "unsupported"
	// ReasonNeedsSetup は、取り出した版の `pochi install --dry-run` が止まった (手動の移行が要る)。
	ReasonNeedsSetup Reason = "needs-setup"
	// ReasonRolledBack は、置いた版が起動せず、`pochi install` が直前の版に戻した。
	ReasonRolledBack Reason = "rolled-back"
	// ReasonStuck は、戻すのにも失敗し、更新中の印が残った (人手が要る)。
	ReasonStuck Reason = "stuck"
	// ReasonBusy は、置き換える直前に、ジョブを実行中のランナーがあった・それを確かめられなかった (Deferred)。
	ReasonBusy Reason = "busy"
)

// Retryable は、同じ版をもう一度要求してよい理由かを返す (待ち時間を置いて)。
// それ以外の理由で失敗した版は、設定で別の版を選ぶか、人が `sudo pochi setup` を打つまで要求しない。
func (r Reason) Retryable() bool {
	switch r {
	case ReasonUnavailable, ReasonNotFound, ReasonBusy:
		return true
	}
	return false
}

// Result は、更新ジョブの最後の結果 (service.Layout.UpdateResultPath)。
type Result struct {
	// Target は要求された版 (先頭の v は付けない)。
	Target string `json:"target"`
	// From は、更新ジョブが始まったときの版。
	From    string  `json:"from"`
	Outcome Outcome `json:"outcome"`
	// Reason は Failed・Deferred のときの種類。それ以外は空。
	Reason Reason `json:"reason,omitempty"`
	// Detail は人が読む 1 行 (最後の誤り)。秘密は含まない。状態プロトコルには載せない。
	Detail string `json:"detail,omitempty"`
	// Attempts は、同じ Target で続けて Failed・Deferred になった回数 (Applied なら 0)。
	Attempts int `json:"attempts"`
	// RequestedAt は読み取った要求の時刻。同じ版への別の要求と区別する (#372)。
	RequestedAt time.Time `json:"requestedAt,omitzero"`
	StartedAt   time.Time `json:"startedAt"`
	FinishedAt  time.Time `json:"finishedAt,omitzero"`
}

// Request は、`pochi update start` が書き、更新ジョブが読む要求 (service.Layout.UpdateRequestPath)。
type Request struct {
	// Version は要求の版 (先頭の v は付けない)。
	Version     string    `json:"version"`
	RequestedAt time.Time `json:"requestedAt"`
}

// Started は、この要求を受けた更新ジョブの記録かを返す。
// 要求時刻を記録しない旧版の結果だけは、従来どおり開始時刻で見分ける。
func (r Result) Started(req Request) bool {
	if r.Target != req.Version || r.StartedAt.IsZero() {
		return false
	}
	if r.RequestedAt.IsZero() {
		return !r.StartedAt.Before(req.RequestedAt)
	}
	return r.RequestedAt.Equal(req.RequestedAt)
}

// versionRE は、要求に書ける版の形 (internal/dist の版と同じ)。
var versionRE = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)

// maxFileSize は、要求と結果のファイルの上限。どちらも数百バイト。
const maxFileSize = 16 << 10

// ReadRequest は要求を読む。無ければ os.ErrNotExist を包んだ誤り。版の形でなければ誤り。
func ReadRequest(path string) (Request, error) {
	var req Request
	if err := readJSON(path, &req); err != nil {
		return Request{}, err
	}
	if !versionRE.MatchString(req.Version) {
		return Request{}, fmt.Errorf("selfupdate: 要求の版 %q を読めない", req.Version)
	}
	return req, nil
}

// WriteRequest は要求を書く (同じ置き場の一時ファイルに書いてから名前を替える)。
func WriteRequest(path string, req Request) error {
	if !versionRE.MatchString(req.Version) {
		return fmt.Errorf("selfupdate: 版 %q は書けない", req.Version)
	}
	return writeJSON(path, req)
}

// ReadResult は結果を読む。無ければ ok が false で誤りは nil。
func ReadResult(path string) (res Result, ok bool, err error) {
	if err := readJSON(path, &res); errors.Is(err, os.ErrNotExist) {
		return Result{}, false, nil
	} else if err != nil {
		return Result{}, false, err
	}
	return res, true, nil
}

// WriteResult は結果を書く (同じ置き場の一時ファイルに書いてから名前を替える。読み手が書きかけを読まない)。
func WriteResult(path string, res Result) error {
	return writeJSON(path, res)
}

func readJSON(path string, v any) error {
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("selfupdate: %s を読めない: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("selfupdate: %s が通常のファイルでない", path)
	}
	if info.Size() > maxFileSize {
		return fmt.Errorf("selfupdate: %s が大きすぎる (%d バイト)", path, info.Size())
	}
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("selfupdate: %s を読めない: %w", path, err)
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxFileSize+1))
	if err != nil {
		return fmt.Errorf("selfupdate: %s を読めない: %w", path, err)
	}
	if len(data) > maxFileSize {
		return fmt.Errorf("selfupdate: %s が大きすぎる", path)
	}
	if err := json.Unmarshal(data, v); err != nil {
		return fmt.Errorf("selfupdate: %s を解釈できない: %w", path, err)
	}
	return nil
}

func writeJSON(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return fmt.Errorf("selfupdate: %s を書けない: %w", path, err)
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		tmp.Close()
		return fmt.Errorf("selfupdate: %s を書けない: %w", path, err)
	}
	// 誰でも読める (管理者が sudo なしで、エージェントが _pochi のまま読む)
	if err := tmp.Chmod(0o644); err != nil {
		tmp.Close()
		return fmt.Errorf("selfupdate: %s を書けない: %w", path, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("selfupdate: %s を書けない: %w", path, err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("selfupdate: %s を書けない: %w", path, err)
	}
	return nil
}
