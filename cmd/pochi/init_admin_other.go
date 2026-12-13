//go:build !unix

package main

import (
	"context"
	"errors"
	"os/user"
)

// runAsAdmin は unix 以外ではユーザーを切り替えられない。pochi の対象は macOS だけで、これはビルドを通すためのスタブ。
func runAsAdmin(context.Context, *user.User, []string) ([]byte, error) {
	return nil, errors.New("この OS ではユーザーを切り替えられない")
}
