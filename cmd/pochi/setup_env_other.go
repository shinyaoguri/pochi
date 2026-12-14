//go:build !unix

package main

import (
	"context"
	"errors"
	"io"
	"os"
)

// 以下は unix 以外でビルドを通すためのスタブ。pochi の対象は macOS だけで、setup はその前に macOS 以外を断る。

func runAsUser(context.Context, string, string, []string, []string, io.Writer) error {
	return errors.New("この OS ではユーザーを切り替えられない")
}

func fileOwner(string) (string, error) {
	return "", errors.New("この OS では所有者を読めない")
}

func createNew(string) (*os.File, error) { return nil, errors.New("この OS では作れない") }
