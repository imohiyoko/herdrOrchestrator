package sched

import "testing"

func TestRuleSpecMatch(t *testing.T) {
	for _, c := range []struct {
		spec string
		v    int
		want bool
	}{
		{"*", 7, true}, {"*/15", 45, true}, {"*/15", 50, false}, {"9-12", 12, true}, {"9-12", 13, false},
		{"00,30", 30, true}, {"00,30", 15, false}, {"5", 5, true},
	} {
		if got := ruleSpecMatch(c.spec, c.v); got != c.want {
			t.Errorf("ruleSpecMatch(%q, %d) = %v, want %v", c.spec, c.v, got, c.want)
		}
	}
}

func TestJSONLineOrder(t *testing.T) {
	got := jsonLine([][2]any{{"ts", "x"}, {"job", "j"}, {"exit", 3}, {"text", "<a&b>"}, {"dry_run", true}})
	want := `{"ts":"x","job":"j","exit":3,"text":"<a&b>","dry_run":true}`
	if got != want {
		t.Errorf("jsonLine = %s, want %s", got, want)
	}
}

func TestSodLabelAndInterval(t *testing.T) {
	if got := sodLabel(9*3600 + 5*60 + 7); got != "09:05:07" {
		t.Errorf("sodLabel = %s", got)
	}
	if got := (&Job{IntervalSec: 300}).intervalLabel(); got != "5 分" {
		t.Errorf("intervalLabel = %s", got)
	}
	if got := (&Job{IntervalSec: 20}).intervalLabel(); got != "20 秒" {
		t.Errorf("intervalLabel = %s", got)
	}
}

func TestLoadFromBodies(t *testing.T) {
	for _, k := range []string{"SCHED_WINDOW", "SCHED_START", "SCHED_END", "SCHED_INTERVAL_MIN", "SCHED_INTERVAL_SEC"} {
		t.Setenv(k, "")
	}
	d := t.TempDir()
	e := Env{Root: d, JobsDir: d, SettingsDir: d, DB: d + "/none.db", Session: "default"}
	e.Bodies = map[string]string{"sched-job:x": "TARGET=a\nPROMPT=hi\nWINDOW=09:00-10:00\nINTERVAL_MIN=5\n"}
	if j, err := e.Load("x"); err != nil || j.Src != "db" || j.IntervalSec != 300 {
		t.Fatalf("Load = %+v, %v", j, err)
	}
	e.Bodies["sched-job:x"] = "TARGET=a\nPROMPT=$(id)\nWINDOW=09:00-10:00\nINTERVAL_MIN=5\n"
	if _, err := e.Load("x"); err == nil {
		t.Fatal("展開を含む定義が通った")
	}
}

func TestLoadIntervalRules(t *testing.T) {
	for _, k := range []string{"SCHED_WINDOW", "SCHED_START", "SCHED_END", "SCHED_INTERVAL_MIN", "SCHED_INTERVAL_SEC"} {
		t.Setenv(k, "")
	}
	d := t.TempDir()
	e := Env{Root: d, JobsDir: d, SettingsDir: d, DB: d + "/none.db", Session: "default"}
	e.Bodies = map[string]string{"sched-job:x": "TARGET=a\nPROMPT=hi\nINTERVAL_RULES='\nhour=0-6 | off\ndays=weekdays when=!q | 2h\n* | 90s\n'\nINTERVAL_WHEN='q | true'\n"}
	j, err := e.Load("x")
	if err != nil {
		t.Fatal(err)
	}
	if j.Window != "00:00-23:59" || j.IntervalSec != 0 || len(j.IntervalRules) != 3 || len(j.Whens) != 1 {
		t.Fatalf("Load = %+v", j)
	}
	if r := j.IntervalRules; r[0].Sec != 0 || r[1].Sec != 7200 || r[2].Sec != 90 || len(r[1].When) != 1 || r[1].When[0] != "!q" || len(r[1].Cond) != 1 {
		t.Fatalf("rules = %+v", r)
	}
	if !j.timeMatch(j.IntervalRules[0], 3*3600, 4) || j.timeMatch(j.IntervalRules[0], 7*3600, 4) || j.timeMatch(j.IntervalRules[1], 0, 6) {
		t.Fatal("timeMatch")
	}
	for _, v := range []string{"0s", "90000s", "25h", "5", "5x", "-1m"} {
		if _, ok := parseIntervalValue(v); ok {
			t.Errorf("parseIntervalValue(%q) が通った", v)
		}
	}
}
