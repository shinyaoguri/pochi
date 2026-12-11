package service

import (
	"context"
	"reflect"
	"strings"
	"testing"
)

func TestParseIDs(t *testing.T) {
	got, err := ParseIDs([]byte("_oahd                    441\nroot  0\n\nnobody\t-2\n"))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int{"_oahd": 441, "root": 0, "nobody": -2}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ParseIDs = %v, want %v", got, want)
	}
	if got, err := ParseIDs(nil); err != nil || len(got) != 0 {
		t.Errorf("空の出力: %v, %v", got, err)
	}
	for _, bad := range []string{"name", "name abc", "a b 1"} {
		if _, err := ParseIDs([]byte(bad)); err == nil {
			t.Errorf("ParseIDs(%q) が誤りにならない", bad)
		}
	}
}

func TestPlanUser(t *testing.T) {
	l := DefaultLayout()
	tests := []struct {
		name    string
		users   map[string]int
		groups  map[string]int
		want    []string // 空なら何もしない
		wantErr string
	}{
		{
			name:   "どちらも無ければ、同じ番号でグループとユーザーを作る",
			users:  map[string]int{"root": 0, "_oahd": 441},
			groups: map[string]int{"wheel": 0},
			want: []string{
				"/usr/bin/dscl . -create /Groups/_pochi",
				"/usr/bin/dscl . -create /Groups/_pochi PrimaryGroupID 450",
				"/usr/bin/dscl . -create /Groups/_pochi Password '*'",
				"/usr/bin/dscl . -create /Users/_pochi",
				"/usr/bin/dscl . -create /Users/_pochi UniqueID 450",
				"/usr/bin/dscl . -create /Users/_pochi PrimaryGroupID 450",
				"/usr/bin/dscl . -create /Users/_pochi NFSHomeDirectory /var/pochi/home",
				"/usr/bin/dscl . -create /Users/_pochi UserShell /usr/bin/false",
				"/usr/bin/dscl . -create /Users/_pochi RealName 'pochi runner'",
				"/usr/bin/dscl . -create /Users/_pochi Password '*'",
				"/usr/bin/dscl . -create /Users/_pochi IsHidden 1",
			},
		},
		{
			name:   "既にあれば何もしない",
			users:  map[string]int{"_pochi": 450},
			groups: map[string]int{"_pochi": 450},
		},
		{
			name:   "グループだけあれば、その GID でユーザーだけ作る",
			users:  map[string]int{},
			groups: map[string]int{"_pochi": 460},
			want: []string{
				"/usr/bin/dscl . -create /Users/_pochi",
				"/usr/bin/dscl . -create /Users/_pochi UniqueID 450",
				"/usr/bin/dscl . -create /Users/_pochi PrimaryGroupID 460",
				"/usr/bin/dscl . -create /Users/_pochi NFSHomeDirectory /var/pochi/home",
				"/usr/bin/dscl . -create /Users/_pochi UserShell /usr/bin/false",
				"/usr/bin/dscl . -create /Users/_pochi RealName 'pochi runner'",
				"/usr/bin/dscl . -create /Users/_pochi Password '*'",
				"/usr/bin/dscl . -create /Users/_pochi IsHidden 1",
			},
		},
		{
			name:    "ユーザーだけあるのは直せない",
			users:   map[string]int{"_pochi": 450},
			groups:  map[string]int{},
			wantErr: "グループ _pochi が無い",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			steps, err := PlanUser(l, tt.users, tt.groups)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want %q を含む誤り", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got := stepLines(steps)
			if len(got) == 0 && len(tt.want) == 0 {
				return
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("操作が違う:\n got %q\nwant %q", got, tt.want)
			}
		})
	}
}

// 番号は、ユーザーにもグループにも使われていない最小のものを選ぶ。
func TestFreeID(t *testing.T) {
	full := map[string]int{}
	for id := MinID; id <= MaxID; id++ {
		full[strings.Repeat("u", id)] = id
	}
	last := map[string]int{}
	for id := MinID; id < MaxID; id++ {
		last[strings.Repeat("u", id)] = id
	}
	tests := []struct {
		name   string
		users  map[string]int
		groups map[string]int
		want   int // 0 なら誤り
	}{
		{"空いていれば下限", nil, nil, MinID},
		{"範囲の外は気にしない", map[string]int{"a": MinID - 1, "b": MaxID + 1}, nil, MinID},
		{"ユーザーが使っている番号を避ける", map[string]int{"a": MinID}, nil, MinID + 1},
		{"グループが使っている番号も避ける", map[string]int{"a": MinID}, map[string]int{"g": MinID + 1}, MinID + 2},
		{"最後の 1 つ", last, nil, MaxID},
		{"空きが無い", full, nil, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := freeID(tt.users, tt.groups)
			if tt.want == 0 {
				if err == nil {
					t.Errorf("freeID = %d, 誤りになるはず", got)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Errorf("freeID = %d, %v, want %d", got, err, tt.want)
			}
		})
	}
}

// setupManager は、ログの置き場を実機の場所のままにした Manager を返す (PlanSetup は置き場を読まないので、計画の文面だけを比べる)。
func setupManager(t *testing.T, cmd *fakeCommander) *Manager {
	m := newManager(t, cmd)
	m.Layout.LogDir = DefaultLayout().LogDir
	return m
}

func TestPlanSetup(t *testing.T) {
	ctx := context.Background()
	dirs := []string{
		"/usr/bin/install -d -o _pochi -g _pochi -m 700 /var/pochi",
		"/usr/bin/install -d -o _pochi -g _pochi -m 700 /var/pochi/home",
		"/usr/bin/install -d -o _pochi -g _pochi -m 700 /var/pochi/runners",
		"/usr/bin/install -d -o _pochi -g _pochi -m 700 /var/pochi/secrets",
		"/usr/bin/install -d -o root -g wheel -m 755 /Library/Logs/pochi",
	}

	t.Run("ユーザーがあればディレクトリだけ", func(t *testing.T) {
		cmd := &fakeCommander{users: "_pochi 450\n", groups: "_pochi 450\n"}
		steps, err := setupManager(t, cmd).PlanSetup(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if got := stepLines(steps); !reflect.DeepEqual(got, dirs) {
			t.Errorf("操作が違う:\n got %q\nwant %q", got, dirs)
		}
		if got := cmd.mutations(); len(got) != 0 {
			t.Errorf("計画の段階で状態を変えるコマンドを実行した: %q", got)
		}
	})

	t.Run("ユーザーが無ければ、作ってからディレクトリ", func(t *testing.T) {
		cmd := &fakeCommander{users: "root 0\n_other 450\n", groups: "wheel 0\n"}
		steps, err := setupManager(t, cmd).PlanSetup(ctx)
		if err != nil {
			t.Fatal(err)
		}
		got := stepLines(steps)
		if len(got) != 11+len(dirs) {
			t.Fatalf("操作の数 = %d, want %d: %q", len(got), 11+len(dirs), got)
		}
		// 450 は使われているので 451
		if want := "/usr/bin/dscl . -create /Users/_pochi UniqueID 451"; got[4] != want {
			t.Errorf("got[4] = %q, want %q", got[4], want)
		}
		// 所有者を指定するので、ディレクトリはユーザーを作ったあと
		if !reflect.DeepEqual(got[11:], dirs) {
			t.Errorf("ディレクトリの操作が最後に無い: %q", got[11:])
		}
	})

	t.Run("dscl が失敗したら計画しない", func(t *testing.T) {
		cmd := &fakeCommander{fail: "/usr/bin/dscl . -list /Groups"}
		if _, err := newManager(t, cmd).PlanSetup(ctx); err == nil {
			t.Error("一覧を取れないのに計画ができた")
		}
	})

	t.Run("dscl の出力が読めなければ計画しない", func(t *testing.T) {
		cmd := &fakeCommander{users: "これは一覧ではない 何か 別のもの\n"}
		if _, err := newManager(t, cmd).PlanSetup(ctx); err == nil {
			t.Error("一覧を読めないのに計画ができた")
		}
	})
}

func TestSecureSteps(t *testing.T) {
	l := DefaultLayout()
	steps, err := SecureSteps(l, "/var/pochi/runners/mac-01")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"/usr/sbin/chown -R -h _pochi:_pochi /var/pochi/runners/mac-01",
		"/bin/chmod -R go-rwx /var/pochi/runners/mac-01",
	}
	if got := stepLines(steps); !reflect.DeepEqual(got, want) {
		t.Errorf("操作が違う:\n got %q\nwant %q", got, want)
	}

	// 広すぎる・あいまいなパスは、再帰的に変える前に弾く
	for _, bad := range []string{"", "/", "/Users", "relative/dir", "/var/pochi/../..", "/var/pochi/"} {
		if _, err := SecureSteps(l, bad); err == nil {
			t.Errorf("SecureSteps(%q) が誤りにならない", bad)
		}
		if _, err := l.RunnerJob("a", bad); err == nil {
			t.Errorf("RunnerJob(%q) が誤りにならない", bad)
		}
	}
	// 境界: ちょうど 2 階層は通す
	if _, err := SecureSteps(l, "/opt/runner"); err != nil {
		t.Errorf("2 階層のパスが弾かれた: %v", err)
	}
}
