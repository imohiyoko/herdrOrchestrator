package approval

// 判定を前もって見る操作(tb can / tb approval <操作>)。実際の判定と同じ規則で決めて、どの規則で決まったかを出す(読むだけ。ADR 0008)。

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/imohiyoko/API/define"

	"github.com/imohiyoko/herdrorchestrator/internal/app"
	appgh "github.com/imohiyoko/herdrorchestrator/internal/app/gh"
	japproval "github.com/imohiyoko/herdrorchestrator/internal/approval"
	"github.com/imohiyoko/herdrorchestrator/internal/kernel/store"
	"github.com/imohiyoko/herdrorchestrator/internal/message"
)

// CanReq は approval.can の入力。Who は主体(human か agent 名)、Op は操作(send:task など)、Target は対象。
type CanReq struct {
	Who    string `api:"who"`
	Op     string `api:"op"`
	Target string `api:"target"`
}

// CheckReq は approval.check の入力。Act は操作のパターン、By は主体(空なら人)。
// To と Text があれば、送信の文面のリスク評価も出す(Kind は送信の種別、Sender は送り手の名前。分からなければ ?、pane の外なら空)。
type CheckReq struct {
	Act    string `api:"act"`
	By     string `api:"by,optional"`
	To     string `api:"to,optional"`
	Text   string `api:"text,optional"`
	Kind   string `api:"kind,optional"`
	Sender string `api:"sender,optional"`
	Risk   bool   `api:"risk,optional"`
}

// VerdictResult は判定(allow / ask / hold / deny)と、tb が標準出力に出す文字列。
type VerdictResult struct {
	Verdict string `api:"verdict" json:"verdict"`
	Text    string `api:"text" json:"text"`
}

func canOps(env *app.Env) []app.Op {
	pass := func(context.Context, *app.Env, string, any) app.Decision { return app.Decision{} }
	can := app.Query(env, "approval.can", pass,
		func(_ context.Context, in CanReq) (VerdictResult, error) {
			if in.Who == "" || in.Op == "" || in.Target == "" {
				return VerdictResult{}, define.Errorf(define.CodeInvalidArgument, "can [<主体>] <操作> <対象>")
			}
			return withVerdict(env, func(db *store.DB) VerdictResult {
				v, rules := Can(db.DB, db.Session, in.Who, in.Op, in.Target)
				var b strings.Builder
				fmt.Fprintln(&b, v)
				for _, r := range rules {
					fmt.Fprintf(&b, "rule: %s\n", r)
				}
				return VerdictResult{Verdict: v, Text: b.String()}
			})
		},
		define.Doc("主体が操作を対象にできるか(tb can。実際の判定と同じ規則で allow / ask / hold / deny を 1 つに決める。読むだけ)"),
		define.Authz("cmd:agent:can"),
		define.Expose(define.Internal, define.REST),
		define.HTTP("GET /v1/can"),
	)
	check := app.Query(env, "approval.check", pass,
		func(_ context.Context, in CheckReq) (VerdictResult, error) {
			if in.Act == "" {
				return VerdictResult{}, define.Errorf(define.CodeInvalidArgument, "approval <操作>")
			}
			return withVerdict(env, func(db *store.DB) VerdictResult {
				j := japproval.NewJudge(db.DB, db.Session)
				v, rule := j.Of(in.Act, in.By)
				s := fmt.Sprintf("%s\nrule: %s\n", v, rule)
				if in.Risk {
					s += japproval.Eval(j.Collect(in.Sender, in.To, in.Kind, in.Text)).Format()
				}
				return VerdictResult{Verdict: v, Text: s}
			})
		},
		define.Doc("操作のパターンの判定と、送信の文面のリスク評価(tb approval <操作>。読むだけ)"),
		define.Authz("cmd:approval:check"),
		define.Expose(define.Internal, define.REST),
		define.HTTP("GET /v1/approval/check"),
	)
	return []app.Op{can, check}
}

func withVerdict(env *app.Env, f func(*store.DB) VerdictResult) (VerdictResult, error) {
	db, done, err := env.DB()
	if err != nil {
		return VerdictResult{}, define.Errorf(define.CodeInternal, "%s", err.Error())
	}
	defer done()
	return f(db), nil
}

// Can は tb can の判定: who が op を target にできるか(allow / ask / hold / deny)と、決めた規則。
func Can(db *sql.DB, session, who, op, target string) (string, []string) {
	j := japproval.NewJudge(db, session)
	verdict := "allow"
	out := func(rules ...string) (string, []string) { return verdict, rules }
	if op == "role:change" && j.Roles.Exists(target) {
		verdict = "deny"
		return out("役割 " + target + " の定義があるため、台帳のロールは効かない(tb role-set は止まる)")
	}
	if who == "human" {
		if strings.HasPrefix(op, "send:") {
			verdict = "deny"
			return out("tb send は agent の pane から使う(人の端末には送信者がいない。人は herdr で直接話す)")
		}
		if op == "agent:stop" {
			if p, ok := j.Roles.ProtectReason(target); ok {
				verdict = "deny"
				return out("protect: " + p + "(人が設定 protect から外すまで止められない)")
			}
		}
		return out("人の端末からはそのまま実行できる")
	}
	if who == target && (strings.HasPrefix(op, "send:") || op == "role:change") {
		verdict = "deny"
		return out("自分自身には使えない")
	}
	if who == target && op == "agent:read" {
		return out("本人はそのまま読める(tb peek)")
	}
	switch {
	case op == "send:task" || op == "send:info" || op == "send:answer":
		d := message.Mode(j, who, target, op[len("send:"):], false)
		if d.Mode == "block" {
			verdict = "deny"
			return out(d.Rule)
		}
		v, rule := j.Of(op+":"+target, who)
		if v != "allow" {
			verdict = v
		} else if d.Mode == "hold" {
			verdict = "hold"
		}
		r := d.Rule
		if d.Mode == "hold" {
			r += "(届けず宛先の inbox に置く)"
		}
		return out(r, "認可: "+rule)
	case op == "agent:stop":
		if p, ok := j.Roles.ProtectReason(target); ok {
			verdict = "deny"
			return out("protect: " + p)
		}
		v, rule := j.Of(op+":"+target, who)
		verdict = v
		return out(rule)
	case op == "agent:flag" || op == "role:change":
		if r, ok := j.GrantOf(who, op, target); ok {
			return out(r)
		}
		if op == "agent:flag" {
			verdict = "deny"
			return out("policy に agent:flag を許す行がない")
		}
		v, rule := j.Of("role:change", who)
		verdict = v
		return out(rule)
	case strings.HasPrefix(op, "human:"): // 既定では人だけの操作。human: から書いた policy の行で allow されたときだけ
		if r, ok := j.GrantOf(who, op, target); ok {
			return out(r)
		}
		verdict = "deny"
		return out("policy に " + op + " を許す行がない(既定は人だけ)")
	case strings.HasPrefix(op, "approve:"):
		if who == target {
			verdict = "deny"
			return out("自分の依頼は承認できない")
		}
		if r, ok := j.GrantOf(who, op, target); ok {
			return out(r + "(--always・--all 系・spawn-freeze 中・deny の例外は、人か human:approve / human:approve-always を許された agent だけ)")
		}
		verdict = "deny"
		return out("policy に " + op + " " + target + " を許す approve の行がない(承認は人だけ)")
	}
	if strings.HasPrefix(op, "gh:") { // tb gh と同じ照合(owner/repo は大文字・小文字を区別しない)
		tier, rule := appgh.Judge(db, session, who, op, target)
		verdict = japproval.Value(tier)
		return out(rule)
	}
	v, rule := j.Of(op+":"+target, who)
	verdict = v
	return out(rule)
}
