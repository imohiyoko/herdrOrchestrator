package teams

import (
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	body := `# comment
intake  = project:web,web2 type:bug label:ui   # trailing
lead    = web-lead
members = web-* @worker web-*
model   = sonnet
limits  = max_working_agents=3 max_running_agents=unlimited
spawn   = allowed_roles=worker,- max_children_per_parent=2
routes  = @worker -> team:web
routes  = !x -> y : task=block
notify  = created type=bug -> webui
roles   = worker=web-worker lead=-`
	tm, bad := Parse("web", body, []string{"bug", "task"})
	if bad != "" {
		t.Fatalf("unexpected errors: %s", bad)
	}
	if got := tm.Intake.String(); got != "project:web,web2 type:bug label:ui" {
		t.Errorf("intake = %q", got)
	}
	if tm.Lead != "web-lead" || tm.Model != "sonnet" {
		t.Errorf("lead/model = %q %q", tm.Lead, tm.Model)
	}
	if strings.Join(tm.Members, " ") != "web-* @worker" {
		t.Errorf("members = %v", tm.Members)
	}
	if v, ok := tm.Limit("max_working_agents"); !ok || v != "3" {
		t.Errorf("limit = %q %v", v, ok)
	}
	if v, ok := tm.SpawnValue("max_children_per_parent"); !ok || v != "2" {
		t.Errorf("spawn = %q %v", v, ok)
	}
	if len(tm.Routes) != 2 || len(tm.Notify) != 1 {
		t.Errorf("routes/notify = %v %v", tm.Routes, tm.Notify)
	}
	if v, ok := tm.Role("worker"); !ok || v != "web-worker" {
		t.Errorf("role = %q %v", v, ok)
	}
	if v, _ := tm.Role("lead"); v != "-" {
		t.Errorf("role lead = %q", v)
	}
	if tm.RolesNone {
		t.Error("RolesNone should be false")
	}
	if len(tm.Set) != 9 {
		t.Errorf("set = %v", tm.Set)
	}
}

func TestParseErrors(t *testing.T) {
	for _, c := range []struct{ body, want string }{
		{"foo = 1", "1 行目: 不明なキー foo"},
		{"lead", "1 行目: <キー> = <値> の形"},
		{"lead =", "1 行目: lead の値が空です"},
		{"lead = a\nlead = b", "2 行目: lead は 1 回だけ書けます"},
		{"lead = A", "lead は agent 名 1 つ"},
		{"intake = type:nope", "intake の type は bug task のどれか"},
		{"intake = owner:x", "intake に書けるのは"},
		{"intake = project:a-b", "intake の project は英数字と _"},
		{"members = team:x", "members は agent 名の glob か @役割"},
		{"limits = spawn_max_total=1", "limits に書けるのは max_running_agents max_working_agents"},
		{"limits = max_running_agents=0", "max_running_agents は 1 以上"},
		{"limits = max_working_agents=x", "0 以上の整数か unlimited"},
		{"spawn = allowed_roles=a;b", "allowed_roles は役割名"},
		{"routes = a b", "routes は <送り手> -> <宛先>"},
		{"notify = created", "notify は <イベントの種類>"},
		{"roles = worker", "roles は - か"},
	} {
		_, bad := Parse("x", c.body, []string{"bug", "task"})
		if !strings.Contains(bad, c.want) {
			t.Errorf("Parse(%q) = %q, want %q", c.body, bad, c.want)
		}
	}
	if tm, bad := Parse("x", "roles = -", nil); bad != "" || !tm.RolesNone {
		t.Errorf("roles = - → %v %q", tm.RolesNone, bad)
	}
}

func TestIntakeMatch(t *testing.T) {
	in := Intake{Projects: []string{"web"}, Types: []string{"bug", "task"}}
	for _, c := range []struct {
		p, ty  string
		labels []string
		want   bool
	}{
		{"web", "bug", nil, true},
		{"web", "story", nil, false},
		{"api", "bug", nil, false},
	} {
		if got := in.Match(c.p, c.ty, c.labels); got != c.want {
			t.Errorf("Match(%s,%s) = %v", c.p, c.ty, got)
		}
	}
	lab := Intake{Labels: []string{"ui", "fe"}}
	if !lab.Match("any", "task", []string{"x", "fe"}) || lab.Match("any", "task", []string{"x"}) {
		t.Error("label intake")
	}
	if (Intake{}).Match("web", "bug", nil) {
		t.Error("an empty intake matches nothing")
	}
	all := []Team{{Name: "a", Intake: Intake{Projects: []string{"api"}}}, {Name: "b", Intake: in}, {Name: "c", Intake: Intake{Projects: []string{"web"}}}}
	if got := ForTicket(all, "web", "bug", nil); got != "b" {
		t.Errorf("ForTicket = %q, want b (first by name)", got)
	}
	if got := ForTicket(all, "x", "bug", nil); got != "" {
		t.Errorf("ForTicket = %q, want none", got)
	}
}

func TestMemberPattern(t *testing.T) {
	tm := Team{Members: []string{"@worker", "web-*"}}
	if p, ok := tm.MemberPattern("web-1", nil); !ok || p != "web-*" {
		t.Errorf("glob: %q %v", p, ok)
	}
	if _, ok := tm.MemberPattern("api-1", nil); ok {
		t.Error("nil matcher must not match @role")
	}
	m := func(name, pat string) int {
		if name == "api-1" && pat == "@worker" {
			return 0
		}
		return 1
	}
	if p, ok := tm.MemberPattern("api-1", m); !ok || p != "@worker" {
		t.Errorf("role: %q %v", p, ok)
	}
}
