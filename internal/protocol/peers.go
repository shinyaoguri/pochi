package protocol

import "encoding/json"

// 仲間 (閲覧のトークンを共有する、同じネットワークの pochi。docs/decisions/0064) の間で使う語彙。
// 別の端末向けの待ち受けにだけある口で、snapshot の一部ではないので JSON Schema は持たない (形はここが正本)。

const (
	// PeersPath は、仲間の名簿 (PeerList) を返すパス。別の端末向けの待ち受けだけが答える。
	PeersPath = "/v1/peers"

	// PeerIDHeader と PeerPortHeader は、仲間の /v1/events を読むときに名乗るヘッダー。自分のマシン ID と、
	// 別の端末向けの待ち受けのポートを載せる。受けた側は、接続元の IP アドレスとこのポートへつなぎ返して確かめる。
	// ブラウザの EventSource はヘッダーを足せないので、これの有る接続を仲間からのものとして数える。
	PeerIDHeader   = "Pochi-Peer-Id"
	PeerPortHeader = "Pochi-Peer-Port"

	// PeerEventsPath は、一覧のページ (renderer/peers.html) が読む SSE。この Mac と仲間の全員の状態を 1 本で送る。
	// 最初に EventPeers と、1 台ずつの EventPeer を送り、以降は変わったものだけを送る。
	PeerEventsPath = "/v1/peers/events"
	// PeerDisplayPrefix は、仲間の display/ を中継するパスの頭。"/peers/<マシン ID>/v1/display/<パス>" で、
	// 仲間の "/v1/display/<パス>" を返す。renderer に ?agent=/peers/<マシン ID>/ を渡すと、display/ をここから読む。
	PeerDisplayPrefix = "/peers/"

	// EventPeers は、並べるマシンの一覧 (PeerMachines) の SSE のイベント名。
	EventPeers = "peers"
	// EventPeer は、1 台の状態 (PeerState) の SSE のイベント名。
	EventPeer = "peer"
)

// PeerMachines は EventPeers の本文。
type PeerMachines struct {
	// Machines は並べるマシン (この Mac と、名簿の仲間)。マシン ID の順 (どの Mac のリンクから開いても同じ並びになる)。
	Machines []PeerMachine `json:"machines"`
}

// PeerMachine は並べるマシン 1 台。
type PeerMachine struct {
	// ID はマシン ID。この Mac のマシン ID が分からないときは空文字列。
	ID string `json:"id"`
	// Self は、このページを配っている Mac か。
	Self bool `json:"self"`
}

// PeerState は EventPeer の本文。
type PeerState struct {
	// ID はマシン ID (PeerMachine.ID)。
	ID string `json:"id"`
	// Self は、このページを配っている Mac か。
	Self bool `json:"self"`
	// Connected は、状態を読めているか。この Mac は常に true。
	Connected bool `json:"connected"`
	// Snapshot は、最後に読めた snapshot (/v1/events と同じ形)。1 度も読めていなければ null。
	// つながらなくなっても、最後のものを残す (Connected で見分ける)。
	Snapshot json.RawMessage `json:"snapshot"`
}

// PeerList は PeersPath の本文。
type PeerList struct {
	// Peers は名簿の仲間 (自分を含めない)。マシン ID の順。無いときも null ではなく空の配列にする。
	Peers []PeerEntry `json:"peers"`
}

// PeerEntry は名簿の仲間 1 台。
type PeerEntry struct {
	// ID は仲間のマシン ID。
	ID string `json:"id"`
	// URL は、この Mac が仲間の別の端末向けの待ち受けを読むときの根 (例: "http://192.0.2.12:27625/")。
	URL string `json:"url"`
	// Connected は、この Mac がいま仲間の状態を読めているか。名簿を受け取った側は、true のものだけを使う
	// (止まった仲間を、名簿の交換で生き返らせない)。
	Connected bool `json:"connected"`
}
