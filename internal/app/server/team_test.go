package server

import (
	"strings"
	"testing"

	"github.com/imohiyoko/API/define"

	"github.com/imohiyoko/herdrorchestrator/internal/app"
	"github.com/imohiyoko/herdrorchestrator/internal/app/agent"
	appteam "github.com/imohiyoko/herdrorchestrator/internal/app/team"
)

// チームの操作(ADR 0004 の段 3): 書くのは人だけ、読むのは誰でも。親のチームの spawn が子の規則を上書きする。
func TestTeamOps(t *testing.T) {
	env, _ := fixture(t, "")
	if _, e := callOp[appteam.Result](t, env, app.Agent("w1"), "team.set", appteam.SetReq{Name: "web", Body: "lead = w1"}); e == nil || e.Code != define.CodePermissionDenied {
		t.Fatalf("agent team.set: %v", e)
	}
	if _, e := callOp[appteam.Result](t, env, app.Human(), "team.set", appteam.SetReq{Name: "web", Body: "nope = 1"}); e == nil || e.Code != define.CodeInvalidArgument {
		t.Fatalf("bad body: %v", e)
	}
	body := "members = p-*\nspawn = allowed_roles=worker,- max_children_per_parent=5 max_depth=unlimited model=opus\nlimits = max_running_agents=1"
	if r, e := callOp[appteam.Result](t, env, app.Human(), "team.set", appteam.SetReq{Name: "web", Body: body}); e != nil || r.Source != "db:default" {
		t.Fatalf("team.set: %+v %v", r, e)
	}
	if r, e := callOp[appteam.TextResult](t, env, app.Agent("w1"), "team.show", appteam.ShowReq{Name: "web"}); e != nil || !strings.HasPrefix(r.Text, "team web (db:default)") {
		t.Fatalf("team.show: %+v %v", r, e)
	}
	if _, e := callOp[appteam.TextResult](t, env, app.Human(), "team.show", appteam.ShowReq{Name: "zz"}); e == nil || e.Code != define.CodeNotFound {
		t.Fatalf("team.show missing: %v", e)
	}

	db, done, err := env.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	base := agent.LoadSpawnPolicy(db)
	p := agent.LoadSpawnPolicyFor(db, "p-1")
	if p.PerParent() != 5 || base.PerParent() == 5 {
		t.Errorf("per parent: team %d, base %d", p.PerParent(), base.PerParent())
	}
	if q := agent.LoadSpawnPolicyFor(db, "other"); q.PerParent() != base.PerParent() {
		t.Errorf("outside the team: %d", q.PerParent())
	}
	if why := agent.TeamRunningWhy(db, "web", 1); why != "" {
		t.Errorf("no running members yet: %q", why)
	}
	if _, err := db.Exec(`INSERT INTO main.agents (name, herdr_session, state, killable, created_by, created_at, updated_at) VALUES ('p-1','default','running','unknown','tb','x','x'), ('q-1','default','running','unknown','tb','x','x')`); err != nil {
		t.Fatal(err)
	}
	if why := agent.TeamRunningWhy(db, "web", 1); !strings.Contains(why, "チーム web の動作中の agent が上限です(動作中 1、チームの max_running_agents=1)") {
		t.Errorf("full team: %q", why)
	}
	if _, e := callOp[appteam.Result](t, env, app.Human(), "team.rm", appteam.RmReq{Name: "web"}); e != nil {
		t.Fatalf("team.rm: %v", e)
	}
	if q := agent.LoadSpawnPolicyFor(db, "p-1"); q.PerParent() != base.PerParent() {
		t.Errorf("after rm: %d", q.PerParent())
	}
}
