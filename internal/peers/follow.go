package peers

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/shinyaoguri/pochi/internal/protocol"
)

var (
	// ErrRejected は、仲間がこちらのトークンを受け付けなかったとき (トークンが作り直された・別の仲間の集まり)。
	ErrRejected = errors.New("peers: 閲覧のトークンが合わない")
	// errMismatch は、読んだ snapshot のマシン ID が名乗りと違ったとき。
	errMismatch = errors.New("peers: マシン ID が名乗りと違う")
	// errIdle は、仲間の SSE が黙ったまま idle を過ぎたとき。
	errIdle = errors.New("peers: 仲間から何も届かない")
)

// follow は、仲間 p の状態を読み続ける。p が名簿から外れる (ctx が終わる) まで、つなぎ直し続ける。
// 確かめていない相手は 1 度だけつなぎ、確かめられなければ外す。
func (m *Manager) follow(ctx context.Context, p *peer) {
	wait := m.t.retryMin
	for {
		connected, err := m.stream(ctx, p)
		if ctx.Err() != nil {
			return
		}
		m.mu.Lock()
		if m.peers[p.id] != p {
			m.mu.Unlock()
			return
		}
		was := p.connected
		p.connected = false
		switch {
		case errors.Is(err, ErrRejected):
			if p.known {
				m.opts.Logf("仲間 %s (%s) が閲覧のトークンを受け付けないので、名簿から外しました", p.id, p.url)
			}
			m.removeLocked(p.id)
			m.mu.Unlock()
			return
		case !p.known:
			// 確かめられなかった。また名乗るか名簿で知れば、cooldown を空けて確かめ直す
			m.removeLocked(p.id)
			m.mu.Unlock()
			return
		}
		if was {
			m.opts.Logf("仲間 %s とつながらなくなりました: %v", p.id, err)
			m.notifyLocked()
		}
		m.mu.Unlock()
		if connected {
			wait = m.t.retryMin
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-p.kick:
			timer.Stop()
		case <-timer.C:
		}
		wait = min(wait*2, m.t.retryMax)
	}
}

// stream は、仲間の /v1/events を 1 回つないで、切れるまで読む。snapshot を 1 つでも受け取れたら connected を返す。
func (m *Manager) stream(ctx context.Context, p *peer) (connected bool, err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// 場所は、名乗りで変わることがある (consider)。この接続の間は、読んだときのものを使う
	m.mu.Lock()
	base := p.url
	m.mu.Unlock()
	resp, err := m.openEvents(ctx, p, base)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	var idle atomic.Bool
	watchdog := time.AfterFunc(m.t.idle, func() {
		idle.Store(true)
		cancel()
	})
	defer watchdog.Stop()

	err = readEvents(resp.Body, func() { watchdog.Reset(m.t.idle) }, func(event string, data []byte) error {
		if event != protocol.EventSnapshot {
			return nil
		}
		var snap struct {
			Machine struct {
				ID string `json:"id"`
			} `json:"machine"`
		}
		if err := json.Unmarshal(data, &snap); err != nil {
			return fmt.Errorf("peers: snapshot を読めない: %w", err)
		}
		switch snap.Machine.ID {
		case "":
			// 起動した直後で、マシン ID がまだ分からない
			return nil
		case p.id:
		default:
			return fmt.Errorf("%w (%s)", errMismatch, snap.Machine.ID)
		}
		first := !connected
		connected = true
		m.observe(p, data, first)
		if first {
			go m.gossip(ctx, p, base)
		}
		return nil
	})
	if idle.Load() {
		err = errIdle
	}
	return connected, err
}

// openEvents は、名乗って /v1/events を開く。入っていなければ (401) login してからやり直す。
func (m *Manager) openEvents(ctx context.Context, p *peer, base string) (*http.Response, error) {
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"v1/events", nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Accept", "text/event-stream")
		req.Header.Set(protocol.PeerIDHeader, m.opts.SelfID)
		req.Header.Set(protocol.PeerPortHeader, strconv.Itoa(m.opts.Port))
		resp, err := p.client.Do(req)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode == http.StatusUnauthorized && attempt == 0 {
			drain(resp)
			token := m.opts.Token()
			if token == "" {
				return nil, errors.New("peers: 閲覧のトークンを読めない")
			}
			if err := login(ctx, p.client, base, token, m.t.request); err != nil {
				return nil, err
			}
			continue
		}
		if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
			drain(resp)
			return nil, fmt.Errorf("peers: /v1/events が HTTP %d", resp.StatusCode)
		}
		return resp, nil
	}
}

// observe は、仲間 p から届いた snapshot を写す。
func (m *Manager) observe(p *peer, data []byte, first bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.peers[p.id] != p {
		return
	}
	p.snapshot = append(json.RawMessage(nil), data...)
	p.lastSeen = m.opts.Now()
	if first {
		m.opts.Logf("仲間 %s (%s) とつながりました", p.id, p.url)
		p.connected = true
		if !p.known {
			p.known = true
			m.dirty = true
		}
	}
	m.notifyLocked()
}

// gossip は、つながっている間、仲間の名簿を読み、そこでつながっている仲間を自分の名簿にも足す。
func (m *Manager) gossip(ctx context.Context, p *peer, base string) {
	ticker := time.NewTicker(m.t.gossip)
	defer ticker.Stop()
	for {
		var list protocol.PeerList
		if err := getJSON(ctx, p.client, base+"v1/peers", m.t.request, &list); err == nil {
			for _, e := range list.Peers {
				if e.Connected {
					m.consider(e.ID, e.URL, false)
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// readEvents は Server-Sent Events を読み、イベントごとに dispatch を呼ぶ。行を読むたびに alive を呼ぶ (コメント行も)。
// 読み終えたら (接続が切れたら) io.EOF を返す。
func readEvents(r io.Reader, alive func(), dispatch func(event string, data []byte) error) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64<<10), maxBody)
	event, data, hasData := "", []byte(nil), false
	for sc.Scan() {
		alive()
		line := sc.Bytes()
		switch {
		case len(line) == 0:
			if hasData {
				if event == "" {
					event = "message"
				}
				if err := dispatch(event, data); err != nil {
					return err
				}
			}
			event, data, hasData = "", nil, false
		case line[0] == ':':
		default:
			field, value, _ := bytes.Cut(line, []byte(":"))
			value = bytes.TrimPrefix(value, []byte(" "))
			switch string(field) {
			case "event":
				event = string(value)
			case "data":
				if hasData {
					data = append(data, '\n')
				}
				data, hasData = append(data, value...), true
			}
		}
	}
	if err := sc.Err(); err != nil {
		return err
	}
	return io.EOF
}

// Probe は、base の仲間に token で入れるかを確かめ、仲間のマシン ID を返す (`pochi lan on --join`)。
// トークンが合わなければ ErrRejected を返す。transport が nil なら、プロキシを使わない既定のもの。
func Probe(ctx context.Context, transport http.RoundTripper, base, token string) (string, error) {
	base, err := NormalizeURL(base)
	if err != nil {
		return "", err
	}
	if transport == nil {
		transport = newTransport()
	}
	client := &http.Client{Transport: transport, Jar: newJar(),
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if err := login(ctx, client, base, token, defaultTiming.request); err != nil {
		return "", err
	}
	var snap protocol.Snapshot
	if err := getJSON(ctx, client, base+"v1/state", defaultTiming.request, &snap); err != nil {
		return "", err
	}
	switch id := snap.Machine.ID; {
	case id == "":
		return "", errors.New("peers: 仲間のマシン ID がまだ分からない (起動した直後なら、少し待ってやり直す)")
	case !validID(id):
		return "", fmt.Errorf("peers: 仲間のマシン ID %q が正しくない", id)
	default:
		return id, nil
	}
}

// login は、base の仲間へ token で入る (POST /login → Cookie)。Cookie は client の Jar に入る。
func login(ctx context.Context, client *http.Client, base, token string, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	body, err := json.Marshal(map[string]string{"token": token})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"login", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	drain(resp)
	switch resp.StatusCode {
	case http.StatusNoContent:
		return nil
	case http.StatusUnauthorized:
		return ErrRejected
	default:
		return fmt.Errorf("peers: /login が HTTP %d", resp.StatusCode)
	}
}

// getJSON は url を GET し、200 の本文を v に読む。
func getJSON(ctx context.Context, client *http.Client, url string, timeout time.Duration, v any) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized:
		return ErrRejected
	default:
		return fmt.Errorf("peers: %s が HTTP %d", req.URL.Path, resp.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxBody)).Decode(v); err != nil {
		return fmt.Errorf("peers: %s を読めない: %w", req.URL.Path, err)
	}
	return nil
}

// drain は、接続を使い回せるように本文を少し読んでから閉じる。
func drain(resp *http.Response) {
	io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
	resp.Body.Close()
}

func newJar() http.CookieJar {
	jar, err := cookiejar.New(nil)
	if err != nil {
		panic(err) // 設定を渡さないので起きない
	}
	return jar
}
