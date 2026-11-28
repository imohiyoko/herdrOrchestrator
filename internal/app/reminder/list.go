package reminder

import (
	"context"
	"errors"
	"fmt"
	"regexp"

	"github.com/imohiyoko/API/define"

	"github.com/imohiyoko/herdrorchestrator/internal/app"
	"github.com/imohiyoko/herdrorchestrator/internal/app/agent"
	"github.com/imohiyoko/herdrorchestrator/internal/kernel/capv"
	"github.com/imohiyoko/herdrorchestrator/internal/kernel/store"
	"github.com/imohiyoko/herdrorchestrator/internal/message"
	"github.com/imohiyoko/herdrorchestrator/internal/notify"
	"github.com/imohiyoko/herdrorchestrator/internal/reminder"
	"github.com/imohiyoko/herdrorchestrator/internal/tickets"
)

// ListReq は reminder.list の入力(何も書かない。tb reminder list / check)。
type ListReq struct {
	Today string `api:"today,optional"`
}

// ListResult は今のまとめ。Changed は前回の記録から変わったか(tb reminder check は偽なら 3)。
// Text・Items・Removed は PublishResult と同じ。
type ListResult struct {
	Changed bool   `api:"changed" json:"changed"`
	Full    bool   `api:"full" json:"full"`
	Text    string `api:"text" json:"text"`
	Items   string `api:"items" json:"items"`
	Removed string `api:"removed" json:"removed"`
}

// NudgeReq は reminder.nudge の入力。Targets は宛先(agent 名の glob か @役割の glob。明示したら ignore は適用しない)、
// Wake は起こす分類か状態(--wake の値ごと。値は , 区切りでもよい。空なら設定 nudge の wake)。IdleMin・Max は空なら TB_NUDGE_IDLE_MIN・TB_NUDGE_MAX。
type NudgeReq struct {
	Targets []string `api:"targets,optional"`
	Pool    bool     `api:"pool,optional"`
	DryRun  bool     `api:"dry_run,optional"`
	Wake    []string `api:"wake,optional"`
	IdleMin string   `api:"idle_min,optional"`
	Max     string   `api:"max,optional"`
}

// ValidLimits は --idle-min・--max(TB_NUDGE_IDLE_MIN・TB_NUDGE_MAX)が数字か(--max は unlimited も可)。
func ValidLimits(idle, max string) bool {
	return reDigits.MatchString(idle) && (reDigits.MatchString(max) || capv.IsUnlimited(max))
}

// NudgeLimits は既定の --idle-min・--max(TB_NUDGE_IDLE_MIN・TB_NUDGE_MAX)。
func NudgeLimits() (idle, max string) { return reminder.NudgeIdleMin(), reminder.NudgeMax() }

// NudgeRow は催促の 1 件。
type NudgeRow struct {
	Agent  string `api:"agent" json:"agent"`
	Task   string `api:"task" json:"task"`
	Result string `api:"result" json:"result"`
	Reason string `api:"reason" json:"reason"`
}

// NudgeResult は催促の結果。
type NudgeResult struct {
	Rows []NudgeRow `api:"rows" json:"rows"`
}

var reDigits = regexp.MustCompile(`^[0-9]+$`)

func listOps(env *app.Env) []app.Op {
	// 試すだけ(--dry-run)なら一覧を読めれば誰でも。送るときは tb nudge の中の確かめ(人だけ)と同じ
	nudgeGate := func(ctx context.Context, env *app.Env, who string, in any) app.Decision {
		if r, ok := in.(NudgeReq); ok && r.DryRun {
			return app.Entry("cmd:reminder:list", "tb nudge --dry-run")(ctx, env, who, in)
		}
		return app.Cmd("cmd:reminder:nudge", "tb nudge")(ctx, env, who, in)
	}
	return []app.Op{
		app.Query(env, "reminder.list", app.Entry("cmd:reminder:list", "tb reminder list"),
			func(_ context.Context, in ListReq) (ListResult, error) {
				return withDB(env, func(db *store.DB) (ListResult, error) { return List(db, in) })
			},
			define.Doc("人が忘れているかもしれないものを優先度順に出す(何も書かない。tb reminder list / check)"),
			define.Authz("cmd:reminder:list"),
			define.Expose(define.Internal, define.REST),
			define.HTTP("GET /v1/reminders"),
		),
		app.Command(env, "reminder.nudge", nudgeGate,
			func(_ context.Context, in NudgeReq) (NudgeResult, error) {
				return withDB(env, func(db *store.DB) (NudgeResult, error) { return runNudge(env, db, in) })
			},
			define.Doc("チケットを握ったまま休んでいる agent に催促する(tb reminder nudge。送るのは人だけ、dry_run は誰でも)"),
			define.Authz("cmd:reminder:nudge"),
			define.Expose(define.Internal, define.REST),
			define.HTTP("POST /v1/reminders/nudge"),
		),
	}
}

// List は reminders(--check): まとめを作るが、前回の記録は書かない。
func List(db *store.DB, in ListReq) (ListResult, error) {
	env := reminder.LoadEnv()
	if !env.Valid() {
		return ListResult{}, define.Errorf(define.CodeInvalidArgument, "TB_REMINDERS_STALE_HOURS / TB_REMINDERS_DUE_DAYS / TB_DIGEST_QUEUED_SEC は数字")
	}
	td, err := day(in.Today)
	if err != nil {
		return ListResult{}, err
	}
	st := tickets.LoadStatuses(db.DB, db.Session)
	r := &reminder.R{DB: db.DB, Session: db.Session, St: st, Env: env, Today: td}
	items, err := r.Collect(reminder.Now())
	if err != nil {
		return ListResult{}, define.Errorf(define.CodeInternal, "reminders: 材料を読めませんでした")
	}
	q := notify.New(db.DB, db.Session)
	prev := reminder.ParseState(q.SeenGet("reminders:state"))
	d := reminder.MakeDiff(items, prev, td, q.SeenGet("reminders:full-day"), false)
	// 秘密らしい値: 題に紛れ込んだものを伏せる(継続の項目は本文に出ないが、--json と Web UI の行には出るので全項目の題も調べる)
	text := d.Redact(d.Text(reminder.Now()))
	return ListResult{Changed: d.Changed, Full: d.Full, Text: text, Items: d.ItemsJSON(), Removed: d.RemovedJSON()}, nil
}

func runNudge(env *app.Env, db *store.DB, in NudgeReq) (NudgeResult, error) {
	idle, mx := in.IdleMin, in.Max
	if idle == "" {
		idle = reminder.NudgeIdleMin()
	}
	if mx == "" {
		mx = reminder.NudgeMax()
	}
	if !ValidLimits(idle, mx) {
		return NudgeResult{}, define.Errorf(define.CodeInvalidArgument, "nudge: --idle-min / --max(TB_NUDGE_IDLE_MIN / TB_NUDGE_MAX)は数字(--max は unlimited も可)")
	}
	st := tickets.LoadStatuses(db.DB, db.Session)
	n := &reminder.Nudge{DB: db.DB, Session: db.Session, St: st, Stderr: env.Warner(), Targets: in.Targets, Pool: in.Pool, Dry: in.DryRun}
	n.SetLimits(idle, mx)
	if in.Wake != nil {
		var bad string
		if n.Wake, bad = message.ParseWakeArg(st, in.Wake); bad != "" {
			fmt.Fprint(env.Warner(), bad)
			return NudgeResult{}, define.Errorf(define.CodeInvalidArgument, "nudge: --wake の値が正しくありません")
		}
	}
	rows, err := n.Run()
	if err != nil {
		var le reminder.ErrLive
		var ce reminder.ErrConfig
		switch {
		case errors.As(err, &le):
			return NudgeResult{}, &define.Error{Code: define.CodeUnavailable, Message: err.Error(), Reasons: []string{agent.ReasonHerdrUnavailable}}
		case errors.As(err, &ce):
			return NudgeResult{}, define.Errorf(define.CodeFailedPrecondition, "%s", err.Error())
		}
		return NudgeResult{}, define.Errorf(define.CodeInternal, "%s", err.Error())
	}
	r := NudgeResult{Rows: make([]NudgeRow, 0, len(rows))}
	for _, x := range rows {
		r.Rows = append(r.Rows, NudgeRow{Agent: x.Agent, Task: x.Task, Result: x.Result, Reason: x.Reason})
	}
	return r, nil
}

// NoChange は tb reminder check で新しく出すものが無いときの終了コード。
const NoChange = reminder.NoChange
