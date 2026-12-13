package configsync

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/shinyaoguri/pochi/internal/config"
)

// last-known-good の置き場の中身。
//
//	<dir>/current            いま有効なリビジョンの SHA (1 行)。これの rename が差し替えの瞬間になる
//	<dir>/revisions/<sha>/   展開済みのリビジョン (pochi.yaml と display/)
//	<dir>/incoming-*/        展開と検査の途中のもの。検査を通ると revisions/<sha> へ rename される
//
// 途中で落ちても、current が指すリビジョンは手つかずで残る。残った incoming-* と、
// current が指さない revisions/* は、次の起動で消す。
const (
	currentFile    = "current"
	revisionsDir   = "revisions"
	incomingPrefix = "incoming-"
)

var errNotDir error = syscall.ENOTDIR

// store は last-known-good のディスク上の置き場。
type store struct {
	dir string
}

// openStore は置き場を開く。無ければ本人だけが入れる権限で作る。
func openStore(dir string) (*store, error) {
	if err := os.MkdirAll(filepath.Join(dir, revisionsDir), 0o700); err != nil {
		return nil, fmt.Errorf("configsync: 設定の置き場を作れない: %w", err)
	}
	return &store{dir: dir}, nil
}

// LoadCurrent は、置き場 dir に保存済みの last-known-good を、読むだけで返す。無い・読めない・検査を通らないときは ok が false。
// Syncer と違って、置き場を作らず、途中で残ったものも消さない (動いているエージェントの置き場を、外から読むのに使う。
// `pochi setup` の確認。docs/decisions/0039)。
func LoadCurrent(dir string) (rev Revision, ok bool) {
	r := (&store{dir: dir}).load()
	if r == nil {
		return Revision{}, false
	}
	return *r, true
}

// load は保存済みの last-known-good を読む。無い・読めない・検査を通らないときは nil を返す
// (壊れた保存物で止まるより、設定なしで始めて取り直すほうを選ぶ)。
func (st *store) load() *Revision {
	data, err := os.ReadFile(filepath.Join(st.dir, currentFile))
	if err != nil {
		return nil
	}
	sha := strings.TrimSpace(string(data))
	if !shaRE.MatchString(sha) {
		return nil
	}
	dir := st.revisionDir(sha)
	cfg, err := config.LoadDir(dir)
	if err != nil {
		return nil
	}
	return &Revision{SHA: sha, Config: cfg, Dir: dir}
}

func (st *store) revisionDir(sha string) string {
	return filepath.Join(st.dir, revisionsDir, sha)
}

// incoming は、展開先にする空の一時ディレクトリを作る。置き場と同じファイルシステムに作るので、rename で移せる。
func (st *store) incoming() (string, error) {
	tmp, err := os.MkdirTemp(st.dir, incomingPrefix)
	if err != nil {
		return "", fmt.Errorf("展開先を作れない: %w", err)
	}
	return tmp, nil
}

// commit は、検査を通った tmp をコミット sha のリビジョンとして置き、current をそれへ向ける。
// 戻り値はリビジョンのディレクトリ。
func (st *store) commit(tmp, sha string) (string, error) {
	dir := st.revisionDir(sha)
	// 同じ SHA のものが残っていたら置き直す (current が指すものと同じ SHA を取り直すことは無い)
	if err := os.RemoveAll(dir); err != nil {
		return "", fmt.Errorf("古いリビジョンを消せない: %w", err)
	}
	if err := os.Rename(tmp, dir); err != nil {
		return "", fmt.Errorf("リビジョンを置けない: %w", err)
	}
	if err := st.point(sha); err != nil {
		return "", err
	}
	return dir, nil
}

// point は current を sha へ向ける。一時ファイルに書いてから rename するので、読む側は古い値か新しい値のどちらかを見る。
func (st *store) point(sha string) error {
	f, err := os.CreateTemp(st.dir, currentFile+"-*")
	if err != nil {
		return fmt.Errorf("current を書けない: %w", err)
	}
	tmp := f.Name()
	_, err = f.WriteString(sha + "\n")
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, filepath.Join(st.dir, currentFile))
	}
	if err != nil {
		os.Remove(tmp)
		return fmt.Errorf("current を書けない: %w", err)
	}
	// rename をディスクへ出す。失敗しても、次の起動で古いリビジョンから始まるだけなので無視する
	if d, err := os.Open(st.dir); err == nil {
		_ = d.Sync()
		d.Close()
	}
	return nil
}

// remove は置き場の下のディレクトリを消す。消せなくても動作には響かない (次の起動の prune がまた試す)。
func (st *store) remove(dir string) {
	if filepath.Dir(dir) != st.dir && filepath.Dir(dir) != filepath.Join(st.dir, revisionsDir) {
		return
	}
	_ = os.RemoveAll(dir)
}

// prune は、前回の途中で残ったものと、keep 以外のリビジョンを消す。
func (st *store) prune(keep string) {
	if entries, err := os.ReadDir(st.dir); err == nil {
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), incomingPrefix) || strings.HasPrefix(e.Name(), currentFile+"-") {
				_ = os.RemoveAll(filepath.Join(st.dir, e.Name()))
			}
		}
	}
	if entries, err := os.ReadDir(filepath.Join(st.dir, revisionsDir)); err == nil {
		for _, e := range entries {
			if e.Name() != keep {
				_ = os.RemoveAll(filepath.Join(st.dir, revisionsDir, e.Name()))
			}
		}
	}
}
