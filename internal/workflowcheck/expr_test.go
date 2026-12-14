package workflowcheck

import "testing"

func TestEvalCondition(t *testing.T) {
	tests := []struct {
		expr string
		want tri
		os   bool
	}{
		{"runner.os == 'Linux'", triFalse, true},
		{"${{ runner.os == 'macOS' }}", triTrue, true},
		{"runner.os == 'macos'", triTrue, true}, // 文字列は大文字と小文字を区別しない
		{"runner.os != 'Linux'", triTrue, true},
		{"runner.arch == 'X64'", triFalse, true},
		{"startsWith(runner.os, 'Win')", triFalse, true},
		{"contains(runner.os, 'mac')", triTrue, true},
		{"runner.os == 'Linux' && github.event_name == 'push'", triFalse, true},
		{"runner.os == 'Linux' || github.event_name == 'push'", triUnknown, true},
		{"runner.os == 'macOS' || github.event_name == 'push'", triTrue, true},
		{"!(runner.os == 'Linux')", triTrue, true},
		{"github.event_name == 'push'", triUnknown, false},
		{"always() && runner['os'] == 'Windows'", triFalse, true},
		{"matrix.os == 'ubuntu-latest'", triUnknown, true},
		{"success()", triTrue, false},
		{"failure()", triUnknown, false},
		{"true", triTrue, false},
		{"0 == false", triTrue, false}, // 型が違えば数にして比べる
		{"github.ref == 'refs/heads/main' && steps.x.outputs.y > 1", triUnknown, false},
	}
	for _, tt := range tests {
		r, err := evalCondition(tt.expr)
		if err != nil {
			t.Errorf("%q: %v", tt.expr, err)
			continue
		}
		if r.value != tt.want || r.osRelated != tt.os {
			t.Errorf("%q = (%v, os=%v), want (%v, os=%v)", tt.expr, r.value, r.osRelated, tt.want, tt.os)
		}
	}
}

func TestEvalConditionErrors(t *testing.T) {
	for _, s := range []string{"runner.os == 'Linux", "(runner.os == 'x'", "a ==", "${{ a }} && ${{ b }}", "a $ b"} {
		if _, err := evalCondition(s); err == nil {
			t.Errorf("%q が誤りにならない", s)
		}
	}
}
