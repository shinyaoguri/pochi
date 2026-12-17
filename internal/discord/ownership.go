// Package discord は、同じ Bot を使う Mac のうち、どの Mac が投稿を更新するかを決める。
package discord

import (
	"encoding/base64"
	"encoding/binary"
	"time"
)

// runKey は再実行しても変わらない。試行番号と担当は投稿の中で更新する。
type runKey struct{ Repo, ID int64 }

// nonce は Discord の 25 文字以内に 2 つの ID をそのまま収める (22 文字)。
// 同じ Bot の直近の投稿にだけ効く。過去の投稿の検索には marker を使う。
func (k runKey) nonce() string {
	var b [16]byte
	binary.BigEndian.PutUint64(b[:8], uint64(k.Repo))
	binary.BigEndian.PutUint64(b[8:], uint64(k.ID))
	return base64.RawURLEncoding.EncodeToString(b[:])
}

type destination struct {
	Bot, Thread string
	Run         runKey
}

type marker struct {
	Run     runKey
	Attempt int
	Owner   string
}

type message struct {
	ID, Author, Thread string
	Mark               marker
}

// lookup は保存した ID での取得、または履歴の探索結果。
// Complete は履歴を読めることと必要な範囲をたどり切ったことの両方を確認したときだけ。
// Pending は作成を試みたが、まだその成否が分からない状態 (再起動をまたいで保持する)。
type lookup struct {
	KnownID           string
	Pending, Complete bool
	Messages          []message
}

// find の ok は「この 1 件」または「作ってよい」と分かったときだけ true。
// ID 指定で読めなかったり、複数あったりしても、空きと取り違えない。
func (d destination) find(l lookup) (m message, ok bool) {
	if l.KnownID == "" && !l.Complete {
		return message{}, false
	}
	for _, p := range l.Messages {
		if p.Thread != d.Thread || p.Author != d.Bot || p.Mark.Run != d.Run {
			continue
		}
		if m.ID != "" || p.ID == "" || p.Mark.Attempt < 1 || p.Mark.Owner == "" {
			return message{}, false
		}
		m = p
	}
	if l.KnownID != "" {
		return m, m.ID == l.KnownID
	}
	return m, m.ID != "" || !l.Pending
}

// candidate は当該試行で、連携対象の Mac に割り当てられたジョブ。
// GitHub が返す開始時刻とジョブ ID を使う。各 Mac の hook の到着順は比べない。
type candidate struct {
	ID      int64
	Started time.Time
	Machine string
}

type attempt struct {
	Run        runKey
	Number     int
	Candidates []candidate
}

// first は再実行の担当。全台が同じ候補を見れば、一覧の順序が違っても一致する。
func (a attempt) first() string {
	var first candidate
	for _, j := range a.Candidates {
		if j.ID <= 0 || j.Started.IsZero() || j.Machine == "" {
			return ""
		}
		if first.ID == 0 || j.Started.Before(first.Started) || (j.Started.Equal(first.Started) && j.ID < first.ID) {
			first = j
		}
	}
	return first.Machine
}

type action string

const (
	hold   action = "hold" // 判定できない。書かずに再確認
	skip   action = "skip" // 他の Mac の担当、または古い試行
	create action = "create"
	edit   action = "edit"
)

type creation struct {
	Mark         marker
	Nonce        string
	EnforceNonce bool
}

// creation は create のときだけ使う。全台が同じ nonce で重複抑制を指定する。
func (d decision) creation() creation {
	return creation{Mark: d.Mark, Nonce: d.Mark.Run.nonce(), EnforceNonce: true}
}

type decision struct {
	Action action
	ID     string // edit の対象
	Mark   marker
}

// decide は観測した試行と、書き込み直前の GitHub・Discord の情報を照合する。
// 作成後も、実際に返った投稿を照合してから担当を引き受ける (ADR-0066)。
func (d destination) decide(self string, observed int, latest attempt, found lookup) decision {
	if self == "" || d.Bot == "" || d.Thread == "" || d.Run.Repo <= 0 || d.Run.ID <= 0 || observed < 1 {
		return decision{Action: hold}
	}
	if latest.Run != d.Run || latest.Number < observed {
		return decision{Action: hold}
	}
	if latest.Number > observed {
		return decision{Action: skip}
	}
	post, ok := d.find(found)
	if !ok {
		return decision{Action: hold}
	}
	if post.Mark.Attempt > observed {
		return decision{Action: skip}
	}
	owner := self
	if observed > 1 {
		// すでに編集済みでも計算し直す。割り当ての反映がずれていたときに収束させる。
		owner = latest.first()
	} else if post.ID != "" {
		owner = post.Mark.Owner
	}
	if owner == "" {
		return decision{Action: hold}
	}
	if owner != self {
		return decision{Action: skip}
	}
	mark := marker{d.Run, observed, self}
	if post.ID == "" {
		return decision{Action: create, Mark: mark}
	}
	return decision{Action: edit, ID: post.ID, Mark: mark}
}
