package tickets

import "testing"

func TestSprintCode(t *testing.T) {
	for _, c := range []struct {
		sp      SprintSpec
		want    string
		wantErr bool
	}{
		{SprintSpec{Project: "ledger", Name: "x", Start: "2026-12-07"}, "ledger-2026W50", false},
		{SprintSpec{Project: "ledger", Name: "x", Start: "2026-12-07", End: "2026-12-11"}, "ledger-2026W50", false},
		{SprintSpec{Project: "ledger", Name: "x", Start: "2026-12-07", End: "2026-12-13"}, "ledger-2026W50", false},
		{SprintSpec{Project: "ledger", Name: "x", Start: "2027-01-01"}, "ledger-2026W53", false}, // ISO 週の年は暦の年と違うことがある
		{SprintSpec{Project: "ledger", Name: "x", Start: "2026-12-07", End: "2026-12-20"}, "ledger-20261207-14d", false},
		{SprintSpec{Project: "ledger", Name: "x", Start: "2026-12-10", End: "2026-12-14"}, "ledger-20261210-5d", false}, // 週をまたぐ
		{SprintSpec{Project: "ledger", Name: "春の 開発 sprint"}, "ledger-sprint", false},
		{SprintSpec{Project: "ledger", Name: "2026-W50 first"}, "ledger-2026-W50-first", false},
		{SprintSpec{Project: "ledger", Name: "スプリント"}, "", true},
	} {
		got, err := SprintCode(c.sp)
		if (err != nil) != c.wantErr || got != c.want {
			t.Errorf("SprintCode(%+v) = %q, %v; want %q (err %v)", c.sp, got, err, c.want, c.wantErr)
		}
	}
}

func TestNeedSprint(t *testing.T) {
	for id, ok := range map[string]bool{
		"S-ledger-2026W50": true, "S-ledger-20261207-14d": true, "S-p-3": true,
		"S-1": false, "S-": false, "ledger-2026W50": false, "S-ledger-": false, "S-led ger-1": false, "S-p-1' OR '1": false,
	} {
		if err := NeedSprint(id); (err == nil) != ok {
			t.Errorf("NeedSprint(%q) = %v, want ok=%v", id, err, ok)
		}
	}
}

func TestFlowFor(t *testing.T) {
	rules := ParseFlowRules("# 注釈\nlabel pj:alpha alpha\nlabel pj:a2 alpha\nlabel kind:x beta\ntitle Zed gamma\nlabel bad Bad_Flow\nbroken line\n")
	if len(rules) != 4 {
		t.Fatalf("rules = %v", rules)
	}
	for _, c := range []struct {
		labels []string
		title  string
		want   string
	}{
		{[]string{"kind:x", "pj:alpha"}, "x", "alpha"}, // ラベルの順ではなく、規則を先に書いた行が勝つ
		{[]string{"pj:a2"}, "x", "alpha"},
		{[]string{"kind:x"}, "x", "beta"},
		{nil, "ZED の検知を直す", "gamma"},
		{[]string{"src:slack"}, "雑談", "other"},
		{[]string{"bad"}, "", "other"},
		{nil, "", "other"},
	} {
		if got := FlowFor(rules, c.labels, c.title); got != c.want {
			t.Errorf("FlowFor(%v, %q) = %q, want %q", c.labels, c.title, got, c.want)
		}
	}
	if FlowFor(nil, []string{"pj:alpha"}, "Zed") != "other" {
		t.Error("規則が無いのに other でない")
	}
}

func TestSprintCodeFlow(t *testing.T) {
	got, err := SprintCode(SprintSpec{Project: "ledger", Flow: "gamma-delta", Name: "x", Start: "2026-12-07"})
	if err != nil || got != "ledger-gamma-delta-2026W50" {
		t.Errorf("SprintCode = %q, %v", got, err)
	}
	if err := NeedSprint("S-" + got); err != nil {
		t.Errorf("NeedSprint: %v", err)
	}
	// 2 project・同じ流れ・同じ期間でも ID が衝突しない。流れを省くと従来どおり <project>-<期間>
	a, _ := SprintCode(SprintSpec{Project: "p1", Flow: "alpha", Name: "x", Start: "2026-12-07"})
	b, _ := SprintCode(SprintSpec{Project: "p2", Flow: "alpha", Name: "x", Start: "2026-12-07"})
	if a == b || a != "p1-alpha-2026W50" {
		t.Errorf("流れ付きの ID が project で分かれない: %q %q", a, b)
	}
	if n, _ := SprintCode(SprintSpec{Project: "p1", Name: "x", Start: "2026-12-07"}); n != "p1-2026W50" {
		t.Errorf("流れ省略の ID = %q", n)
	}
	for _, f := range []string{"Review", "a b", "-x", "x-", ""} {
		if NeedFlow(f) == nil {
			t.Errorf("NeedFlow(%q) が通った", f)
		}
	}
}
