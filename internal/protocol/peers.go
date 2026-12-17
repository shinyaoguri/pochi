package protocol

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
)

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
