package reminder

// 親への回し(ADR 0012)。子の承認待ちと、子の質問・止まった報告(question / blocked)が N 分片付かないとき、
// 子の親(agent_parents)のうち今 idle で、まだ届けていない 1 体に知らせる。親が何体いても 1 回に 1 体ずつ。
// 親が詰まっていても、手の空いた別の親が拾えるようにする。全員に届けたら、あとは人と指揮役に任せる(exhausted)。

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/imohiyoko/API/define"

	"github.com/imohiyoko/herdrorchestrator/internal/app"
	"github.com/imohiyoko/herdrorchestrator/internal/app/agent"
	appapproval "github.com/imohiyoko/herdrorchestrator/internal/app/approval"
	japproval "github.com/imohiyoko/herdrorchestrator/internal/approval"
	"github.com/imohiyoko/herdrorchestrator/internal/kernel/herdr"
	"github.com/imohiyoko/herdrorchestrator/internal/kernel/store"
	"github.com/imohiyoko/herdrorchestrator/internal/kernel/transport"
	"github.com/imohiyoko/herdrorchestrator/internal/kernel/util"
	"github.com/imohiyoko/herdrorchestrator/internal/requests"
	"github.com/imohiyoko/herdrorchestrator/internal/tickets"
)

// ParentsKind は親への回しの記録(messages の kind)。
const ParentsKind = "parent-followup"

// ParentsMin は既定の --after-min(TB_PARENT_FOLLOWUP_MIN。既定 10 分)。
func ParentsMin() string {
	if v := os.Getenv("TB_PARENT_FOLLOWUP_MIN"); v != "" {
		return v
	}
	return "10"
}

// ParentsReq は reminder.parents の入力。AfterMin は空なら TB_PARENT_FOLLOWUP_MIN。
type ParentsReq struct {
	DryRun   bool   `api:"dry_run,optional"`
	AfterMin string `api:"after_min,optional"`
}

// ParentsRow は 1 件。Item は Q-<n> か C-<n>、Child は依頼・報告した子、Parent は届けた(届ける)親。
// Result は sent / would / skip / exhausted。
type ParentsRow struct {
	Item   string `api:"item" json:"item"`
	Child  string `api:"child" json:"child"`
	Parent string `api:"parent" json:"parent"`
	Result string `api:"result" json:"result"`
	Reason string `api:"reason" json:"reason"`
}

// ParentsResult は reminder.parents の結果。
type ParentsResult struct {
	Rows []ParentsRow `api:"rows" json:"rows"`
}

func parentsOps(env *app.Env) []app.Op {
	gate := func(ctx context.Context, env *app.Env, who string, in any) app.Decision {
		if r, ok := in.(ParentsReq); ok && r.DryRun {
			return app.Entry("cmd:reminder:list", "tb reminder parents --dry-run")(ctx, env, who, in)
		}
		return app.Cmd("cmd:reminder:parents", "tb reminder parents")(ctx, env, who, in)
	}
	return []app.Op{
		app.Command(env, "reminder.parents", gate,
			func(_ context.Context, in ParentsReq) (ParentsResult, error) {
				return withDB(env, func(db *store.DB) (ParentsResult, error) { return runParents(env, db, in) })
			},
			define.Doc("子の承認待ち・質問が片付かないとき、idle な親に 1 体ずつ回す(tb reminder parents。送るのは人だけ、dry_run は誰でも)"),
			define.Authz("cmd:reminder:parents"),
			define.Expose(define.Internal, define.REST),
			define.HTTP("POST /v1/reminders/parents"),
		),
	}
}

type parentItem struct {
	ref, child, task, msg string
	cands                 []string // 届けてよい親(名前の順)
	noCand                string   // cands が空の理由
}

func runParents(env *app.Env, db *store.DB, in ParentsReq) (ParentsResult, error) {
	after := in.AfterMin
	if after == "" {
		after = ParentsMin()
	}
	if !reDigits.MatchString(after) {
		return ParentsResult{}, define.Errorf(define.CodeInvalidArgument, "reminder parents: --after-min(TB_PARENT_FOLLOWUP_MIN)は数字")
	}
	mins, _ := strconv.Atoi(after)
	live, err := herdr.Agents()
	if err != nil {
		return ParentsResult{}, &define.Error{Code: define.CodeUnavailable, Message: "reminder parents: herdr agent list に失敗しました(何も送っていません)", Reasons: []string{agent.ReasonHerdrUnavailable}}
	}
	status := map[string]string{}
	for _, a := range live {
		st := ""
		if s, ok := a.AgentStatus.(string); ok {
			st = s
		} else if a.AgentStatus != nil && a.AgentStatus != false {
			st = fmt.Sprint(a.AgentStatus)
		}
		status[a.Name] = st
	}
	j := japproval.NewJudge(db.DB, db.Session)
	items, err := parentItems(db, j, mins)
	if err != nil {
		return ParentsResult{}, define.Errorf(define.CodeInternal, "%s", err.Error())
	}
	out := ParentsResult{Rows: []ParentsRow{}}
	row := func(it parentItem, p, r, why string) {
		out.Rows = append(out.Rows, ParentsRow{Item: it.ref, Child: it.child, Parent: p, Result: r, Reason: why})
	}
	for _, it := range items {
		if len(it.cands) == 0 {
			row(it, "-", "skip", it.noCand)
			continue
		}
		tried := triedTargets(db.DB, it.ref)
		var rest, busy []string
		for _, p := range it.cands {
			if !tried[p] {
				rest = append(rest, p)
			}
		}
		if len(rest) == 0 {
			row(it, "-", "exhausted", "親の全員に届けた("+join(it.cands)+")。あとは人か指揮役が見る")
			continue
		}
		pick := ""
		for _, p := range rest {
			if st := status[p]; st == "idle" || st == "done" {
				pick = p
				break
			}
			st := status[p]
			if st == "" {
				st = "不在"
			}
			busy = append(busy, p+"("+st+")")
		}
		if pick == "" {
			row(it, "-", "skip", "まだ届けていない親が全員手が空いていない: "+join(busy))
			continue
		}
		if in.DryRun {
			row(it, pick, "would", fmt.Sprintf("%d 分片付いていない", mins))
			continue
		}
		switch transport.Send(db.DB, db.Session, pick, it.msg, it.ref, ParentsKind, io.Discard) {
		case transport.Sent:
			row(it, pick, "sent", fmt.Sprintf("%d 分片付いていない", mins))
		case transport.Busy:
			row(it, pick, "skip", "送る直前に使用中になった")
		default:
			row(it, pick, "skip", "送れなかった")
		}
	}
	return out, nil
}

func join(xs []string) string { return strings.Join(xs, " ") }

// triedTargets はその件をもう届けた宛先(親への回し・最初の承認待ちの知らせ・報告の配送のどれか)。
func triedTargets(db *sql.DB, ref string) map[string]bool {
	out := map[string]bool{}
	rows, err := db.Query(`SELECT DISTINCT target FROM messages WHERE ref=? AND result='sent' AND kind IN (?, 'approval-pending', 'comment')`, ref, ParentsKind)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var t string
		if rows.Scan(&t) == nil {
			out[t] = true
		}
	}
	return out
}

// parentItems は N 分以上片付いていない、親のいる子の承認待ちと質問・止まった報告(古い順)。
func parentItems(db *store.DB, j *japproval.Judge, mins int) ([]parentItem, error) {
	var items []parentItem
	// 承認待ち: 親のうち、その承認を決められる(policy の approve:<操作> に当たる)者だけに回す
	var ids []int64
	rows, err := db.Query(`SELECT r.id FROM requests r WHERE ` + appapproval.PendingSQL + ` AND ` + cutOn("r.", mins) + ` ORDER BY r.id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id int64
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	for _, id := range ids {
		r, ok, err := requests.Load(db.DB, id)
		if err != nil || !ok {
			continue
		}
		ps, ok := j.Parents(r.Requester)
		if !ok || len(ps) == 0 {
			continue // 親のいない依頼は回さない(人と指揮役が見る)
		}
		it := parentItem{ref: r.QID(), child: r.Requester,
			msg: "[親への回し / " + r.QID() + "] 子 " + r.Requester + " の承認待ちが " + strconv.Itoa(mins) + " 分以上決まっていません(" + r.Op + " " + r.Target + ")。" +
				"tb approval approve " + r.QID() + " か tb approval reject " + r.QID() + " で決めてください(ほかの親 " + join(ps) + " も決められます。先に決まっていれば何もしなくてよい)"}
		for _, p := range ps {
			if appapproval.CanDecide(db, j, r, p) {
				it.cands = append(it.cands, p)
			}
		}
		if len(it.cands) == 0 {
			it.noCand = "親(" + join(ps) + ")はこの承認を決められない(policy の approve:… ~child を見る)"
		}
		items = append(items, it)
	}
	// 質問・止まった報告: 片付いていない(resolved でない)、タスクが閉じていない、子へ誰も返していない(後に tb send の answer / info が届いていない。催促と新しい仕事 task は数えない)もの
	st := tickets.LoadStatuses(db.DB, db.Session)
	type cm struct{ id, task, from, kind, text string }
	var cs []cm
	crs, err := db.Query(`SELECT c.id, c.task_id, c.from_name, c.kind, c.text FROM comments c LEFT JOIN tasks t ON t.id=c.task_id
      WHERE c.kind IN ('question','blocked') AND c.resolved_at IS NULL AND COALESCE(t.status,'') NOT IN (` + st.SQLList("done", "cancelled") + `)
        AND ` + cutOn("c.", mins) + `
        AND NOT EXISTS (SELECT 1 FROM outbox o WHERE o.target=c.from_name AND o.status='sent' AND o.kind IN ('answer','info')
          AND o.from_pane!='nudge' AND o.created_at >= c.created_at)
      ORDER BY c.id`)
	if err != nil {
		return nil, err
	}
	for crs.Next() {
		var c cm
		if crs.Scan(&c.id, &c.task, &c.from, &c.kind, &c.text) == nil {
			cs = append(cs, c)
		}
	}
	crs.Close()
	for _, c := range cs {
		ps, ok := j.Parents(c.from)
		if !ok || len(ps) == 0 {
			continue
		}
		ref := "C-" + c.id
		items = append(items, parentItem{ref: ref, child: c.from, task: c.task, cands: ps,
			msg: "[親への回し / " + ref + "] 子 " + c.from + " の " + c.kind + "(" + c.task + ")が " + strconv.Itoa(mins) + " 分以上片付いていません: " + util.Oneline(c.text, 200) +
				"。答えは tb send " + c.from + " --kind answer --task " + c.task + " --text <答え> で返してください(詳細: tb comments " + c.task + "。ほかの親 " + join(ps) + " にも順に回ります。先に返されていれば何もしなくてよい)"})
	}
	return items, nil
}

// cutOn は「作られてから mins 分以上たった」の条件(列の接頭辞つき)。
func cutOn(prefix string, mins int) string {
	return fmt.Sprintf("julianday('now') - julianday(%screated_at) >= %d / 1440.0", prefix, mins)
}
