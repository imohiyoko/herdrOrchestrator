package agent

// 眠らせる(agent.sleep)・起こす(agent.wake)。ADR 0010 の段 A。
// 眠り = pane を閉じるが、会話(session)・役割・親子・作業ディレクトリ・置き場所を台帳に残し、用があれば仕組みが起こしてよい状態。
// 起こすのは会話の再開(resume)だけで、再開できなければ新しい会話にはせず stopped にして人に知らせる。
// 届け物の経路(tb send・nudge・scheduler)から起こすのは段 B、眠らせる job と always-on は段 C。

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/imohiyoko/API/define"

	"github.com/imohiyoko/herdrorchestrator/internal/agents"
	"github.com/imohiyoko/herdrorchestrator/internal/app"
	"github.com/imohiyoko/herdrorchestrator/internal/approval"
	"github.com/imohiyoko/herdrorchestrator/internal/kernel/store"
	"github.com/imohiyoko/herdrorchestrator/internal/kernel/transport"
	"github.com/imohiyoko/herdrorchestrator/internal/limits"
	"github.com/imohiyoko/herdrorchestrator/internal/notify"
)

// SleepReq は agent.sleep の入力。
type SleepReq struct {
	Name string `api:"name,path"`
}

// WakeReq は agent.wake の入力。
type WakeReq struct {
	Name   string `api:"name,path"`
	Prompt string `api:"prompt,optional"` // 起こしたあとに渡す最初の指示(4000 字まで)
}

// SleepResult は agent.sleep / agent.wake の結果。
type SleepResult struct {
	Name string `api:"name" json:"name"`
	// Out は tb の文言(「<名前> sleeping (…)」など)。
	Out     string       `api:"out" json:"out"`
	Pending *app.Pending `api:"pending,optional" json:"pending,omitempty"`
}

// SetPending は app.PendingSetter の実装。
func (r *SleepResult) SetPending(p *app.Pending) { r.Pending = p }

// sleepGate は agent:sleep / agent:wake の門(ADR 0010 の 4): 人と仕組み(system:<名前>)は通す。
// agent は policy の agent:<op>:<名前> が allow のときだけ(既定は deny)。承認待ちには積まない(届け物の途中で人を待たない)。
func sleepGate[In any](op string, name func(In) string, args func(In) string, pre func(In) error) app.Gate {
	return func(_ context.Context, env *app.Env, who string, v any) app.Decision {
		in := v.(In)
		if err := pre(in); err != nil {
			return app.Decision{Err: err}
		}
		if who == "human" || strings.HasPrefix(who, "system:") {
			return app.Decision{}
		}
		_, err := withDB(env, func(db *store.DB) (struct{}, error) {
			t := name(in)
			val, rule := approval.NewJudge(db.DB, db.Session).Of("agent:"+op+":"+t, who)
			if val == "allow" {
				return struct{}{}, nil
			}
			ts := env.NowString()
			_, _ = db.Exec(`INSERT INTO main.agent_ops (herdr_session, op, target, args, requested_by, status, result, created_at, decided_at) VALUES (?,?,?,?,?, 'rejected', ?, ?, ?)`,
				db.Session, op, t, args(in), who, "認可: "+rule, ts, ts)
			return struct{}{}, &define.Error{Code: define.CodePermissionDenied, Message: "agent:" + op + " " + t + " は実行できません(" + val + "。" + rule + "。眠らせる・起こすのは人と仕組みだけ。agent に渡すなら policy で allow)", Reasons: []string{ReasonOpDenied}}
		})
		return app.Decision{Err: err}
	}
}

func sleepOp(env *app.Env) app.Op {
	return app.Command(env, "agent.sleep",
		sleepGate("sleep", func(in SleepReq) string { return in.Name }, func(SleepReq) string { return "{}" }, func(in SleepReq) error { return validName(in.Name) }),
		func(ctx context.Context, in SleepReq) (SleepResult, error) {
			who := by(ctx)
			return withDB(env, func(db *store.DB) (SleepResult, error) {
				r := SleepContext(ctx, db, in.Name, who)
				agents.RecordOp(db.DB, db.Session, "sleep", in.Name, "{}", who, r.Code, r.Out)
				if err := r.Err(); err != nil {
					return SleepResult{}, err
				}
				return SleepResult{Name: in.Name, Out: r.Out}, nil
			})
		},
		define.Doc("agent を眠らせる(会話を残して pane を閉じる。tb agent sleep)"),
		define.Authz("cmd:agent:sleep", define.Resource("agent", "name")),
		define.Expose(define.Internal, define.REST),
		define.HTTP("POST /v1/agents/{name}/sleep"),
	)
}

func wakeArgs(in WakeReq) string {
	if in.Prompt == "" {
		return "{}"
	}
	return jsonArgs("prompt", in.Prompt)
}

func wakeOp(env *app.Env) app.Op {
	return app.Command(env, "agent.wake",
		sleepGate("wake", func(in WakeReq) string { return in.Name }, wakeArgs, func(in WakeReq) error {
			if err := validName(in.Name); err != nil {
				return err
			}
			if utf8.RuneCountInString(in.Prompt) > 4000 {
				return define.Errorf(define.CodeInvalidArgument, "agent wake: --prompt は 4000 字まで")
			}
			return nil
		}),
		func(ctx context.Context, in WakeReq) (SleepResult, error) {
			who := by(ctx)
			return withDB(env, func(db *store.DB) (SleepResult, error) {
				r := WakeContext(ctx, db, in.Name, in.Prompt, who, env.Warner())
				agents.RecordOp(db.DB, db.Session, "wake", in.Name, wakeArgs(in), who, r.Code, r.Out)
				if err := r.Err(); err != nil {
					return SleepResult{}, err
				}
				return SleepResult{Name: in.Name, Out: r.Out}, nil
			})
		},
		define.Doc("眠っている agent を同じ会話で起こす(tb agent wake)"),
		define.Authz("cmd:agent:wake", define.Resource("agent", "name")),
		define.Expose(define.Internal, define.REST),
		define.HTTP("POST /v1/agents/{name}/wake"),
	)
}

// stateOf は台帳の状態(行が無ければ空)。
func stateOf(db *store.DB, name string) string {
	var s string
	_ = db.QueryRow(`SELECT state FROM agents WHERE name=?`, name).Scan(&s)
	return s
}

// leased は name の借用を取って f を呼ぶ(f の ctx は借用の期限より短い)。取れなければ Code 1。
func leased(ctx context.Context, db *store.DB, name, by, purpose string, f func(ctx context.Context) Result) Result {
	ttl := agents.LeaseTTL()
	holder := agents.NewHolder(by)
	ok, err := agents.AcquireLease(db.DB, db.Session, name, holder, purpose, ttl)
	if err != nil {
		return Result{Code: 1, Out: name + " の借用を取れません(台帳に書けない: " + err.Error() + ")"}
	}
	if !ok {
		h, p := agents.LeaseHolder(db.DB, db.Session, name)
		return Result{Code: 1, Out: name + " はほかの操作の途中です(" + p + " " + h + ")。終わってからもう一度"}
	}
	defer agents.ReleaseLease(db.DB, db.Session, name, holder)
	wctx, cancel := context.WithTimeout(ctx, agents.LeaseWork(ttl))
	defer cancel()
	return f(wctx)
}

// unknownOutcome は外への操作(pane を閉じる・起動)の結果が分からないまま期限を過ぎたとき(ADR 0010 の 1a):
// 自動で引き継がず、台帳を stopped にして人に知らせる。
func unknownOutcome(db *store.DB, name, what string) Result {
	ts := nowTS()
	_, _ = db.Exec(`UPDATE main.agents SET state='stopped', stopped_at=?, updated_at=? WHERE herdr_session=? AND name=?`, ts, ts, db.Session, name)
	msg := name + " を" + what + "途中で時間切れになり、結果が分かりません。台帳は stopped にしました。herdr の画面で " + name + " の pane を確かめ、要るなら tb agent revive " + name
	notify.New(db.DB, db.Session).Emit(notify.Event{Type: "warning", Ref: "agent-" + name + "-unknown-" + ts, A: msg})
	return Result{Code: 11, Out: msg}
}

// Sleep は agent を眠らせる(門を通ったあと)。by は依頼した主体。
func Sleep(db *store.DB, name, by string) Result {
	return SleepContext(context.Background(), db, name, by)
}

// SleepContext は Sleep に ctx を足したもの。
// 眠らせるのは、動いていて、idle か done で、同じ会話に戻れる(kind が resume に対応し、session が分かる)agent だけ。
// 保護(protect)は眠りを止めない(protect は「消さない・会話を捨てない・人以外が止めない」。ADR 0010 の 5)。
func SleepContext(ctx context.Context, db *store.DB, name, by string) Result {
	if by == name {
		return Result{Code: 1, Out: "自分自身は眠らせられません"}
	}
	return leased(ctx, db, name, by, "sleep", func(ctx context.Context) Result {
		live, err := agents.SyncLiveContext(ctx, db.DB, db.Session)
		if err != nil {
			return Result{Code: 11, Out: "herdr agent list に失敗しました"}
		}
		a, ok := agents.LiveOf(live, name)
		if !ok {
			if msg, other := agents.OtherSession(db.DB, db.Session, name); other {
				return Result{Code: 1, Out: msg}
			}
			if s := stateOf(db, name); s == "sleeping" {
				return Result{Code: 1, Out: name + " はもう眠っています"}
			}
			return Result{Code: 1, Out: name + " は動いていません"}
		}
		if s := stateOf(db, name); s != "running" {
			return Result{Code: 1, Out: name + " は " + orStr(s, "台帳に無い") + " のため眠らせません(running のときだけ)"}
		}
		pane := a.PaneID
		if pane == "" {
			return Result{Code: 1, Out: name + " の pane が分かりません"}
		}
		if s := LiveStatus(a); s != "idle" && s != "done" {
			return Result{Code: 1, Out: name + " は " + orStr(s, "状態不明") + " のため眠らせません(idle か done のときだけ)"}
		}
		row := RegRowOf(db, name)
		if m, ok := KindRequire(row.Kind, "resume", "同じ会話に戻れないので眠らせません"); !ok {
			return Result{Code: 12, Out: m}
		}
		// session は herdr から取り直す(/new や /clear で会話が変わったあと、同期より先に眠らせても古い会話を戻さない)
		sess := a.AgentSession.Value
		if sess == "" {
			sess = row.Sess
		}
		if sess == "" {
			return Result{Code: 1, Out: name + " の session id が分かりません。同じ会話に戻れないので眠らせません"}
		}
		var at agents.Placement
		var ws, tab sql.NullString
		_ = db.QueryRow(`SELECT workspace_id, tab_id FROM agent_activity WHERE session_id=? OR pane_id=? ORDER BY session_id=? DESC, updated_at DESC LIMIT 1`, sess, pane, sess).Scan(&ws, &tab)
		at.Workspace, at.Tab = ws.String, tab.String
		if ctx.Err() != nil {
			return Result{Code: 11, Out: name + " を眠らせる前に時間切れになりました(何も変えていません)"}
		}
		if closed, err := agents.SleepPaneContext(ctx, db.DB, db.Session, name, pane, sess, at); err != nil {
			if closed { // pane は閉じたが台帳に書けない: 次の同期で stopped になる(勝手には起きない)
				return Result{Code: 1, Out: name + " の pane " + pane + " を閉じましたが、台帳を sleeping にできませんでした(" + err.Error() + ")。止まったものとして扱われます。戻すなら tb agent revive " + name}
			}
			if ctx.Err() != nil {
				return unknownOutcome(db, name, "眠らせる(pane "+pane+" を閉じる)")
			}
			return Result{Code: 11, Out: "pane " + pane + " を閉じられません"}
		}
		return Result{Code: 0, Out: name + " sleeping (session " + sess + "。起こすときは tb agent wake " + name + "。届け物での自動の起こしはまだありません)"}
	})
}

// ReserveWake は起こす枠の確保(ADR 0010 の 3): 動作中の上限(running と waking を数える)と空きメモリを確かめ、
// 足りれば台帳を sleeping → waking にする。確かめと書き込みは 1 つのトランザクション(BEGIN IMMEDIATE。DB 全体で直列)。
// 確保できなければ理由(空なら確保した)。sleeping でなければ ok=false。
func ReserveWake(db *store.DB, name string) (why string, ok bool) {
	if w := MemoryShort(limits.Load(db.DB, db.Session)); w != "" {
		return w + "。起こしません", false
	}
	max, lim := limits.Load(db.DB, db.Session).Max("max_running_agents")
	ctx := context.Background()
	c, err := db.Conn(ctx)
	if err != nil {
		return err.Error(), false
	}
	defer c.Close()
	if _, err := c.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return err.Error(), false
	}
	done := false
	defer func() {
		if !done {
			_, _ = c.ExecContext(ctx, "ROLLBACK")
		}
	}()
	var n int
	// 起こしている途中(waking)は、借用が生きているものだけ数える(起こす側が落ちて残った行は、次の同期が片付ける)
	if err := c.QueryRowContext(ctx, `SELECT COUNT(*) FROM main.agents WHERE herdr_session=? AND (state='running' OR (state='waking' AND `+agents.LiveLeaseSQL+`))`, db.Session).Scan(&n); err != nil {
		return err.Error(), false
	}
	if limits.Exceeds(n+1, max, lim) {
		return fmt.Sprintf("動作中の agent が上限です(動作中 %d、上限 max_running_agents=%d)。起こしません", n, max), false
	}
	ts := nowTS()
	res, err := c.ExecContext(ctx, `UPDATE main.agents SET state='waking', updated_at=? WHERE herdr_session=? AND name=? AND state='sleeping'`, ts, db.Session, name)
	if err != nil {
		return err.Error(), false
	}
	if k, _ := res.RowsAffected(); k != 1 {
		return name + " は眠っていません", false
	}
	if _, err := c.ExecContext(ctx, "COMMIT"); err != nil {
		return err.Error(), false
	}
	done = true
	return "", true
}

// Wake は眠っている agent を起こす(門を通ったあと)。
func Wake(db *store.DB, name, prompt, by string, stderr io.Writer) Result {
	return WakeContext(context.Background(), db, name, prompt, by, stderr)
}

// WakeContext は Wake に ctx を足したもの。起こすのは state='sleeping' の agent だけ(stopped は人や判定役が止めたので起こさない)。
// 順番: 借用 → 枠の確保(sleeping → waking)→ 同じ会話で起動(resume のみ)→ 最初の指示 → running。
// 起こせなければ(cwd・session が無い、起動の失敗)新しい会話にはせず stopped にして人に知らせる。上限なら sleeping のまま(Code 4)。
func WakeContext(ctx context.Context, db *store.DB, name, prompt, by string, stderr io.Writer) Result {
	return leased(ctx, db, name, by, "wake", func(ctx context.Context) Result {
		switch s := stateOf(db, name); s {
		case "sleeping":
		case "":
			if msg, other := agents.OtherSession(db.DB, db.Session, name); other {
				return Result{Code: 1, Out: msg}
			}
			return Result{Code: 1, Out: name + " は台帳にありません"}
		default:
			hint := ""
			if s == "stopped" {
				hint = "。止まっている agent を戻すなら tb agent revive " + name
			}
			return Result{Code: 1, Out: name + " は " + s + " のため起こしません(眠っている agent だけ)" + hint}
		}
		row := RegRowOf(db, name)
		if m, ok := KindRequire(row.Kind, "resume", "同じ会話に戻れないので起こしません"); !ok {
			return wakeFailed(db, name, m, 12)
		}
		if row.Sess == "" {
			return wakeFailed(db, name, name+" の session id が台帳にありません。新しい会話にはしません", 1)
		}
		if row.Cwd == "" || !IsDir(row.Cwd) {
			return wakeFailed(db, name, name+" の作業ディレクトリがありません("+orStr(row.Cwd, "未記録")+")。新しい会話にはしません", 1)
		}
		// 枠を数える前に同期する: 起こす側が落ちて waking のまま残った行(借用切れ)を、一覧に居れば running にして数えに入れる
		if _, err := agents.SyncLiveContext(ctx, db.DB, db.Session); err != nil {
			return Result{Code: 11, Out: "herdr agent list に失敗しました(" + name + " は眠ったまま)"}
		}
		if why, ok := ReserveWake(db, name); !ok {
			return Result{Code: 4, Out: name + ": " + why}
		}
		var kill, kreason, kby, kat, ksess sql.NullString
		_ = db.QueryRow(`SELECT killable, killable_reason, killable_by, killable_at, killable_session FROM agents WHERE name=?`, name).Scan(&kill, &kreason, &kby, &kat, &ksess)
		r := ReviveAt(ctx, db, name, false, "", prompt, by, transport.Place{}, "unknown", stderr)
		if r.Code != 0 {
			var pane string
			_ = db.QueryRow(`SELECT COALESCE(pane_id,'') FROM agents WHERE name=?`, name).Scan(&pane)
			if pane != "" { // 起動はしたが人の操作待ち(pane は残っている)。動いているものとして扱う
				_, _ = db.Exec(`UPDATE main.agents SET state='running', updated_at=? WHERE herdr_session=? AND name=? AND state='waking'`, nowTS(), db.Session, name)
				notify.New(db.DB, db.Session).Emit(notify.Event{Type: "warning", Ref: "agent-" + name + "-wake-" + nowTS(), A: r.Out})
				return r
			}
			return wakeFailed(db, name, r.Out, r.Code) // 起動(herdr agent start)は期限で止めないので、結果は分かっている
		}
		ts := nowTS()
		// 眠りは同じ命の続きなので、止めてよいかの判定は起こす前の値に戻す(stale の判定は session と活動の時刻で続けて効く)
		res, err := db.Exec(`UPDATE main.agents SET state='running', woke_at=?, wake_count=wake_count+1, updated_at=?,
		    sleep_workspace_id=NULL, sleep_tab_id=NULL,
		    killable=COALESCE(?, killable), killable_reason=?, killable_by=?, killable_at=?, killable_session=?
		    WHERE herdr_session=? AND name=? AND state='waking'`, ts, ts, kill, kreason, kby, kat, ksess, db.Session, name)
		if err == nil {
			if k, e := res.RowsAffected(); e != nil {
				err = e
			} else if k != 1 {
				err = fmt.Errorf("台帳の行が waking ではありません")
			}
		}
		if err != nil { // 起動はしている。借用を返したあとの同期が、一覧にいるので running にする
			return Result{Code: 1, Out: name + " を起動しました(pane " + r.Pane + ")が、台帳を running にできませんでした(" + err.Error() + ")。次の tb agent list で running になります"}
		}
		out := strings.Replace(r.Out, name+" revived", name+" woke", 1)
		return Result{Code: r.Code, Out: out, Note: r.Note, Pane: r.Pane, WS: r.WS}
	})
}

// wakeFailed は起こせなかったとき(ADR 0010 の 6): 台帳を stopped にし(waking・sleeping から戻す)、人に知らせる。
func wakeFailed(db *store.DB, name, why string, code int) Result {
	ts := nowTS()
	_, _ = db.Exec(`UPDATE main.agents SET state='stopped', stopped_at=?, updated_at=? WHERE herdr_session=? AND name=? AND state IN ('sleeping','waking')`, ts, ts, db.Session, name)
	msg := name + " を起こせませんでした: " + why + "。台帳は stopped にしました(戻すなら人が tb agent revive " + name + " [--fresh])"
	notify.New(db.DB, db.Session).Emit(notify.Event{Type: "warning", Ref: "agent-" + name + "-wake-" + ts, A: msg})
	if code == 0 {
		code = 1
	}
	return Result{Code: code, Out: msg}
}
