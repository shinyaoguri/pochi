package admission

import (
	"testing"
	"time"
)

var start = time.Unix(1000, 0)
var healthy = Load{Thermal: "nominal", Free: 20 << 30, SwapMeasured: true, WorkMeasured: true}

func feed(o *Observer, from, to int, l Load) Decision {
	var d Decision
	for i := from; i <= to; i += 2 {
		if v, ok := o.Observe(start.Add(time.Duration(i)*time.Second), l); ok {
			d = v
		}
	}
	return d
}

func TestPressure(t *testing.T) {
	for _, tt := range []struct {
		name    string
		mem     float64
		swap    uint64
		thermal string
		want    int
	}{
		{"CPUだけ", .5, 0, "nominal", 3},
		{"メモリだけ", 1, 0, "nominal", 3},
		{"メモリ境界", .90, 1 << 20, "nominal", 2},
		{"メモリ未満", .899, 1 << 20, "nominal", 3},
		{"書き出し未満", .9, 1<<20 - 1, "nominal", 3},
		{"大量の書き出し", .3, 5 << 20, "nominal", 2},
		{"大量の書き出し未満", .3, 5<<20 - 1, "nominal", 3},
		{"熱", .5, 0, "serious", 2},
		{"熱の手前", .5, 0, "fair", 3},
	} {
		t.Run(tt.name, func(t *testing.T) {
			o := New(1, 3)
			l := Load{CPU: 1, Mem: tt.mem, SwapOut: tt.swap, Thermal: tt.thermal, Free: 10 << 30, SwapMeasured: true, WorkMeasured: true}
			if d := feed(o, 0, 28, l); d.Target != 3 {
				t.Fatal(d)
			}
			if d := feed(o, 30, 30, l); d.Current != 3 || d.Target != tt.want || d.Reason == "" {
				t.Fatal(d)
			}
		})
	}
}

func TestCooldownAndRecovery(t *testing.T) {
	o := New(2, 4)
	hot := healthy
	hot.Thermal = "serious"
	for _, tt := range []struct {
		from, to int
		l        Load
		want     int
	}{
		{0, 30, hot, 3}, {32, 88, hot, 3}, {90, 90, hot, 2}, {92, 160, hot, 2},
		{162, 340, healthy, 2}, {342, 350, healthy, 3}, {352, 520, healthy, 3}, {522, 530, healthy, 4}, {532, 720, healthy, 4},
	} {
		if d := feed(o, tt.from, tt.to, tt.l); d.Target != tt.want {
			t.Fatalf("t=%d: %+v", tt.to, d)
		}
	}
}

func TestEmergency(t *testing.T) {
	for _, l := range []Load{{Thermal: "critical"}, {Thermal: "nominal", Free: 10<<30 - 1, WorkMeasured: true}} {
		o := New(2, 3)
		feed(o, 0, 0, healthy)
		if d := feed(o, 2, 2, l); d.Current != 3 || d.Target != 0 {
			t.Fatal(d)
		}
		if d := feed(o, 4, 180, healthy); d.Target != 0 {
			t.Fatal(d)
		}
		if d := feed(o, 182, 190, healthy); d.Target != 2 {
			t.Fatal(d)
		}
	}
}

func TestMissingAndGap(t *testing.T) {
	for _, missing := range []bool{false, true} {
		o := New(1, 2)
		hot := healthy
		hot.SwapOut = 5 << 20
		feed(o, 0, 28, hot)
		if missing {
			if d := feed(o, 30, 40, Load{}); d.Target != 2 || d.Reason != Missing {
				t.Fatal(d)
			}
		}
		if d := feed(o, 42, 70, hot); d.Target != 2 {
			t.Fatal(d)
		}
		if d := feed(o, 72, 82, hot); d.Target != 1 {
			t.Fatal(d)
		}
		feed(o, 84, 260, healthy)
		feed(o, 262, 270, Load{})
		if d := feed(o, 272, 440, healthy); d.Target != 1 {
			t.Fatal(d)
		}
	}
}

func TestSwapWindow(t *testing.T) {
	o := New(1, 3)
	l := healthy
	l.SwapOut = 10 << 20
	feed(o, 0, 16, l)
	if d := feed(o, 18, 30, healthy); d.Target != 2 {
		t.Fatal(d)
	}
	if d := feed(o, 32, 96, healthy); d.Target != 2 {
		t.Fatal(d)
	}
}

func TestRecoveryRequiresContinuousHeadroom(t *testing.T) {
	for _, change := range []func(*Load){
		func(l *Load) { l.CPU = .80 }, func(l *Load) { l.Mem = .85 },
		func(l *Load) { l.Free-- }, func(l *Load) { l.SwapOut = 1 },
		func(l *Load) { l.Thermal = "fair" }, func(l *Load) { l.WorkMeasured = false },
		func(l *Load) { l.SwapMeasured = false },
	} {
		o := New(1, 2)
		feed(o, 0, 0, Load{Thermal: "critical"})
		feed(o, 2, 178, healthy)
		l := healthy
		change(&l)
		feed(o, 180, 180, l)
		if d := feed(o, 182, 360, healthy); d.Target != 0 {
			t.Errorf("%+v で余力を数え直さなかった: %+v", l, d)
		}
		if d := feed(o, 362, 370, healthy); d.Target != 1 {
			t.Fatal(d)
		}
	}
}

// 直近 30 秒に重なる部分だけを数える。3 秒区間と 1 秒区間を同じ重みで数えない。
func TestTimeWeightedSwap(t *testing.T) {
	o := New(1, 2)
	feed(o, 0, 0, healthy)
	burst := healthy
	burst.SwapOut = 7 << 20
	for i := 0; i < 8; i++ {
		_, _ = o.Observe(start.Add(time.Duration(4*i+3)*time.Second), burst)
		if i == 7 {
			break
		}
		_, _ = o.Observe(start.Add(time.Duration(4*i+4)*time.Second), healthy)
	}
	if o.current != 1 {
		t.Errorf("直近 30 秒のうち 23 秒の書き出しで減枠しなかった")
	}
}

func TestClockRewind(t *testing.T) {
	o := New(1, 3)
	hot := healthy
	hot.Thermal = "serious"
	if d := feed(o, 100, 130, hot); d.Target != 2 {
		t.Fatal(d)
	}
	if d := feed(o, 0, 28, hot); d.Target != 2 {
		t.Fatal(d)
	}
	if d := feed(o, 30, 30, hot); d.Target != 1 {
		t.Fatal(d)
	}
}
