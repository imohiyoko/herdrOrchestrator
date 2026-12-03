package team

// チケットで仕事を頼む(ADR 0004 の段 4): tb team ask(チームの受付にチケットを作る)と tb team assign(lead が担当を決める)。
// 頼んだ側と頼まれた側は連絡(tb send)でなくチケットでつながり、知らせは次のまとめ(tb digest)で届く。

import (
	"context"
	"fmt"
	"strings"

	"github.com/imohiyoko/API/define"

	"github.com/imohiyoko/herdrorchestrator/internal/agents"
	"github.com/imohiyoko/herdrorchestrator/internal/app"
	"github.com/imohiyoko/herdrorchestrator/internal/app/ticket"
	"github.com/imohiyoko/herdrorchestrator/internal/kernel/store"
	"github.com/imohiyoko/herdrorchestrator/internal/kernel/util"
	"github.com/imohiyoko/herdrorchestrator/internal/teams"
	"github.com/imohiyoko/herdrorchestrator/internal/tickets"
)

// AskReq は team.ask の入力。Project が空なら、チームの受付(intake)の最初の project。
type AskReq struct {
	Team     string   `api:"team,path"`
	Title    string   `api:"title"`
	Project  string   `api:"project,optional"`
	Type     string   `api:"type,optional"`
	Priority string   `api:"priority,optional"`
	Desc     string   `api:"desc,optional"`
	Parent   string   `api:"parent,optional"` // 頼んだ側のチケット。子が親を blocks で止める(子が全部終わるまで agent は親を done にできない)
	Labels   []string `api:"labels,optional"`
}

// AssignReq は team.assign の入力(チームのチケットの担当を決める)。
type AssignReq struct {
	ID    string `api:"id,path"`
	Agent string `api:"agent"`
}

// AskResult は team.ask / team.assign の結果。
type AskResult struct {
	ID      string       `api:"id" json:"id"`
	Text    string       `api:"text" json:"text"`
	Pending *app.Pending `api:"pending,optional" json:"pending,omitempty"`
}

// SetPending は app.PendingSetter。
func (r *AskResult) SetPending(p *app.Pending) { r.Pending = p }

func askOps(env *app.Env) []app.Op {
	ask := app.Command(env, "team.ask", app.Entry("cmd:team:ask", "tb team ask"),
		func(ctx context.Context, in AskReq) (AskResult, error) {
			p, _ := define.PrincipalFrom(ctx)
			return ask(env, app.Who(p), in)
		},
		define.Doc("チームの受付にチケットを作って仕事を頼む(tb team ask。--parent で頼んだ側のチケットを blocks で止める)"),
		define.Authz("cmd:team:ask", define.Resource("team", "team")),
		define.Expose(define.Internal, define.REST),
		define.HTTP("POST /v1/teams/{team}/ask"),
	)
	assign := app.Command(env, "team.assign", app.Entry("cmd:team:assign", "tb team assign"),
		func(ctx context.Context, in AssignReq) (AskResult, error) {
			p, _ := define.PrincipalFrom(ctx)
			return assign(env, app.Who(p), in)
		},
		define.Doc("チームのチケットの担当を決める(tb team assign。人とそのチームの lead だけ)"),
		define.Authz("cmd:team:assign", define.Resource("ticket", "id")),
		define.Expose(define.Internal, define.REST),
		define.HTTP("POST /v1/tickets/{id}/assign"),
	)
	return []app.Op{ask, assign}
}

func denied(format string, a ...any) error {
	return &define.Error{Code: define.CodePermissionDenied, Message: fmt.Sprintf(format, a...)}
}

// MayAsk は who がチーム target に頼めるか(理由)。人は常に通る。agent は、どこかのチームの lead か、
// 自分のチームの routes に who から team:<target> へ通す行がある者(! の行に先に当たれば断る)。
func MayAsk(db *store.DB, who, target string) (bool, string) {
	if who == "human" || who == "" {
		return true, "human"
	}
	r := agents.NewRoles(db.DB, db.Session)
	if t, ok := r.TeamOf(who); ok {
		for _, line := range t.Routes {
			neg := strings.HasPrefix(line, "!")
			l, rest, _ := strings.Cut(strings.TrimPrefix(line, "!"), "->")
			to := strings.TrimSpace(rest)
			if i := strings.LastIndex(to, ":"); i >= 0 && strings.Contains(to[i+1:], "=") {
				to = strings.TrimSpace(to[:i])
			}
			if r.Match(who, strings.TrimSpace(l)) != 0 || !strings.HasPrefix(to, "team:") || !util.Glob(to, "team:"+target) {
				continue
			}
			if neg {
				return false, "team:" + t.Name + " の routes: " + line
			}
			return true, "team:" + t.Name + " の routes: " + line
		}
	}
	for _, t := range teams.All(db.DB, db.Session) {
		if t.Lead == who {
			return true, "team:" + t.Name + " の lead"
		}
	}
	return false, "lead でなく、自分のチームの routes に " + who + " -> team:" + target + " の行もない"
}

func ask(env *app.Env, who string, in AskReq) (AskResult, error) {
	if !teams.NameRE.MatchString(in.Team) {
		return AskResult{}, badName(in.Team)
	}
	if strings.TrimSpace(in.Title) == "" {
		return AskResult{}, define.Errorf(define.CodeInvalidArgument, "team ask: 題(--title)が必要です")
	}
	return ticket.Write(env, who, func(db *store.DB, st tickets.StatusSet, now string) (AskResult, error) {
		t, ok := teams.Load(db.DB, db.Session, in.Team)
		if !ok {
			return AskResult{}, define.Errorf(define.CodeNotFound, "チーム %s の設定がありません(tb team list)", in.Team)
		}
		if ok, why := MayAsk(db, who, in.Team); !ok {
			return AskResult{}, denied("%s はチーム %s に頼めません(%s)。頼めるのは人・各チームの lead と、自分のチームの routes に %s -> team:%s と書かれた agent です", who, in.Team, why, who, in.Team)
		}
		project := in.Project
		if project == "" && len(t.Intake.Projects) > 0 {
			project = t.Intake.Projects[0]
		}
		if project == "" {
			return AskResult{}, define.Errorf(define.CodeInvalidArgument, "team ask: チーム %s の受付に project が無いので -p <project> が必要です", in.Team)
		}
		if in.Parent != "" {
			if err := tickets.NeedID(in.Parent); err != nil {
				return AskResult{}, err
			}
			if ok, err := tickets.Exists(db.DB, in.Parent); err != nil || !ok {
				return AskResult{}, define.Errorf(define.CodeNotFound, "親のチケットがありません: %s", in.Parent)
			}
		}
		id, err := tickets.Add(db, st, tickets.AddSpec{Project: project, Title: in.Title, Type: in.Type, Priority: in.Priority, Desc: in.Desc,
			Labels: in.Labels, Team: in.Team}, env.Warner(), now)
		if err != nil {
			return AskResult{}, err
		}
		text := id + " をチーム " + in.Team + " の受付に作りました"
		if in.Parent != "" {
			if _, err := tickets.Link(db, id, "blocks", in.Parent, env.ActorOf(who), now); err != nil {
				return AskResult{}, err
			}
			text += "(" + in.Parent + " を止めます。" + id + " が終わるまで agent は " + in.Parent + " を done にできません)"
		}
		if t.Lead != "" {
			text += "。lead の " + t.Lead + " に次のまとめで知らせます"
		}
		return AskResult{ID: id, Text: text}, nil
	})
}

func assign(env *app.Env, who string, in AssignReq) (AskResult, error) {
	if err := tickets.NeedID(in.ID); err != nil {
		return AskResult{}, define.Errorf(define.CodeInvalidArgument, "%s", err.Error())
	}
	if !agents.NameRE.MatchString(in.Agent) {
		return AskResult{}, define.Errorf(define.CodeInvalidArgument, "team assign: 担当は agent 名: %s", in.Agent)
	}
	return ticket.Write(env, who, func(db *store.DB, st tickets.StatusSet, now string) (AskResult, error) {
		var team, status string
		if err := db.QueryRow(`SELECT COALESCE(team,''), status FROM tasks WHERE id=?`, in.ID).Scan(&team, &status); err != nil {
			return AskResult{}, define.Errorf(define.CodeNotFound, "チケットがありません: %s", in.ID)
		}
		if team == "" {
			return AskResult{}, define.Errorf(define.CodeFailedPrecondition, "%s はどのチームのチケットでもありません(担当の付け替えは tb update %s --owner)", in.ID, in.ID)
		}
		t, _ := teams.Load(db.DB, db.Session, team)
		if who != "human" && who != "" && who != t.Lead && !humanOK(db, who, "team-assign", team) {
			return AskResult{}, denied("%s の担当を決められるのは人とチーム %s の lead だけです(%s)", in.ID, team, who)
		}
		if st.Is(status, "done") || st.Is(status, "cancelled") {
			return AskResult{}, define.Errorf(define.CodeFailedPrecondition, "%s は終わっています(%s)", in.ID, status)
		}
		if _, err := tickets.Update(db, st, in.ID, []tickets.Change{{Field: "owner", Value: in.Agent}}, env.Warner(), now); err != nil {
			return AskResult{}, err
		}
		text := in.ID + " の担当を " + in.Agent + " にしました。本人に次のまとめで知らせます"
		if m, _ := teams.Of(db.DB, db.Session, in.Agent, agents.NewRoles(db.DB, db.Session).Match); m != team {
			text += "(" + in.Agent + " はチーム " + team + " のメンバーではありません)"
		}
		return AskResult{ID: in.ID, Text: text}, nil
	})
}
