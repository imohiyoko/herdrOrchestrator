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
		{SprintSpec{Project: "ledger", Name: "x", Start: "2026-01-01", End: "2400-01-01"}, "ledger-20260101-136601d", false}, // 約 292 年を超えても日数がずれない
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
