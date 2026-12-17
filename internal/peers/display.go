package peers

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
)

// ErrUnknownPeer は、名簿に無い (確かめ済みでない) 仲間の display/ を求められたとき。
var ErrUnknownPeer = errors.New("peers: 名簿に無い仲間")

// conditionalHeaders は、display/ の中継で仲間へ渡す条件付き GET のヘッダー。変わっていなければ 304 で済ませる。
var conditionalHeaders = []string{"If-None-Match", "If-Modified-Since"}

// OpenDisplay は、名簿の仲間 id の display/ の name を読み始める (一覧のページが、仲間の display/ を読むため。docs/decisions/0064)。
// method は GET か HEAD。header からは条件付き GET のヘッダーだけを渡す。仲間の答えを、状態コードも含めてそのまま返す。
// 本文を閉じるまで、上限 (1 分) の間は読める。name の形は確かめないので、呼ぶ側が確かめる (internal/server の validDisplayPath)。
//
// 仲間の Cookie が切れていれば (401)、login し直して 1 度だけやり直す。
func (m *Manager) OpenDisplay(ctx context.Context, id, name, method string, header http.Header) (*http.Response, error) {
	m.mu.Lock()
	p := m.peers[id]
	if p == nil || !p.known {
		m.mu.Unlock()
		return nil, ErrUnknownPeer
	}
	base, client := p.url, p.client
	m.mu.Unlock()

	u, err := url.Parse(base)
	if err != nil {
		return nil, err
	}
	// 名簿の URL のパスは "/" だけ (NormalizeURL)。name は escape していない形で受け取り、String が escape する
	// (JoinPath は要素を escape 済みとみなすので、"%" を含む名前を取り違える)
	u.Path, u.RawPath = "/v1/display/"+name, ""
	target := u.String()
	ctx, cancel := context.WithTimeout(ctx, m.t.display)
	get := func() (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, method, target, nil)
		if err != nil {
			return nil, err
		}
		for _, key := range conditionalHeaders {
			if v := header.Get(key); v != "" {
				req.Header.Set(key, v)
			}
		}
		return client.Do(req)
	}
	resp, err := get()
	if err == nil && resp.StatusCode == http.StatusUnauthorized {
		drain(resp)
		if err = login(ctx, client, base, m.opts.Token(), m.t.request); err == nil {
			resp, err = get()
		}
	}
	if err != nil {
		cancel()
		return nil, err
	}
	resp.Body = &cancelOnClose{ReadCloser: resp.Body, cancel: cancel}
	return resp, nil
}

// cancelOnClose は、本文を閉じたら要求の文脈も終える。
type cancelOnClose struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (c *cancelOnClose) Close() error {
	err := c.ReadCloser.Close()
	c.cancel()
	return err
}
