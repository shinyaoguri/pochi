package runner

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// cacheDirName は、取得した配布物を置くディレクトリ (ランナーの置き場の直下)。
// ランナー名は英数字で始まるので、`.` で始まる名前はランナーのディレクトリと重ならない。
const cacheDirName = ".cache"

// ErrChecksum は、取得した配布物の SHA-256 か大きさがリリースの情報と合わないときに返す。
var ErrChecksum = errors.New("runner: 配布物のチェックサムが合わない")

// ErrDownloadStalled は、配布物の取得で何も届かないまま Manager.DownloadIdleTimeout を過ぎ、打ち切ったときに返す。
var ErrDownloadStalled = errors.New("runner: 配布物の転送が止まった")

// DefaultDownloadIdleTimeout は、Manager.DownloadIdleTimeout がゼロのときの、何も届かないまま待つ長さ。
// 全体の上限ではないので、少しずつでも届いていれば遅い回線でも打ち切らない。
const DefaultDownloadIdleTimeout = 60 * time.Second

// fetch は rel の配布物を手元に用意し、その場所を返す。返すファイルは SHA-256 を確かめてある。
//
// 配布物は 100 MB を超えるので、2 つ目以降のインスタンスで取り直さないよう置き場に残す。
// 残っているファイルも使う前に毎回確かめ、合わなければ取り直す。古い版の配布物は消す。
func (m *Manager) fetch(ctx context.Context, rel Release) (string, error) {
	// AssetName はパスに入る。parseRelease が組み立てた名前だが、Release を手で作った場合に備えて確かめる
	if rel.AssetName == "" || rel.AssetName != filepath.Base(rel.AssetName) || strings.HasPrefix(rel.AssetName, ".") {
		return "", fmt.Errorf("runner: 配布物の名前 %q が使えない", rel.AssetName)
	}
	dir := filepath.Join(m.Layout.RunnersDir, cacheDirName)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("runner: 配布物の置き場を作れない: %w", err)
	}
	path := filepath.Join(dir, rel.AssetName)
	if sum, size, err := hashFile(path); err == nil && sum == rel.SHA256 && size == rel.Size {
		return path, nil
	}

	tmp, err := os.CreateTemp(dir, ".download-*")
	if err != nil {
		return "", fmt.Errorf("runner: 配布物を保存できない: %w", err)
	}
	defer os.Remove(tmp.Name()) // rename が済んでいれば何も消さない
	err = m.download(ctx, rel, tmp)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return "", fmt.Errorf("runner: 配布物を保存できない: %w", err)
	}
	pruneCache(dir, rel.AssetName)
	return path, nil
}

// download は rel.URL の中身を w に書き、大きさと SHA-256 を確かめる。
// 取得元は GitHub の API ではない (リリースの asset の配信元) ので、トークンは付けない。
//
// 何も届かないまま Manager.DownloadIdleTimeout を過ぎたら打ち切り、ErrDownloadStalled を包んだ誤りを返す。
// 期限は応答ヘッダーを待つ間から掛かり、本文が届くたびに延びる。全体の上限は置かない (遅い回線でも取り終えられるように)。
// 止まった取得を打ち切らないと、ランナーの構成の反映 (直列で動く) がそこで止まったままになる (#147)。
func (m *Manager) download(ctx context.Context, rel Release, w io.Writer) error {
	idle := m.DownloadIdleTimeout
	if idle <= 0 {
		idle = DefaultDownloadIdleTimeout
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	stalled := fmt.Errorf("%w: %s のあいだ何も届かないので打ち切った (%s)", ErrDownloadStalled, idle, rel.URL)
	timer := m.startIdleTimer(idle, func() { cancel(stalled) })
	defer timer.Stop()
	// 打ち切ったときは、http の誤り (context canceled) ではなく、打ち切った理由を返す
	fail := func(err error) error {
		if cause := context.Cause(ctx); errors.Is(cause, ErrDownloadStalled) {
			return cause
		}
		return fmt.Errorf("runner: 配布物を取得できない: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rel.URL, nil)
	if err != nil {
		return fail(err)
	}
	req.Header.Set("User-Agent", userAgent)
	resp, err := m.httpClient().Do(req)
	if err != nil {
		return fail(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("runner: 配布物を取得できない: %s (%s)", resp.Status, rel.URL)
	}
	hash := sha256.New()
	body := &idleReader{r: resp.Body, timer: timer, idle: idle}
	// 言われた大きさより 1 バイトだけ多く読み、大きすぎる中身を際限なく書かない
	n, err := io.Copy(io.MultiWriter(w, hash), io.LimitReader(body, rel.Size+1))
	if err != nil {
		return fail(err)
	}
	if n != rel.Size {
		return fmt.Errorf("%w: %s の大きさが %d バイト (リリースの情報では %d)", ErrChecksum, rel.AssetName, n, rel.Size)
	}
	if sum := hex.EncodeToString(hash.Sum(nil)); sum != rel.SHA256 {
		return fmt.Errorf("%w: %s の SHA-256 が %s (リリースの情報では %s)", ErrChecksum, rel.AssetName, sum, rel.SHA256)
	}
	return nil
}

// idleTimer は、無通信の期限。*time.Timer (time.AfterFunc が返すもの) が満たす。
type idleTimer interface {
	Reset(d time.Duration) bool
	Stop() bool
}

// startIdleTimer は、d のあとに f を呼ぶ期限を置く。時計は Manager.afterFunc (nil なら実時間)。
func (m *Manager) startIdleTimer(d time.Duration, f func()) idleTimer {
	if m.afterFunc != nil {
		return m.afterFunc(d, f)
	}
	return time.AfterFunc(d, f)
}

// idleReader は、r から何か読めるたびに timer を idle だけ先へ延ばす。
type idleReader struct {
	r     io.Reader
	timer idleTimer
	idle  time.Duration
}

func (r *idleReader) Read(p []byte) (int, error) {
	n, err := r.r.Read(p)
	if n > 0 {
		// 期限を過ぎて打ち切ったあとに延ばしても、取り消しは戻らない (次の Read が誤りを返す)
		r.timer.Reset(r.idle)
	}
	return n, err
}

// hashFile は path の SHA-256 (16 進) と大きさを返す。
func hashFile(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	hash := sha256.New()
	n, err := io.Copy(hash, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(hash.Sum(nil)), n, nil
}

// staleDownloadAge は、途中で止まった取得の残りとみなす古さ。並行して動いている取得の一時ファイルを消さないよう、十分に長くする。
const staleDownloadAge = 24 * time.Hour

// pruneCache は、keep 以外の版の配布物と、途中で止まった取得の残りを消す。
// 消せなくても配布物は用意できているので、失敗は無視する。
func pruneCache(dir, keep string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		name := entry.Name()
		switch {
		case entry.IsDir() || name == keep:
		case strings.HasPrefix(name, "actions-runner-"):
			os.Remove(filepath.Join(dir, name))
		case strings.HasPrefix(name, ".download-"):
			if info, err := entry.Info(); err == nil && time.Since(info.ModTime()) > staleDownloadAge {
				os.Remove(filepath.Join(dir, name))
			}
		}
	}
}
