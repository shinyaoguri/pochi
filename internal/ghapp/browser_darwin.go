//go:build darwin

package ghapp

import (
	"fmt"
	"os/exec"
)

// OpenBrowser は URL を既定のブラウザで開く (macOS の open コマンド)。
func OpenBrowser(url string) error {
	if out, err := exec.Command("/usr/bin/open", url).CombinedOutput(); err != nil {
		return fmt.Errorf("open: %w: %s", err, out)
	}
	return nil
}
