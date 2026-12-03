//go:build !darwin

package ghapp

import "errors"

// OpenBrowser は darwin 以外では開かずにエラーを返す。pochi の対象は macOS だけで、これは Linux で
// ビルド・テストするためのスタブ。Create は URL を出力するので、手で開けば先へ進める。
func OpenBrowser(string) error {
	return errors.New("ghapp: この OS ではブラウザを開けない")
}
