package config

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// decoder は、読み取った YAML の値をスキーマに沿って Config へ移す。
// ここで見るのは形 (知らないキー・型の違い) だけで、値の範囲は Validate が見る。
type decoder struct {
	cfg      *Config
	problems Problems
}

// fail は path の項目が読めなかったことを記録する。
func (d *decoder) fail(path string, line int, format string, args ...any) {
	d.cfg.invalid[path] = true
	d.problems = append(d.problems, Problem{File: FileName, Line: line, Field: path, Message: fmt.Sprintf(format, args...)})
}

// movedKeys は、以前の叩き台にあって今は別の場所へ移ったキー。知らないキーとして弾くときに行き先を添える。
var movedKeys = map[string]string{
	"character": "どのキャラクターを使うかは display/display.json に書きます (docs/decisions/0012)",
}

// fields は n がマップであることを確かめ、known にあるキーの値を返す。知らないキーは問題にする。
func (d *decoder) fields(n *node, path string, known ...string) map[string]*node {
	if n.kind != mapNode {
		d.fail(path, n.line, "`キー: 値` を並べたマップを書いてください")
		return nil
	}
	out := map[string]*node{}
	for _, e := range n.entries {
		keyPath := join(path, e.key)
		isKnown := false
		for _, k := range known {
			isKnown = isKnown || k == e.key
		}
		if !isKnown {
			msg := "知らないキーです (書けるのは " + strings.Join(known, "・") + ")"
			if hint, moved := movedKeys[e.key]; moved && path == "" {
				msg = "このキーは pochi.yaml には書けません。" + hint
			}
			d.problems = append(d.problems, Problem{File: FileName, Line: e.line, Field: keyPath, Message: msg})
			continue
		}
		d.cfg.lines[keyPath] = e.line
		// 値が次の行から始まるマップや列でも、問題はキーの行を指す
		value := *e.value
		value.line = e.line
		out[e.key] = &value
	}
	return out
}

func join(path, key string) string {
	if path == "" {
		return key
	}
	return path + "." + key
}

// str は n を文字列として読む。引用符が無く、YAML が数値・真偽値・null・日付として読みうる形は弾く
// (本物の YAML パーサーで読んだときに文字列にならないため)。
func (d *decoder) str(n *node, path string) (string, bool) {
	switch {
	case n.kind == nullNode:
		d.fail(path, n.line, "値が書かれていません")
	case n.kind != scalarNode:
		d.fail(path, n.line, "文字列を書いてください")
	case !n.quoted && looksNonString(n.text):
		d.fail(path, n.line, "文字列として書くには引用符で囲んでください (%q は YAML では文字列になりません)", n.text)
	default:
		return n.text, true
	}
	return "", false
}

// decimalPattern は整数として受け付ける形。符号・先頭の 0・桁区切りは、YAML の版で読み方が変わるので受け付けない。
var decimalPattern = regexp.MustCompile(`^(0|[1-9][0-9]*)$`)

// integer は n を 0 以上の整数として読む。
func (d *decoder) integer(n *node, path string) (int64, bool) {
	switch {
	case n.kind == nullNode:
		d.fail(path, n.line, "値が書かれていません")
	case n.kind != scalarNode:
		d.fail(path, n.line, "整数を書いてください")
	case n.quoted:
		d.fail(path, n.line, "整数は引用符で囲まずに書いてください")
	case !decimalPattern.MatchString(n.text):
		d.fail(path, n.line, "0 以上の整数を 10 進数で書いてください (符号・先頭の 0・小数は書けません): %q", n.text)
	default:
		v, err := strconv.ParseInt(n.text, 10, 64)
		if err != nil {
			d.fail(path, n.line, "整数として大きすぎます: %q", n.text)
			return 0, false
		}
		return v, true
	}
	return 0, false
}

func (d *decoder) decodeRoot(root *node) {
	c := d.cfg
	f := d.fields(root, "", "version", "id", "display_name", "sync", "github", "update", "runners", "admission")
	if f == nil {
		return
	}
	if n, ok := f["version"]; ok {
		if v, ok := d.integer(n, "version"); ok {
			c.Version = d.toInt(v, n, "version")
		}
	}
	if n, ok := f["id"]; ok {
		c.ID, _ = d.str(n, "id")
	}
	if n, ok := f["display_name"]; ok {
		c.DisplayName, _ = d.str(n, "display_name")
	}

	c.Sync.Interval = DefaultSyncInterval
	if n, ok := f["sync"]; ok {
		if sf := d.fields(n, "sync", "interval"); sf != nil {
			if in, ok := sf["interval"]; ok {
				d.decodeInterval(in)
			}
		}
	}

	if n, ok := f["github"]; ok {
		if gf := d.fields(n, "github", "app_id"); gf != nil {
			if an, ok := gf["app_id"]; ok {
				c.GitHub.AppID, _ = d.integer(an, "github.app_id")
			}
		}
	}

	if n, ok := f["update"]; ok {
		if uf := d.fields(n, "update", "version"); uf != nil {
			if vn, ok := uf["version"]; ok {
				c.Update.Version, _ = d.str(vn, "update.version")
			} else {
				d.fail("update.version", n.line, "どの版にするかを書いてください (%s・%s・v<版>)", UpdateManual, UpdateLatest)
			}
		}
	}

	if n, ok := f["admission"]; ok {
		if af := d.fields(n, "admission", "mode", "min_count"); af != nil {
			c.Admission.MinCount = 1
			if m, ok := af["mode"]; ok {
				c.Admission.Mode, _ = d.str(m, "admission.mode")
			} else {
				d.fail("admission.mode", n.line, `"off"・observe のどちらかを書いてください`)
			}
			if m, ok := af["min_count"]; ok {
				if v, ok := d.integer(m, "admission.min_count"); ok {
					c.Admission.MinCount = d.toInt(v, m, "admission.min_count")
				}
			}
		}
	}
	n, ok := f["runners"]
	switch {
	case !ok:
		d.fail("runners", 0, "ランナーの一覧を書いてください (置かないなら `runners: []`)")
	case n.kind != seqNode:
		d.fail("runners", n.line, "列を書いてください (置かないなら `runners: []`)")
	default:
		for i, item := range n.items {
			c.Runners = append(c.Runners, d.decodeRunner(item, fmt.Sprintf("runners[%d]", i)))
		}
	}
}

// toInt は int に収まることを確かめる (32 bit の環境でも同じ結果にするため、int32 の範囲に限る)。
func (d *decoder) toInt(v int64, n *node, path string) int {
	if v > 1<<31-1 {
		d.fail(path, n.line, "整数として大きすぎます: %q", n.text)
		return 0
	}
	return int(v)
}

// decodeInterval は sync.interval を読む。書式は Go の time.ParseDuration (60s・5m・1h30m)。
func (d *decoder) decodeInterval(n *node) {
	const path = "sync.interval"
	if n.kind == scalarNode && !n.quoted && decimalPattern.MatchString(n.text) {
		d.fail(path, n.line, "単位を付けて書いてください (例: 60s・5m): %q", n.text)
		return
	}
	s, ok := d.str(n, path)
	if !ok {
		return
	}
	interval, err := time.ParseDuration(s)
	if err != nil {
		d.fail(path, n.line, "間隔として読めません (例: 60s・5m・1h): %q", s)
		return
	}
	d.cfg.Sync.Interval = interval
}

func (d *decoder) decodeRunner(n *node, path string) Runner {
	r := Runner{Group: DefaultRunnerGroup, Count: DefaultRunnerCount}
	d.cfg.lines[path] = n.line
	f := d.fields(n, path, "scope", "group", "count", "labels")
	if f == nil {
		return r
	}
	// 必須の項目が無いときに指す行が要るので、項目の行を既定にしておく
	if _, ok := f["scope"]; !ok {
		d.cfg.lines[path+".scope"] = n.line
	}
	if sn, ok := f["scope"]; ok {
		s, _ := d.str(sn, path+".scope")
		r.Scope = Scope(s)
	}
	if gn, ok := f["group"]; ok {
		r.Group, _ = d.str(gn, path+".group")
	}
	if cn, ok := f["count"]; ok {
		r.Count = 0
		if v, ok := d.integer(cn, path+".count"); ok {
			r.Count = d.toInt(v, cn, path+".count")
		}
	}
	if ln, ok := f["labels"]; ok {
		if ln.kind != seqNode {
			d.fail(path+".labels", ln.line, "列を書いてください (例: [macos, arm64])")
			return r
		}
		for j, item := range ln.items {
			labelPath := fmt.Sprintf("%s.labels[%d]", path, j)
			d.cfg.lines[labelPath] = item.line
			// 読めなかった項目も空文字列で場所を取っておく (Validate が数える添字をずらさないため)
			s, _ := d.str(item, labelPath)
			r.Labels = append(r.Labels, s)
		}
	}
	return r
}
