// Package ghapp は、そのマシン専用の GitHub App を manifest フローで作る (`pochi app create`)。
//
// 流れは docs/decisions/0015 を参照。ローカルに一時的な HTTP サーバーを立て、manifest を GitHub へ POST する
// フォームをブラウザで開かせ、戻ってきた code を App の情報と交換する。続けてインストール画面へ送り、
// setup URL に戻ってきたインストール ID を受け取る。
//
// GitHub・ブラウザ・秘密鍵の保存先は Options で差し替えられる。秘密鍵の保管そのものは #5 の担当で、
// このパッケージは KeySaver に渡すところまでを受け持つ。
package ghapp

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// HomepageURL は manifest の url (App のホームページ) に入れる URL。
const HomepageURL = "https://github.com/shinyaoguri/pochi"

// maxAppNameLen は GitHub App の名前の上限 (GitHub の登録画面の制約)。
const maxAppNameLen = 34

// Manifest は GitHub App manifest (フォームの manifest 欄に JSON で入れる)。
// 使う項目だけを持つ。
type Manifest struct {
	Name           string            `json:"name"`
	URL            string            `json:"url"`
	Description    string            `json:"description"`
	Public         bool              `json:"public"`
	RedirectURL    string            `json:"redirect_url"`
	SetupURL       string            `json:"setup_url"`
	HookAttributes HookAttributes    `json:"hook_attributes"`
	Permissions    map[string]string `json:"default_permissions"`
	Events         []string          `json:"default_events"`
}

// HookAttributes は webhook の設定。pochi は webhook を使わないので、必ず Active を false にする。
type HookAttributes struct {
	URL    string `json:"url"`
	Active bool   `json:"active"`
}

// Permissions は App に求める権限を返す。この 3 つだけにする (docs/decisions/0010)。
// 足すときは ADR を書く。
func Permissions() map[string]string {
	return map[string]string{
		// 設定リポジトリを読む
		"contents": "read",
		// ジョブ情報を補完する
		"actions": "read",
		// org 単位のランナーを登録・削除する
		"organization_self_hosted_runners": "write",
	}
}

// NewManifest は、そのマシンの App の manifest を作る。redirectURL と setupURL はローカルのサーバーの URL。
func NewManifest(name, redirectURL, setupURL string) Manifest {
	return Manifest{
		Name:        name,
		URL:         HomepageURL,
		Description: "pochi がこのマシンのセルフホストランナーを管理するための App",
		// 作った organization だけがインストールできる
		Public:      false,
		RedirectURL: redirectURL,
		SetupURL:    setupURL,
		// webhook は使わない。url は項目として必須なので入れるが、active が false なので何も届かない
		HookAttributes: HookAttributes{URL: HomepageURL, Active: false},
		Permissions:    Permissions(),
		// nil だと JSON で null になるので、空の配列にする
		Events: []string{},
	}
}

var (
	// org は GitHub の organization 名の形 (英数字とハイフン。先頭と末尾は英数字。39 文字まで)。
	orgPattern = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,37}[A-Za-z0-9])?$`)
	// マシン ID はランナー名と App 名に使う (docs/design/config-repo.md)。小文字の英数字とハイフンだけにする。
	machineIDPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)
	// App 名に使える文字。GitHub は空白なども許すが、pochi が作る名前はこの範囲に収める。
	appNamePattern = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9 ._-]*[A-Za-z0-9])?$`)
)

// ErrInvalidInput は org・マシン ID・App 名の形が正しくないときのエラー。
var ErrInvalidInput = errors.New("ghapp: 入力が正しくない")

// AppName は App の名前を決める。name が空なら `pochi-<org>-<マシン ID>` にする。
// App の名前は GitHub 全体で重なれないので、organization の名前も入れる (docs/decisions/0015)。
func AppName(org, machineID, name string) (string, error) {
	if !orgPattern.MatchString(org) {
		return "", fmt.Errorf("%w: organization 名 %q", ErrInvalidInput, org)
	}
	if !machineIDPattern.MatchString(machineID) {
		return "", fmt.Errorf("%w: マシン ID %q (小文字の英数字とハイフンだけ)", ErrInvalidInput, machineID)
	}
	if name == "" {
		name = "pochi-" + org + "-" + machineID
		if len(name) > maxAppNameLen {
			return "", fmt.Errorf("%w: App 名 %q が %d 文字を超える。--name で短い名前を指定する (マシン ID を含めること)",
				ErrInvalidInput, name, maxAppNameLen)
		}
		return name, nil
	}
	if len(name) > maxAppNameLen {
		return "", fmt.Errorf("%w: App 名 %q が %d 文字を超える", ErrInvalidInput, name, maxAppNameLen)
	}
	if !appNamePattern.MatchString(name) {
		return "", fmt.Errorf("%w: App 名 %q", ErrInvalidInput, name)
	}
	// organization に App がマシンの数だけ並ぶので、名前で見分けられるようにする (docs/decisions/0011)
	if !strings.Contains(name, machineID) {
		return "", fmt.Errorf("%w: App 名 %q にマシン ID %q が入っていない", ErrInvalidInput, name, machineID)
	}
	return name, nil
}
