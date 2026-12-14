package dist

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

var sha256RE = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Fetch は rel の SHA256SUMS とその署名を取って確かめ、配布物を dir に取って照合してから、中の pochi を dir に取り出して、その場所を返す。
//
// dir は呼ぶ側が用意した、ほかのユーザーが書けない空のディレクトリ (root が取り出したものを root として動かすため)。
// 署名を確かめる前の SHA256SUMS は使わず、照合する前の配布物は展開しない。誤りは ErrUnavailable (取得できない)・ErrNotFound・ErrBroken (合わない) で見分けられる。
func (c *Client) Fetch(ctx context.Context, rel Release, dir string) (string, error) {
	if err := rel.Check(); err != nil {
		return "", err
	}
	want, err := c.verifiedSum(ctx, rel, ArchiveName)
	if err != nil {
		return "", err
	}

	archive := filepath.Join(dir, ArchiveName)
	f, err := os.OpenFile(archive, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", fmt.Errorf("dist: 配布物を保存できない: %w", err)
	}
	got, err := c.download(ctx, rel.ArchiveURL, ArchiveName, f, rel.ArchiveSize, rel.ArchiveSize)
	if cerr := f.Close(); err == nil && cerr != nil {
		err = fmt.Errorf("dist: 配布物を保存できない: %w", cerr)
	}
	if err != nil {
		return "", err
	}
	if got != want {
		return "", fmt.Errorf("dist: %s の SHA-256 が %s (%s では %s): %w", ArchiveName, got, SumsName, want, ErrBroken)
	}
	return extract(archive, dir)
}

// verifiedSum は rel の SHA256SUMS とその署名を取り、署名を確かめてから、name の行の SHA-256 を返す。
// 署名を確かめる前の SHA256SUMS は使わない。
func (c *Client) verifiedSum(ctx context.Context, rel Release, name string) (string, error) {
	var sums bytes.Buffer
	if _, err := c.download(ctx, rel.SumsURL, SumsName, &sums, maxSumsSize, -1); err != nil {
		return "", err
	}
	var sig bytes.Buffer
	if _, err := c.download(ctx, rel.SigURL, SigName, &sig, maxSigSize, -1); err != nil {
		return "", err
	}
	keys := c.Keys
	if keys == nil {
		var err error
		if keys, err = TrustedKeys(); err != nil {
			return "", fmt.Errorf("%w: %w", err, ErrBroken)
		}
	}
	if err := VerifySSHSignature(keys, SignatureNamespace, sums.Bytes(), sig.Bytes()); err != nil {
		return "", err
	}
	return sumFor(sums.Bytes(), name)
}

// download は u の中身を w に書き、SHA-256 (16 進) を返す。limit バイトより大きければ誤り。
// size が 0 以上なら、ちょうどその大きさであることも確かめる。
// 取得元はリリースの asset の配信元 (API ではない) なので、トークンは付けない。
func (c *Client) download(ctx context.Context, u, name string, w io.Writer, limit, size int64) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", fmt.Errorf("dist: %s を取得できない: %w", name, err)
	}
	req.Header.Set("User-Agent", userAgent)
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return "", fmt.Errorf("dist: %s を取得できない: %w: %v", name, ErrUnavailable, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("dist: %s を取得できない: %w (%s)", name, statusError(resp.StatusCode), resp.Status)
	}
	hash := sha256.New()
	// 上限より 1 バイトだけ多く読み、大きすぎる中身を際限なく書かない
	n, err := io.Copy(io.MultiWriter(w, hash), io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return "", fmt.Errorf("dist: %s を取得できない: %w: %v", name, ErrUnavailable, err)
	}
	if n > limit || (size >= 0 && n != size) {
		return "", fmt.Errorf("dist: %s の大きさが想定と違う (%d バイト): %w", name, n, ErrBroken)
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

// sumFor は、SHA256SUMS (`shasum -a 256` の出力) から name の SHA-256 を探す。
// 行は `<64 桁の 16 進>  <名前>` (バイナリモードなら名前の前に `*`)。無い・2 つある・形が違えば ErrBroken。
func sumFor(sums []byte, name string) (string, error) {
	var found string
	sc := bufio.NewScanner(bytes.NewReader(sums))
	for sc.Scan() {
		sum, file, ok := strings.Cut(strings.TrimSpace(sc.Text()), " ")
		if !ok {
			continue
		}
		file = strings.TrimPrefix(strings.TrimLeft(file, " "), "*")
		if file != name {
			continue
		}
		sum = strings.ToLower(sum)
		if !sha256RE.MatchString(sum) || (found != "" && found != sum) {
			return "", fmt.Errorf("dist: %s の %s の行を読めない: %w", SumsName, name, ErrBroken)
		}
		found = sum
	}
	if err := sc.Err(); err != nil {
		return "", fmt.Errorf("dist: %s を読めない: %w", SumsName, ErrBroken)
	}
	if found == "" {
		return "", fmt.Errorf("dist: %s に %s の行が無い: %w", SumsName, name, ErrBroken)
	}
	return found, nil
}

// extract は、照合済みの配布物 archive から pochi (通常ファイル) だけを dir に取り出し、その場所を返す。ほかの中身は無視する。
func extract(archive, dir string) (string, error) {
	broken := func(format string, a ...any) (string, error) {
		return "", fmt.Errorf("dist: %s: "+format+": %w", append(append([]any{ArchiveName}, a...), ErrBroken)...)
	}
	f, err := os.Open(archive)
	if err != nil {
		return "", fmt.Errorf("dist: 配布物を開けない: %w", err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return broken("gzip として読めない")
	}
	defer gz.Close()
	dst := filepath.Join(dir, BinaryName)
	found := false
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return broken("tar として読めない")
		}
		if path.Clean(hdr.Name) != BinaryName {
			continue
		}
		if found {
			return broken("%s が 2 つある", BinaryName)
		}
		if hdr.Typeflag != tar.TypeReg || hdr.Size <= 0 || hdr.Size > maxArchiveSize {
			return broken("%s が通常のファイルでないか、大きさが扱えない", BinaryName)
		}
		found = true
		out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o755)
		if err != nil {
			return "", fmt.Errorf("dist: %s を取り出せない: %w", BinaryName, err)
		}
		_, err = io.Copy(out, io.LimitReader(tr, hdr.Size))
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return broken("%s を取り出せない (%v)", BinaryName, err)
		}
	}
	if !found {
		return broken("%s が入っていない", BinaryName)
	}
	return dst, nil
}
