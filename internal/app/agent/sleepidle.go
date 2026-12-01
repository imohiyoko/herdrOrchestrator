package agent

// 使われていない agent を眠らせる(ADR 0010 の 2。段 C。tb agent sleep --idle [--apply]、job agent-sleep)。
// 常に起きている agent はいない前提: 眠らせない agent は設定 always-on で agent ごとに指定する(既定は空)。
// limits の sleep_after(分)が 0 のあいだは誰も眠らせない(既定。今の動きを変えない)。

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"time"

	"github.com/imohiyoko/API/define"

	"github.com/imohiyoko/herdrorchestrator/internal/agents"
	"github.com/imohiyoko/herdrorchestrator/internal/app"
	"github.com/imohiyoko/herdrorchestrator/internal/kernel/herdr"
	"github.com/imohiyoko/herdrorchestrator/internal/kernel/store"
	"github.com/imohiyoko/herdrorchestrator/internal/limits"
	"github.com/imohiyoko/herdrorchestrator/internal/tickets"
)

// SleepIdleReq は agent.sleep.idle の入力。Apply が false なら眠らせずに、何をするかだけを返す。
type SleepIdleReq struct {
	Apply bool `api:"apply,optional"`
}

// SleepIdleResult は agent ごとの 1 行(tb の出力のまま)。
type SleepIdleResult struct {
	Lines   []string     `api:"lines" json:"lines"`
	Pending *app.Pending `api:"pending,optional" json:"pending,omitempty"`
}

// SetPending は app.PendingSetter。
func (r *SleepIdleResult) SetPending(p *app.Pending) { r.Pending = p }

func sleepIdleOp(env *app.Env) app.Op {
	return app.Command(env, "agent.sleep.idle",
		// 誰でも眠らせてよい主体(人・仕組み、または policy の agent:sleep:* が allow の agent)だけ
		sleepGate("sleep", func(SleepIdleReq) string { return "*" }, func(in SleepIdleReq) string {
			if in.Apply {
				return jsonArgs("idle", 1, "apply", 1)
			}
			return jsonArgs("idle", 1)
		}, func(SleepIdleReq) error { return nil }),
		func(ctx context.Context, in SleepIdleReq) (SleepIdleResult, error) {
			who := by(ctx)
			return withDB(env, func(db *store.DB) (SleepIdleResult, error) {
				return SleepIdleResult{Lines: SleepIdle(ctx, db, who, in.Apply, time.Now().UTC())}, nil
			})
		},
		define.Doc("使われていない待機中の agent を眠らせる(tb agent sleep --idle。limits の sleep_after が 0 なら何もしない。設定 always-on の agent は眠らせない)"),
		define.Authz("cmd:agent:sleep"),
		define.Expose(define.Internal, define.REST),
		define.HTTP("POST /v1/agents/sleep-idle"),
	)
}

// SleepIdle は眠らせる候補を判定し、apply なら眠らせる。1 agent 1 行:
//
//	sleep <名前>: <眠らせた結果>       (apply)
//	would-sleep <名前>: 最後のやりとりから N 分   (apply でない)
//	keep <名前>: <眠らせない理由>
//
// 眠らせるのは(ADR 0010 の 2 の 1〜6): idle / done、最後のやりとりから sleep_after 分、担当の active / review / blocked の
// チケットも承認待ちの依頼も無い、always-on に当たらない、同じ会話に戻れる、自分の子が動いていない。
// 1〜6 は借用を取ったあと pane を閉じる直前にもう一度確かめる(sleepWith の recheck)。
func SleepIdle(ctx context.Context, db *store.DB, by string, apply bool, now time.Time) []string {
	after, _ := strconv.Atoi(limits.Load(db.DB, db.Session).Get("sleep_after"))
	if after <= 0 {
		return []string{"sleep_after=0 のため誰も眠らせません(使うなら tb limits set sleep_after <分>。目安は 120)"}
	}
	live, err := agents.SyncLiveContext(ctx, db.DB, db.Session)
	if err != nil {
		return []string{"herdr agent list に失敗したため、この回は眠らせません"}
	}
	st := tickets.LoadStatuses(db.DB, db.Session)
	roles := agents.NewRoles(db.DB, db.Session)
	var out []string
	for _, a := range live {
		if stateOf(db, a.Name) != "running" { // tb の台帳に無い(人が herdr で直接立てた)agent は触らない
			continue
		}
		if by == a.Name {
			continue
		}
		why, idle := idleWhy(db, st, roles, a, "", after, now)
		if why != "" {
			out = append(out, "keep "+a.Name+": "+why)
			continue
		}
		if !apply {
			out = append(out, fmt.Sprintf("would-sleep %s: 最後のやりとりから %d 分", a.Name, idle))
			continue
		}
		name := a.Name
		// 閉じる直前の確かめ直し(借用を取ったあとに herdr から取り直した状態と会話で、1〜6 をもう一度)。
		// sleep_after・役割・チケットの状態の設定は判定のあとに変わりうるので、ここで読み直す
		r := sleepWith(ctx, db, name, by, func(c herdr.Agent, sess string) string {
			now, _ := strconv.Atoi(limits.Load(db.DB, db.Session).Get("sleep_after"))
			if now <= 0 {
				return "sleep_after=0 になった"
			}
			why, _ := idleWhy(db, tickets.LoadStatuses(db.DB, db.Session), agents.NewRoles(db.DB, db.Session), c, sess, now, time.Now().UTC())
			return why
		})
		agents.RecordOp(db.DB, db.Session, "sleep", name, jsonArgs("idle", 1), by, r.Code, r.Out)
		if r.Code != 0 {
			out = append(out, "keep "+name+": "+r.Out)
			continue
		}
		out = append(out, "sleep "+name+": "+r.Out)
	}
	if len(out) == 0 {
		out = append(out, "眠らせる候補はありません")
	}
	return out
}

// idleWhy は a を眠らせない理由(眠らせてよければ空)と、最後のやりとりからの分数。sess は会話(空なら herdr か台帳の値)。
func idleWhy(db *store.DB, st tickets.StatusSet, roles *agents.Roles, a herdr.Agent, sess string, after int, now time.Time) (string, int) {
	name := a.Name
	// 1. idle / done
	if s := LiveStatus(a); s != "idle" && s != "done" {
		return orStr(s, "状態不明") + " のため", 0
	}
	// 4. always-on
	if why, ok := roles.AlwaysOnReason(name); ok {
		return "always-on(" + why + ")", 0
	}
	// 5. 同じ会話に戻れる
	row := RegRowOf(db, name)
	if _, ok := KindRequire(row.Kind, "resume", ""); !ok {
		return "kind " + orStr(row.Kind, "不明") + " は会話の再開に対応していない", 0
	}
	if sess == "" {
		sess = a.AgentSession.Value
	}
	if sess == "" {
		sess = row.Sess
	}
	if sess == "" {
		return "session id が分からない", 0
	}
	// 2. 最後のやりとりから sleep_after 分
	last := lastActive(db, name, sess)
	if last.IsZero() {
		return "最後のやりとりの時刻が分からない", 0
	}
	idle := int(now.Sub(last) / time.Minute)
	if idle < after {
		return fmt.Sprintf("最後のやりとりから %d 分(sleep_after=%d)", idle, after), idle
	}
	// 3. 担当のチケット・承認待ちの依頼
	var open string
	_ = db.QueryRow(`SELECT COALESCE(group_concat(id, ' '),'') FROM tasks WHERE owner_agent=? AND status IN (`+st.SQLList("active", "review", "blocked")+`)`, name).Scan(&open)
	if open != "" {
		return "担当のチケットがある(" + open + ")", idle
	}
	if n := pendingRequests(db, name); n > 0 {
		return fmt.Sprintf("承認待ちの依頼がある(%d 件)", n), idle
	}
	// 6. 自分の子が動いていない
	var kids string
	_ = db.QueryRow(`SELECT COALESCE(group_concat(name, ','),'') FROM agents WHERE state IN (`+agents.Occupying+`) AND name<>?1
	  AND (spawned_by=?1 OR name IN (SELECT child FROM agent_parents WHERE parent=?1))`, name).Scan(&kids)
	if kids != "" {
		return "子が動いている(" + kids + ")", idle
	}
	return "", idle
}

// lastActive は最後のやりとりの時刻: 会話の最後のプロンプト・応答の終わり(agent_activity)と、起きた・作られた時刻の新しいほう。
// 起きた直後・作られた直後は、まだプロンプトが無くても眠らせない。
func lastActive(db *store.DB, name, sess string) time.Time {
	var p, s, w, c sql.NullString
	_ = db.QueryRow(`SELECT last_prompt_at, last_stop_at FROM agent_activity WHERE session_id=?`, sess).Scan(&p, &s)
	_ = db.QueryRow(`SELECT woke_at, created_at FROM agents WHERE name=?`, name).Scan(&w, &c)
	var last time.Time
	for _, v := range []sql.NullString{p, s, w, c} {
		if !v.Valid {
			continue
		}
		if t, err := time.Parse(time.RFC3339, v.String); err == nil && t.After(last) {
			last = t
		}
	}
	return last
}

// pendingRequests は name が依頼して承認待ちのもの(Q-<n>)の数。送信・agent の操作は元の表の状態を見る。
func pendingRequests(db *store.DB, name string) int {
	var n int
	_ = db.QueryRow(`SELECT COUNT(*) FROM requests r WHERE r.requester=? AND (
	    (r.source='cmd' AND r.status='pending')
	 OR (r.source='outbox' AND EXISTS (SELECT 1 FROM outbox o WHERE o.id=r.source_id AND o.status='pending'))
	 OR (r.source='agent_ops' AND EXISTS (SELECT 1 FROM agent_ops x WHERE x.id=r.source_id AND x.status='pending')))`, name).Scan(&n)
	return n
}
