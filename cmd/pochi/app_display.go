package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/shinyaoguri/pochi/internal/machine"
	"github.com/shinyaoguri/pochi/internal/service"
)

// システム設定で新しい標準ユーザーを作る際の一時的なフルネーム。
// パスワードは OS だけが受け取る。既存アカウントには印を発行しない。
var enrollmentName = regexp.MustCompile(`^pochi-[0-9a-f]{16}$`)

func displayEnrollment(path string, s service.DisplayUserState) (string, error) {
	if s.Admin {
		return "", service.ErrDisplayUserNotOurs
	}
	if s.Ours() {
		return "", nil
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) && !s.Exists() {
		var nonce [8]byte
		rand.Read(nonce[:])
		name := "pochi-" + hex.EncodeToString(nonce[:])
		file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return "", err
		}
		_, err = file.WriteString(name)
		return name, errors.Join(err, file.Close())
	}
	if err != nil || !enrollmentName.Match(data) {
		return "", service.ErrDisplayUserNotOurs
	}
	if !s.Exists() {
		return string(data), nil
	}
	uid, ok := s.UID()
	if !ok || uid < 501 || !slices.Equal(s.Record.Attr("RecordName"), []string{service.DisplayUserName}) ||
		!slices.Equal(s.Record.Attr("RealName"), []string{string(data)}) || len(s.Record.Attr("Comment")) != 0 {
		return "", service.ErrDisplayUserNotOurs
	}
	return "", nil
}

// runAppDisplay はランナーの確認が済んでから、表示だけを設定する。再試行ではランナーに触れない。
func runAppDisplay(args []string, out io.Writer) int {
	if runtime.GOOS != "darwin" || os.Geteuid() != 0 || len(args) != 1 {
		return exitError
	}
	layout := service.DefaultLayout()
	unlock, err := lockFile(layout.SetupLockFile)
	if err != nil {
		return exitError
	}
	defer unlock()
	saved, err := machine.Load(layout.MachineFile)
	if err != nil || !strings.EqualFold(args[0], saved.Org) {
		return exitError
	}
	src, err := os.Executable()
	if err != nil || service.CheckSudoersBinary(layout.BinPath) != nil || !appCanInstall(src, layout.BinPath) {
		return exitError
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	m := service.Manager{Layout: layout, Cmd: service.ExecCommander{}}
	state, err := m.ReadDisplayUser(ctx)
	if err != nil {
		return exitError
	}
	const marker = "/private/var/root/.pochi-display-enrollment"
	name, err := displayEnrollment(marker, state)
	if err != nil {
		return exitError
	}
	if name != "" {
		fmt.Fprintln(out, name)
		return exitOK
	}
	if !state.Ours() {
		const record = "/Users/" + service.DisplayUserName
		// -create は消えたレコードを作ってしまう。直前に同じ標準ユーザーかを確かめ直す。
		// 先に印を付け、名前を整える前に中断しても display-user から再開できるようにする。
		latest, err := m.ReadDisplayUser(ctx)
		if err != nil || !latest.Exists() || latest.Ours() ||
			!slices.Equal(state.Record.Attr("GeneratedUID"), latest.Record.Attr("GeneratedUID")) ||
			len(latest.Record.Attr("GeneratedUID")) != 1 {
			return exitError
		}
		if _, err := displayEnrollment(marker, latest); err != nil {
			return exitError
		}
		if _, err := m.Cmd.Run(ctx, []string{"/usr/bin/dscl", ".", "-create", record, "Comment", service.DisplayUserMarker}); err != nil {
			return exitError
		}
		if _, err := m.Cmd.Run(ctx, []string{"/usr/bin/dscl", ".", "-change", record, "RealName", state.Record.Attr("RealName")[0], service.DisplayUserRealName}); err != nil {
			return exitError
		}
	}
	if err := os.Remove(marker); err != nil && !errors.Is(err, os.ErrNotExist) {
		return exitError
	}
	if err := runInteractive(ctx, []string{layout.BinPath, "display-user", "on"}, io.Discard, io.Discard); err != nil {
		return exitError
	}
	return exitOK
}
