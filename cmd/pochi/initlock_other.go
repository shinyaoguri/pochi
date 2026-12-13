//go:build !(darwin || linux)

package main

import "errors"

// lockFile は、darwin と linux 以外では鍵を取れない (init はその前に macOS 以外を断る)。
func lockFile(string) (func(), error) {
	return nil, errors.New("この OS では排他の鍵を取れない")
}
