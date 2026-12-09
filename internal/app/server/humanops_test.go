package server

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/imohiyoko/API/define"

	"github.com/imohiyoko/herdrorchestrator/internal/app"
	"github.com/imohiyoko/herdrorchestrator/internal/app/agent"
	"github.com/imohiyoko/herdrorchestrator/internal/approval"
)

// 既定では人だけの操作(human:*)は、human: から書いた policy の行で役割ごとに agent に渡せる。
// * や agent:* のような広い行では開かない(前からある行で黙って広がらない)。
func TestHumanOpsGrant(t *testing.T) {
	env, _ := fixture(t, "@agent:w1 * * = allow\n@agent:w2 agent:* * = allow\n@agent:w3 human:agent-place * = allow\n@agent:w4 human:* w9 = allow\n")
	db, done, err := env.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	j := approval.NewJudge(db.DB, db.Session)
	for _, c := range []struct {
		who, op, target string
		want            bool
	}{
		{"human", "agent-place", "x", true},
		{"w1", "agent-place", "x", false}, // * の行は human: に当たらない
		{"w2", "agent-place", "x", false}, // agent:* も
		{"w3", "agent-place", "x", true},
		{"w3", "agent-parent", "x", false},
		{"w4", "agent-stop-force", "w9", true},
		{"w4", "agent-stop-force", "w8", false}, // 対象が違う
		{"w5", "agent-place", "x", false},       // 行が無ければ既定の deny
	} {
		if _, got := j.HumanOK(c.who, c.op, c.target); got != c.want {
			t.Errorf("%s human:%s %s = %v, want %v", c.who, c.op, c.target, got, c.want)
		}
	}
	// 承認: 人だけが決める承認待ち(act が空)は human:approve <依頼者> を許された agent も決められる。自分の依頼は不可
	if _, err := agent.CheckApprover(j, "tb agent-approve", "w4", "", "w9"); err != nil {
		t.Errorf("human:approve: %v", err)
	}
	if _, err := agent.CheckApprover(j, "tb agent-approve", "w4", "", "w4"); err == nil {
		t.Error("自分の依頼を承認できた")
	}
	if _, err := agent.CheckApprover(j, "tb agent-approve", "w1", "", "w9"); err == nil {
		t.Error("* の行で人だけの承認ができた")
	}
	if _, err := agent.CheckApprover(j, "tb agent-approve", "w4", "", ""); err == nil {
		t.Error("依頼者の無い承認待ち(見つからない L-<n>)で、人だけの断りを飛ばした")
	}
}

// agent-new の置き場所・親・タスクと agent-stop --force は、human:agent-* を許された agent なら門を通る。
// 承認待ちになったときも、指定は承認後の実行に残る。
func TestHumanOpsAgentLife(t *testing.T) {
	t.Setenv("HERDR_BIN", "/nonexistent/herdr")
	env, _ := fixture(t, "@agent:w1 agent:new * = allow\n@agent:w1 agent:stop * = allow\n"+
		"@agent:w2 human:agent-place * = allow\n@agent:w2 human:agent-parent * = allow\n@agent:w2 human:agent-task * = allow\n@agent:w2 agent:new * = allow\n"+
		"@agent:w2 human:agent-stop-force w7 = allow\n@agent:w2 agent:stop * = allow\n"+
		"@agent:w3 human:agent-place * = allow\n")
	cwd := t.TempDir()
	pane := &agent.PanePlacement{Workspace: "team1"}
	// 渡されていない agent は断る
	for _, in := range []agent.NewReq{{Name: "c1", Cwd: cwd, Pane: pane}, {Name: "c1", Cwd: cwd, Task: "T-p-001"}} {
		if _, e := lifeCall(t, env, app.Agent("w1"), "agent.new", in); e == nil || e.Code != define.CodePermissionDenied || !strings.Contains(e.Message, "human:agent-") {
			t.Errorf("渡していない %+v: %v", in, e)
		}
	}
	if _, e := stopCall(t, env, app.Agent("w1"), agent.StopReq{Name: "w7", Force: true}); e == nil || e.Code != define.CodeFailedPrecondition {
		t.Errorf("渡していない --force: %v", e)
	}
	// 渡された agent は門を通る(herdr が無いので実行は 11)
	if _, e := lifeCall(t, env, app.Agent("w2"), "agent.new", agent.NewReq{Name: "c2", Cwd: cwd, Pane: pane, Task: "T-p-001"}); e == nil || !slices.Contains(e.Reasons, agent.ReasonHerdrUnavailable) {
		t.Errorf("human:agent-place / agent-task: %v", e)
	}
	if _, e := stopCall(t, env, app.Agent("w2"), agent.StopReq{Name: "w7", Force: true}); e == nil || !slices.Contains(e.Reasons, agent.ReasonHerdrUnavailable) {
		t.Errorf("human:agent-stop-force: %v", e)
	}
	if _, e := stopCall(t, env, app.Agent("w2"), agent.StopReq{Name: "w8", Force: true}); e == nil || e.Code != define.CodeFailedPrecondition {
		t.Errorf("対象の違う --force: %v", e)
	}
	// agent:new が ask(既定)のときは承認待ちになり、置き場所は承認後の実行の引数に残る
	res, e := lifeCall(t, env, app.Agent("w3"), "agent.new", agent.NewReq{Name: "c3", Cwd: cwd, Pane: pane})
	if e != nil || res.Pending == nil {
		t.Fatalf("ask: %+v %v", res, e)
	}
	db, done, _ := env.DB()
	var args string
	db.QueryRow(`SELECT args FROM main.agent_ops WHERE status='pending' AND target='c3'`).Scan(&args)
	done()
	var a agent.OpArgs
	if err := json.Unmarshal([]byte(args), &a); err != nil || a.Pane == nil || a.Pane.Workspace != "team1" {
		t.Errorf("承認後の実行に使う置き場所: %s", args)
	}
}
