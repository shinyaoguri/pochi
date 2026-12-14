package state

import "testing"

// 一時的な確認用 (取り消す): テストが落ちても、カバレッジのレポートが出たうえでジョブが落ちるか
func TestTmpIntentionalFailure(t *testing.T) {
	t.Fatal("一時的にわざと落とす")
}
