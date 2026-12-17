//go:build !unix

package main

import (
	"context"
	"errors"
	"io"

	"github.com/shinyaoguri/pochi/internal/service"
)

// rootOwnedFile は unix 以外では所有者を確かめられないので、常に false を返す (chown しない側に倒す)。
func rootOwnedFile(string) bool { return false }

// execAs は unix 以外ではユーザーを切り替えられない。pochi の対象は macOS だけで、これはビルドを通すためのスタブ。
func execAs(service.Layout) func(ctx context.Context, username string, argv []string, stdout, stderr io.Writer) error {
	return func(context.Context, string, []string, io.Writer, io.Writer) error {
		return errors.New("この OS ではユーザーを切り替えられない")
	}
}

// execAsWithInput も、unix 以外ではビルドを通すためのスタブ。
func execAsWithInput(service.Layout) func(ctx context.Context, username string, argv []string, stdin io.Reader, stdout, stderr io.Writer) error {
	return func(context.Context, string, []string, io.Reader, io.Writer, io.Writer) error {
		return errors.New("この OS ではユーザーを切り替えられない")
	}
}
