package notify

// 通知の規則を見る・流す操作(tb notify rules show / run)と、tb の入口が直接使っていた通知の部品(ADR 0008)。

import (
	"context"
	"fmt"
	"strings"

	"github.com/imohiyoko/API/define"

	"github.com/imohiyoko/herdrorchestrator/internal/app"
	"github.com/imohiyoko/herdrorchestrator/internal/kernel/config"
	"github.com/imohiyoko/herdrorchestrator/internal/kernel/store"
	"github.com/imohiyoko/herdrorchestrator/internal/notify"
	"github.com/imohiyoko/herdrorchestrator/internal/tickets"
)

// RulesShowReq は notify.rules.show の入力(無し)。
type RulesShowReq struct{}

// RulesRunReq は notify.rules.run の入力(無し)。
type RulesRunReq struct{}

// RulesRunResult は規則を流したあとの読み位置(E-<n> の数)。
type RulesRunResult struct {
	Seen    string       `api:"seen" json:"seen"`
	Pending *app.Pending `api:"pending,optional" json:"pending,omitempty"`
}

// SetPending は app.PendingSetter。
func (r *RulesRunResult) SetPending(p *app.Pending) { r.Pending = p }

func rulesOps(env *app.Env) []app.Op {
	show := readOp(env, "notify.rules.show", "cmd:notify:rules", "GET /v1/notify/rules", "通知の規則と誤りのある行(tb notify rules show)", rulesShow)
	run := app.Command(env, "notify.rules.run", app.Entry("cmd:notify:rules", "tb notify rules run"),
		func(_ context.Context, _ RulesRunReq) (RulesRunResult, error) {
			return withDB(env, func(db *store.DB) (RulesRunResult, error) {
				q := queue(db)
				q.ActiveSQL = tickets.LoadStatuses(db.DB, db.Session).SQLList("active", "review")
				_ = q.RunRules() // 規則の誤りで止めない(今と同じ)
				return RulesRunResult{Seen: q.SeenGet("rules:last")}, nil
			})
		},
		define.Doc("タスクの履歴を通知の規則に流す(tb notify rules run)"),
		define.Authz("cmd:notify:rules"),
		define.Expose(define.Internal, define.REST),
		define.HTTP("POST /v1/notify/rules/run"),
	)
	return []app.Op{show, run}
}

func rulesShow(db *store.DB, _ *notify.Q, _ RulesShowReq) (string, error) {
	var w strings.Builder
	body, src, _ := config.Lookup(db.DB, db.Session, "notify-rules")
	fmt.Fprintf(&w, "# notify-rules(出どころ: %s)。書くのは人だけ: tb config set notify-rules < 規則のファイル\n", src)
	rules, bad := notify.ParseRules(body)
	if bad != "" {
		var b strings.Builder
		for _, l := range strings.Split(bad, "\n") { // sed 's/^/#   /' <<<"$NRULE_ERR"(最後の空行にも付く)
			b.WriteString("#   " + l + "\n")
		}
		fmt.Fprintf(&w, "# 誤りのある行(飛ばしています):\n%s\n", strings.TrimRight(b.String(), "\n"))
	}
	trs := notify.TeamRules(db.DB, db.Session, rules)
	if len(rules) == 0 && len(trs) == 0 {
		fmt.Fprintln(&w, "(規則なし。今の決め打ちの通知だけが動きます)")
		return w.String(), nil
	}
	line := func(r notify.Rule) string {
		conds := ""
		if len(r.Conds) > 0 {
			conds = strings.Join(r.Conds, " ") + " "
		}
		return fmt.Sprintf("%s %s-> %s", r.Kind, conds, strings.Join(r.Sinks, " "))
	}
	for _, r := range rules {
		fmt.Fprintf(&w, "%d 行目\t%s\n", r.Line, line(r))
	}
	if len(trs) > 0 {
		fmt.Fprintf(&w, "# チームの規則(tb team set。そのチームのチケットには全体の規則でなくこれが当たる: %s)\n", strings.Join(teamNames(trs), " "))
		for _, r := range trs {
			fmt.Fprintf(&w, "team:%s %d 行目\t%s\n", r.Team, r.TeamLine, line(r))
		}
	}
	return w.String(), nil
}

// teamNames は notify を上書きしたチームの名前(規則の順で重なりなし)。
func teamNames(trs []notify.Rule) []string {
	var out []string
	for _, r := range trs {
		if len(out) == 0 || out[len(out)-1] != r.Team {
			out = append(out, r.Team)
		}
	}
	return out
}

// Hash は通知の本文の hash(tb notify hash。notifier agent が ack に返す)。
func Hash(s string) string { return notify.Hash(s) }

// LogDir は通知の出力の置き場(tb notify tail が stdout.log を読む)。
func LogDir() string { return notify.Dir() }
