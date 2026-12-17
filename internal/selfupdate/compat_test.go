package selfupdate

import "testing"

func TestCompatRoundTrip(t *testing.T) {
	c := Compat{JobClean: []int{1, 2}}
	if got := c.String(); got != `{"jobClean":[1,2]}` {
		t.Fatalf("String = %s", got)
	}
	back, err := ParseCompat(c.String() + "\n")
	if err != nil || !back.SafeDuringJobs(c) || !c.SafeDuringJobs(back) {
		t.Fatalf("読み直し = %+v, %v", back, err)
	}
}

func TestParseCompatRejects(t *testing.T) {
	for _, out := range []string{"", "pochi update: 未知のサブコマンド", `{"jobClean":"1"}`} {
		if c, err := ParseCompat(out); err == nil {
			t.Errorf("ParseCompat(%q) = %+v、誤りでない", out, c)
		}
	}
}

// ジョブの実行中に入れてよい = 取り出した版が、いまの版の受け付ける形を全部受け付ける (docs/decisions/0061)。
func TestSafeDuringJobs(t *testing.T) {
	for name, tc := range map[string]struct {
		next, cur []int
		want      bool
	}{
		"同じ形":            {[]int{1}, []int{1}, true},
		"新しい形を足した":       {[]int{1, 2}, []int{1}, true},
		"古い形を外した":        {[]int{2}, []int{1}, false},
		"いまの版の形の一部が無い":   {[]int{2}, []int{1, 2}, false},
		"取り出した版が何も名乗らない": {nil, []int{1}, false},
		"いまの版が何も名乗らない":   {[]int{1}, nil, false},
		"空と空":            {nil, nil, false},
	} {
		if got := (Compat{JobClean: tc.next}).SafeDuringJobs(Compat{JobClean: tc.cur}); got != tc.want {
			t.Errorf("%s: SafeDuringJobs = %v", name, got)
		}
	}
}
