package runner

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/shinyaoguri/pochi/internal/config"
	"github.com/shinyaoguri/pochi/internal/service"
)

// Switcher は、隠しサブコマンド `pochi runner-user <args>` を、ランナーのユーザーとして実行する境界 (docs/decisions/0036)。
// stdin を標準入力に渡し、標準出力を返す。トークンは標準入力で渡し、argv には載せない。
//
// 実物は、エージェントのユーザーから sudo で切り替えるもの (reconcile.SudoRunnerUser)。
type Switcher interface {
	Run(ctx context.Context, args []string, stdin []byte) ([]byte, error)
}

// `pochi runner-user` の操作。argv は `runner-user add`・`runner-user remove <名前>`・`runner-user forget <名前>` の 3 つの形だけで、
// sudoers の規則 (service.SudoersContent) もこの形だけを許す。
const (
	SwitchAdd    = "add"
	SwitchRemove = "remove"
	SwitchForget = "forget"
	// SwitchProbe は `runner-user probe <名前> [道具...]`。ランナーのジョブの環境を確かめる (docs/decisions/0044)。
	// root の pochi setup だけが起こす。sudoers には足さない (エージェントからは呼べない)。
	SwitchProbe = "probe"
)

// AddRequest は `pochi runner-user add` に標準入力で渡す、作るランナーの指定と登録トークン。
type AddRequest struct {
	MachineID string   `json:"machine_id"`
	Scope     string   `json:"scope"`
	Group     string   `json:"group"`
	Labels    []string `json:"labels"`
	Token     string   `json:"token"`
	// Tools は管理者が選んだ道具 (マシン側の設定の tools)。登録の前の確認で、標準の道具に加えて起動を確かめる。
	Tools []string `json:"tools,omitempty"`
}

// Spec は r のランナーの指定。
func (r AddRequest) Spec() Spec {
	return Spec{MachineID: r.MachineID, Scope: config.Scope(r.Scope), Group: r.Group, Labels: r.Labels}
}

// ReadAddRequest は標準入力 r から AddRequest を読む。
func ReadAddRequest(r io.Reader) (AddRequest, error) {
	var req AddRequest
	dec := json.NewDecoder(io.LimitReader(r, 64<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		return AddRequest{}, fmt.Errorf("runner: 標準入力の指定を読めない: %w", err)
	}
	if req.Token == "" {
		return AddRequest{}, errors.New("runner: 標準入力の指定に登録トークンが無い")
	}
	return req, nil
}

// ReadToken は標準入力 r から、1 行のトークン (`pochi runner-user remove` の削除トークン) を読む。
func ReadToken(r io.Reader) (string, error) {
	line, err := bufio.NewReader(io.LimitReader(r, 4<<10)).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", fmt.Errorf("runner: 標準入力のトークンを読めない: %w", err)
	}
	token := strings.TrimSpace(line)
	if token == "" {
		return "", errors.New("runner: 標準入力にトークンが無い")
	}
	return token, nil
}

// switchAdd は、ランナーのユーザーとして AddLocal を行い、作ったランナーの名前を返す。
func (m *Manager) switchAdd(ctx context.Context, spec Spec, token string) (string, error) {
	data, err := json.Marshal(AddRequest{
		MachineID: spec.MachineID, Scope: string(spec.Scope), Group: spec.Group, Labels: spec.Labels, Token: token, Tools: m.Tools,
	})
	if err != nil {
		return "", err
	}
	out, err := m.AsRunner.Run(ctx, []string{service.RunnerUserCommand, SwitchAdd}, data)
	if err != nil {
		return "", fmt.Errorf("runner: ランナーのユーザーとして導入できない: %w", err)
	}
	name := strings.TrimSpace(string(out))
	if !service.ManagedRunnerName(name) {
		return "", fmt.Errorf("runner: ランナーのユーザーとしての導入が、ランナー名でないもの %q を返した", name)
	}
	return name, nil
}

// switchRemove は、ランナーのユーザーとして RemoveLocal を行う。登録を解除するときは、削除トークンをここで取って渡す。
func (m *Manager) switchRemove(ctx context.Context, inst Instance, unregister bool) error {
	verb, stdin := SwitchForget, []byte(nil)
	// 登録が済んでいない作りかけは、解除するものが無い (RemoveLocal と同じ)
	if unregister && inst.Registered {
		token, err := m.instanceToken(ctx, inst)
		if err != nil {
			return err
		}
		verb, stdin = SwitchRemove, []byte(token+"\n")
	}
	if _, err := m.AsRunner.Run(ctx, []string{service.RunnerUserCommand, verb, inst.Name}, stdin); err != nil {
		return fmt.Errorf("runner: ランナーのユーザーとして %s を消せない: %w", inst.Name, err)
	}
	return nil
}
