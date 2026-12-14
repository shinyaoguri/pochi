// Package envsetup は、ランナーの標準環境 (internal/runnerenv の「標準で提供」と、管理者が選んだ道具) を、
// `pochi setup` が揃える部分 (docs/decisions/0044)。
//
// 調べる (Inspect) と揃える (Apply) を分ける。調べるのは読むだけで、sudo を付けない計画の表示にも使う。
// 揃えるときに使うインストール元は決まったものだけにする: Command Line Tools は Apple のインストール画面、
// Homebrew は公式の署名付き pkg、そのほかは Homebrew の formula・cask (名前は runnerenv の表にだけある)。
// Homebrew は管理者の持ち物なので、brew は Homebrew の持ち主 (= sudo した管理者) として動かし、root では動かさない。
// 設定リポジトリやワークフローに書かれたものは、何も読まない。
//
// マシンに触るのは Machine の向こうだけなので、Linux でもテストできる。
package envsetup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"slices"
	"strings"
	"time"

	"github.com/shinyaoguri/pochi/internal/runnerenv"
)

// Machine は、envsetup がマシンに触る境界。
type Machine interface {
	// Run は argv を、いまのユーザー (揃えるときは root) として、決まった環境で実行し、標準出力と標準エラーを合わせたものと
	// 終了コードを返す。err は起動できなかったときだけ。
	Run(ctx context.Context, argv []string) (out string, code int, err error)
	// RunAs は argv を admin として、env だけを環境にして実行し、出力を out へ流す。0 以外で終われば誤り。
	RunAs(ctx context.Context, admin Admin, argv, env []string, out io.Writer) error
	// Stat はリンクをたどって path を調べる (os.Stat)。
	Stat(path string) (fs.FileInfo, error)
	// Owner は path (リンクはたどらない) の所有者のユーザー名を返す。
	Owner(path string) (string, error)
	// Download は url を取り、path に新しく書く。
	Download(ctx context.Context, url, path string) error
	// TempDir は root だけが入れる一時ディレクトリを作る。
	TempDir() (string, error)
	// RemoveAll は path を消す。
	RemoveAll(path string) error
	// CreateExclusive は path に data を、root の所有・0600 で新しく書く。既にあれば fs.ErrExist (中身には触らない)。
	// リンクはたどらない。
	CreateExclusive(path string, data []byte) error
	// Now と Sleep は時計。Sleep は ctx が終われば ctx の誤りを返す。
	Now() time.Time
	Sleep(ctx context.Context, d time.Duration) error
}

// Admin は sudo した管理者 (SUDO_USER)。Command Line Tools の画面を出す相手で、Homebrew の持ち主になる。
type Admin struct {
	Name string
	Home string
}

// State は項目 1 つの状態。
type State int

const (
	// Missing は入っていない。
	Missing State = iota
	// Present は入っていて、ジョブの PATH から使える。
	Present
	// Unknown は調べられなかった。入れもせず、完了にもしない。
	Unknown
)

// Status は項目 1 つを調べた結果。
type Status struct {
	Item  runnerenv.Item
	State State
	// Detail は、あれば見つけた場所、無ければ無いもの、分からなければその理由。
	Detail string
}

// Inventory は、揃える対象を調べた結果。並びは runnerenv.Items の順 (揃える順)。
type Inventory struct {
	Items []Status
	// Brew は見つけた brew の場所 (無ければ空)。BrewOwner はその持ち主。
	Brew, BrewOwner string
}

// Done は、全部が入っているか。
func (inv Inventory) Done() bool {
	for _, s := range inv.Items {
		if s.State != Present {
			return false
		}
	}
	return true
}

// Targets は、揃える対象の項目を返す: 「標準で提供」と、tools で選んだもの (runnerenv.Items の順)。
// tools に選べない ID があれば誤り。
func Targets(tools []runnerenv.ID) ([]runnerenv.Item, error) {
	for _, id := range tools {
		it, ok := runnerenv.Lookup(id)
		if !ok {
			return nil, fmt.Errorf("道具 %q を知らない (選べるのは %s)", id, strings.Join(selectable(), "・"))
		}
		if !it.Selectable() {
			return nil, fmt.Errorf("道具 %q は選べない (選べるのは %s)", id, strings.Join(selectable(), "・"))
		}
	}
	var items []runnerenv.Item
	for _, it := range runnerenv.Items {
		if it.Class == runnerenv.Standard || slices.Contains(tools, it.ID) {
			items = append(items, it)
		}
	}
	return items, nil
}

func selectable() []string {
	var ids []string
	for _, it := range runnerenv.Items {
		if it.Selectable() {
			ids = append(ids, string(it.ID))
		}
	}
	return ids
}

// ParseTools は `--tools` の値 (`,` 区切り) を ID の列にする。空なら何も選ばない。重なりは 1 つにまとめる。
func ParseTools(s string) ([]runnerenv.ID, error) {
	var ids []runnerenv.ID
	for _, part := range strings.Split(s, ",") {
		id := runnerenv.ID(strings.TrimSpace(part))
		if id == "" || slices.Contains(ids, id) {
			continue
		}
		ids = append(ids, id)
	}
	if _, err := Targets(ids); err != nil {
		return nil, err
	}
	return ids, nil
}

// Setup は、揃える 1 回分の設定。
type Setup struct {
	Machine Machine
	// Path はジョブの PATH (service.JobPath)。「入っているか」はこの PATH で探す。
	Path string
	// Tools は管理者が選んだ道具。
	Tools []runnerenv.ID
	// CLTTimeout は、Command Line Tools のインストール画面を出してから入り終わるまで待つ長さ。
	CLTTimeout time.Duration
	// Out は進み具合の表示先。
	Out io.Writer
}

// Inspect は、揃える対象を調べる。何も変えない。
func (s *Setup) Inspect(ctx context.Context) (Inventory, error) {
	items, err := Targets(s.Tools)
	if err != nil {
		return Inventory{}, err
	}
	var inv Inventory
	if brew, ok := runnerenv.Find("brew", s.Path, s.Machine.Stat); ok {
		inv.Brew = brew
		if owner, err := s.Machine.Owner(brew); err == nil {
			inv.BrewOwner = owner
		}
	}
	for _, it := range items {
		inv.Items = append(inv.Items, s.inspect(ctx, it))
	}
	return inv, nil
}

func (s *Setup) inspect(ctx context.Context, it runnerenv.Item) Status {
	if it.Provision.Kind == runnerenv.ProvisionCLT {
		return s.inspectCLT(ctx, it)
	}
	var found, missing []string
	for _, c := range it.Commands {
		if p, ok := runnerenv.Find(c, s.Path, s.Machine.Stat); ok {
			found = append(found, p)
		} else {
			missing = append(missing, c)
		}
	}
	if len(missing) > 0 {
		return Status{Item: it, State: Missing, Detail: strings.Join(missing, "・") + " が無い"}
	}
	return Status{Item: it, State: Present, Detail: strings.Join(found, "・")}
}

// Action は、入っていない項目 1 つに行うこと。
type Action struct {
	Item runnerenv.Item
	// Desc は計画として見せる説明。
	Desc string
}

// Plan は、inv の入っていない項目に行うことを、揃える順に返す。admin は brew を動かす相手 (計画の表示用。空でもよい)。
func Plan(inv Inventory, admin string) []Action {
	if admin == "" {
		admin = "SUDO_USER"
	}
	var actions []Action
	for _, st := range inv.Items {
		if st.State == Present {
			continue
		}
		it := st.Item
		var desc string
		switch {
		case st.State == Unknown:
			desc = "調べられないので入れない (" + st.Detail + ")"
		case it.Provision.Kind == runnerenv.ProvisionCLT:
			desc = "Apple のインストール画面 (xcode-select --install) を " + admin + " の画面に出し、入り終わるのを待つ"
		case it.Provision.Kind == runnerenv.ProvisionHomebrewPkg:
			desc = "Homebrew の公式の pkg (" + HomebrewPkgURL + ") を取り、署名を確かめてから入れる (持ち主は " + admin + ")"
		case it.Provision.Kind == runnerenv.ProvisionBrew:
			desc = "brew install " + it.Provision.Package + " (" + admin + " として)"
		case it.Provision.Kind == runnerenv.ProvisionBrewCask:
			desc = "brew install --cask " + it.Provision.Package + " (" + admin + " として)"
		default:
			desc = "pochi は入れない。管理者が入れる: " + manualHint(it.ID)
		}
		actions = append(actions, Action{Item: it, Desc: desc})
	}
	return actions
}

// manualHint は、pochi が入れない項目の入れ方。
func manualHint(id runnerenv.ID) string {
	switch id {
	case "xcode":
		return "App Store か Apple Developer から Xcode を入れ、sudo xcodebuild -license accept と sudo xcodebuild -runFirstLaunch を行う"
	case "tex":
		return "MacTeX か BasicTeX を入れる (/Library/TeX/texbin に latexmk・lualatex が置かれる)"
	}
	return "入れ方は docs/design/runner-environment.md の表を参照"
}

// Incomplete は、揃え終わらなかったこと。Reason は何が足りないか、Next は管理者が次にすること。
// どちらのときも、済んだものはそのままなので、同じコマンドをやり直せば続きから進む。
type Incomplete struct {
	Reason string
	Next   []string
}

func (e *Incomplete) Error() string { return e.Reason }

// Apply は、inv の入っていない項目を揃え、揃えたあとで調べ直す。admin は sudo した管理者 (Name が空なら、管理者が要る操作はできない)。
// 全部が入れば nil。足りないものが残れば *Incomplete (理由と次にすること) を返す。
func (s *Setup) Apply(ctx context.Context, inv Inventory, admin Admin) error {
	var pending []string
	for _, st := range inv.Items {
		if st.State == Present {
			continue
		}
		it := st.Item
		if st.State == Unknown {
			return &Incomplete{Reason: fmt.Sprintf("%s が入っているかを調べられません (%s)", it.Name, st.Detail),
				Next: []string{"表示された理由を直してから、同じコマンドをやり直す"}}
		}
		if it.Provision.Kind == runnerenv.ProvisionManual {
			pending = append(pending, fmt.Sprintf("%s: %s", it.Name, manualHint(it.ID)))
			continue
		}
		if admin.Name == "" {
			return &Incomplete{Reason: fmt.Sprintf("%s を入れるには、sudo した管理者が要ります (SUDO_USER が無い)", it.Name),
				Next: []string{"root のシェルからでなく、管理者のアカウントで sudo pochi setup を実行する"}}
		}
		var err error
		switch it.Provision.Kind {
		case runnerenv.ProvisionCLT:
			err = s.installCLT(ctx, it, admin)
		case runnerenv.ProvisionHomebrewPkg:
			err = s.installHomebrew(ctx, admin)
			if err == nil {
				// 後の brew install のために、入った brew と持ち主を調べ直す
				var again Inventory
				if again, err = s.Inspect(ctx); err == nil {
					inv.Brew, inv.BrewOwner = again.Brew, again.BrewOwner
				}
			}
		case runnerenv.ProvisionBrew, runnerenv.ProvisionBrewCask:
			err = s.brewInstall(ctx, it, inv, admin)
		default:
			err = fmt.Errorf("%s の揃え方 %q を知らない", it.ID, it.Provision.Kind)
		}
		if err != nil {
			return err
		}
	}

	after, err := s.Inspect(ctx)
	if err != nil {
		return err
	}
	var missing []string
	for _, st := range after.Items {
		if st.State != Present {
			missing = append(missing, fmt.Sprintf("%s (%s)", st.Item.Name, st.Detail))
		}
	}
	if len(missing) == 0 {
		return nil
	}
	next := pending
	if len(next) == 0 {
		next = []string{"上の表示を確かめてから、同じコマンドをやり直す"}
	}
	return &Incomplete{Reason: "まだ入っていないものがあります: " + strings.Join(missing, "、"), Next: next}
}

// IsIncomplete は、err が揃え終わらなかったこと (*Incomplete) かを返す。
func IsIncomplete(err error) (*Incomplete, bool) {
	var inc *Incomplete
	ok := errors.As(err, &inc)
	return inc, ok
}
