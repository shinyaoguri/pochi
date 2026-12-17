package peers

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// FileName は、名簿を残すファイルの名前 (置き場はマシン側の設定と同じディレクトリ)。
const FileName = "lan-peers.json"

// Entry は、名簿のファイルに残す仲間 1 台。マシン ID・場所・最後につながった時刻のほかは書かない。
type Entry struct {
	ID       string    `json:"id"`
	URL      string    `json:"url"`
	LastSeen time.Time `json:"lastSeen,omitzero"`
}

type rosterFile struct {
	Peers []Entry `json:"peers"`
}

// Load は path の名簿を読む。無ければ空。形の正しくない行は飛ばす。
// 通常のファイルでない・所有者以外が書けるものは、使わずに誤りにする (仲間へは閲覧のトークンを送るので、場所を書き換えさせない)。
func Load(path string) ([]Entry, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("peers: 名簿を読めない: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("peers: %s が通常のファイルでない", path)
	}
	if perm := info.Mode().Perm(); perm&0o022 != 0 {
		return nil, fmt.Errorf("peers: %s の権限が %04o (所有者のほかも書ける)", path, perm)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("peers: 名簿を読めない: %w", err)
	}
	defer f.Close()
	var raw rosterFile
	if err := json.NewDecoder(io.LimitReader(f, maxBody)).Decode(&raw); err != nil {
		return nil, fmt.Errorf("peers: %s を読めない: %w", path, err)
	}
	var entries []Entry
	for _, e := range raw.Peers {
		base, err := NormalizeURL(e.URL)
		if err != nil || !validID(e.ID) {
			continue
		}
		e.URL = base
		entries = append(entries, e)
	}
	return entries, nil
}

// Save は entries を path に権限 600 で書く (マシン ID の順)。一時ファイルに書いてから置き換える。
func Save(path string, entries []Entry) error {
	entries = slices.Clone(entries)
	slices.SortFunc(entries, func(a, b Entry) int { return strings.Compare(a.ID, b.ID) })
	if entries == nil {
		entries = []Entry{}
	}
	data, err := json.MarshalIndent(rosterFile{Peers: entries}, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return fmt.Errorf("peers: 名簿を書けない: %w", err)
	}
	defer os.Remove(tmp.Name()) // rename が済んでいれば何も消さない
	_, err = tmp.Write(append(data, '\n'))
	if err := errors.Join(err, tmp.Close()); err != nil {
		return fmt.Errorf("peers: 名簿を書けない: %w", err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("peers: 名簿を書けない: %w", err)
	}
	return nil
}

// Remove は path の名簿を消す。無ければ何もしない。
func Remove(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("peers: 名簿を消せない: %w", err)
	}
	return nil
}

// NormalizeURL は、仲間の別の端末向けの待ち受けの根を "http://<ホスト>:<ポート>/" の形にそろえる。
// http で、ポートがあり、パスが無い (か "/") ものだけを受け付ける。利用者・クエリ・フラグメントは受け付けない。
func NormalizeURL(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("peers: 仲間の場所 %q を読めない", raw)
	}
	if u.Scheme != "http" || u.Opaque != "" || u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("peers: 仲間の場所 %q は http://<ホスト>:<ポート>/ の形にする", raw)
	}
	host, port, err := net.SplitHostPort(u.Host)
	if err != nil || host == "" || port == "" {
		return "", fmt.Errorf("peers: 仲間の場所 %q にホストとポートが無い", raw)
	}
	return (&url.URL{Scheme: "http", Host: strings.ToLower(u.Host), Path: "/"}).String(), nil
}
