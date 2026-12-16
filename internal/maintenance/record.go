// Package maintenance は、保守のためにこの Mac のランナーを休止する: 新しいジョブの受付を止め、実行中のジョブの完走を
// 確かめ、保守のあとで元に戻す (docs/decisions/0060)。
//
// 受付を止めるのは、ランナーを「どのリポジトリからも使えない runner group」(GroupName) へ移すことで行う。
// 実行中のジョブはそのまま続き、戻せばまた受け付ける。休止しているかどうかの正本は、移す前に書く記録 (Record) で、
// エージェントのリコンサイル・pochi setup・pochi doctor も、記録があるかで休止中と判断する。
//
// GitHub に触れるので、エージェントのユーザー (_pochi) として動かす。LaunchDaemon を止める・起こすのは root の役目で、
// ここでは行わない (cmd/pochi/maintenance.go)。
package maintenance

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	// version は記録の書式の版。
	version = 1
	// fileMode は記録の権限。秘密は入っていないので、誰でも読める (pochi maintenance status を sudo なしで使えるように)。
	fileMode = 0o644
	// maxFileSize は読み込む上限。
	maxFileSize = 1 << 20
)

// ErrNotPaused は、休止の記録が無い (休止していない) ときに Load が返す。
var ErrNotPaused = errors.New("maintenance: 休止していない")

// Record は休止の記録。休止している間だけファイルがある。
type Record struct {
	// StartedAt は休止を始めた時刻。
	StartedAt time.Time
	// GroupID は、ランナーを移す先の、どのリポジトリからも使えない runner group。
	GroupID int64
	// Runners は、移したランナーと、戻す先。
	Runners []Runner
}

// Runner は、移したランナー 1 つ。
type Runner struct {
	// Name はランナー名。
	Name string
	// GroupID と GroupName は、移す前に入っていた runner group。GroupID が 0 なら分からなかったので、名前で引く
	// (記録を失ったあとで休止し直したとき。登録したときの group の名前を使う)。
	GroupID   int64
	GroupName string
	// WasStopped は、休止の前から LaunchDaemon が止めてあったか (`pochi service stop`)。再開しても起こさない。
	WasStopped bool
}

func (r Record) find(name string) int {
	for i, e := range r.Runners {
		if strings.EqualFold(e.Name, name) { // GitHub はランナー名の大文字と小文字を区別しない
			return i
		}
	}
	return -1
}

// file はディスク上の形。
type file struct {
	Version   int          `json:"version"`
	StartedAt time.Time    `json:"started_at"`
	GroupID   int64        `json:"group_id"`
	Runners   []fileRunner `json:"runners"`
}

type fileRunner struct {
	Name       string `json:"name"`
	GroupID    int64  `json:"group_id,omitempty"`
	GroupName  string `json:"group_name"`
	WasStopped bool   `json:"was_stopped,omitempty"`
}

// Active は、休止中かを返す。記録を読めないときは true と誤りを返す: 休止していないと取り違えると、保守の最中に
// ランナーを動かしてしまうので、読む側は休止中として扱う。
func Active(path string) (bool, error) {
	_, err := Load(path)
	if errors.Is(err, ErrNotPaused) {
		return false, nil
	}
	return true, err
}

// Load は path の記録を読む。無ければ ErrNotPaused。知らないキー・知らない版・値の誤りは、読み飛ばさずに誤りにする。
func Load(path string) (Record, error) {
	fail := func(err error) (Record, error) {
		return Record{}, fmt.Errorf("maintenance: 休止の記録 %s を読めない: %w", path, err)
	}
	// リンクはたどらない。通常のファイルとして書く
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Record{}, ErrNotPaused
	}
	if err != nil {
		return fail(err)
	}
	if !info.Mode().IsRegular() {
		return fail(errors.New("通常のファイルでない"))
	}
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Record{}, ErrNotPaused // 調べてから開くまでの間に、再開が済んだ
	}
	if err != nil {
		return fail(err)
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxFileSize+1))
	if err != nil {
		return fail(err)
	}
	if len(data) > maxFileSize {
		return fail(errors.New("大きすぎる"))
	}
	var raw file
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&raw); err != nil {
		return fail(err)
	}
	switch {
	case dec.More():
		return fail(errors.New("余分な内容がある"))
	case raw.Version != version:
		return fail(fmt.Errorf("版 %d には対応していない", raw.Version))
	case raw.StartedAt.IsZero() || raw.GroupID <= 0:
		return fail(errors.New("started_at か group_id が無い"))
	}
	rec := Record{StartedAt: raw.StartedAt, GroupID: raw.GroupID}
	for _, r := range raw.Runners {
		if r.Name == "" || r.GroupID < 0 || (r.GroupID == 0 && r.GroupName == "") {
			return fail(errors.New("ランナーの値が正しくない"))
		}
		rec.Runners = append(rec.Runners, Runner(r))
	}
	return rec, nil
}

// save は rec を path に書く (同じディレクトリの一時ファイルに書いてから rename する)。
func save(path string, rec Record) error {
	fail := func(err error) error {
		return fmt.Errorf("maintenance: 休止の記録 %s を書けない: %w", path, err)
	}
	raw := file{Version: version, StartedAt: rec.StartedAt.UTC(), GroupID: rec.GroupID, Runners: []fileRunner{}}
	for _, r := range rec.Runners {
		raw.Runners = append(raw.Runners, fileRunner(r))
	}
	data, err := json.MarshalIndent(raw, "", "  ")
	if err != nil {
		return fail(err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return fail(err)
	}
	defer os.Remove(tmp.Name()) // rename が済んでいれば何も消さない
	_, err = tmp.Write(append(data, '\n'))
	if err == nil {
		err = tmp.Chmod(fileMode)
	}
	if err == nil {
		// 停電や強制再起動のあとで、戻す先を失わないようにする
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		return fail(err)
	}
	return nil
}
