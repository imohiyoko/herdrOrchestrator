// Package team はチームの操作のアプリケーション API(ADR 0004 の段 3、ADR 0008。tb のサービス team)。
// チームの設定 team:<名前> を書けるのは人だけ(commands.tbl の cmd:team:set / rm)。読むのは誰でもよい。
package team

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/imohiyoko/API/define"

	"github.com/imohiyoko/herdrorchestrator/internal/agents"
	"github.com/imohiyoko/herdrorchestrator/internal/app"
	"github.com/imohiyoko/herdrorchestrator/internal/kernel/config"
	"github.com/imohiyoko/herdrorchestrator/internal/kernel/store"
	"github.com/imohiyoko/herdrorchestrator/internal/notify"
	"github.com/imohiyoko/herdrorchestrator/internal/teams"
	"github.com/imohiyoko/herdrorchestrator/internal/tickets"
)

// SetReq は team.set の入力(設定 team:<Name> を書く)。Shared なら共通の行(*)に書く。
type SetReq struct {
	Name   string `api:"name,path"`
	Body   string `api:"body"`
	Shared bool   `api:"shared,optional"`
}

// RmReq は team.rm の入力(設定 team:<Name> の行を消す。台帳とチケットの team の値は残す)。
type RmReq struct {
	Name   string `api:"name,path"`
	Shared bool   `api:"shared,optional"`
}

// ShowReq は team.show の入力。
type ShowReq struct {
	Name string `api:"name,path"`
	JSON bool   `api:"json,optional"`
}

// ListReq は team.list の入力。
type ListReq struct {
	JSON bool `api:"json,optional"`
}

// Result は team.set / team.rm の結果。Source は書いた・消したあとに読まれる行(db:<セッション> / db:* / none)。
type Result struct {
	Name    string       `api:"name" json:"name"`
	Source  string       `api:"source" json:"source"`
	Pending *app.Pending `api:"pending,optional" json:"pending,omitempty"`
}

// SetPending は app.PendingSetter。
func (r *Result) SetPending(p *app.Pending) { r.Pending = p }

// Member はチームのメンバー(台帳の agent)と、どう決まったか(ledger / members:<パターン>)。
type Member struct {
	Name  string `api:"name" json:"name"`
	State string `api:"state" json:"state"`
	By    string `api:"by" json:"by"`
}

// Value は本文に書いた 1 つのキーの値(何行でも書けるキーは改行でつなぐ)。
type Value struct {
	Key   string `api:"key" json:"key"`
	Value string `api:"value" json:"value"`
}

// Count はチームのチケットの、状態ごとの数。
type Count struct {
	Status string `api:"status" json:"status"`
	N      int    `api:"n" json:"n"`
}

// Info は 1 つのチーム。
type Info struct {
	Name    string   `api:"name" json:"name"`
	Source  string   `api:"source" json:"source"`
	Intake  string   `api:"intake,optional" json:"intake"`
	Lead    string   `api:"lead,optional" json:"lead"`
	Values  []Value  `api:"values,optional" json:"values"`
	Members []Member `api:"members,optional" json:"members"`
	Tickets []Count  `api:"tickets,optional" json:"tickets"`
}

// TextResult は表示の文字列(tb と同じ)と、型のある中身。
type TextResult struct {
	Text  string `api:"text" json:"text"`
	Teams []Info `api:"teams,optional" json:"teams,omitempty"`
}

// NotYet は、本文に書けるがまだ効かせていないキー(段 3 の続きの PR で効かせる)。
var NotYet = []string{"routes", "notify"}

func badName(name string) error {
	return define.Errorf(define.CodeInvalidArgument, "チーム名は英小文字で始まり、英小文字・数字・_・- の 32 字以内: %s", name)
}

func ierr(err error) error { return define.Errorf(define.CodeInternal, "%s", err.Error()) }

func withDB[T any](env *app.Env, f func(*store.DB) (T, error)) (T, error) {
	db, done, err := env.DB()
	if err != nil {
		var z T
		return z, ierr(err)
	}
	defer done()
	return f(db)
}

// Validate は本文の検査(誤りがあれば「team:<名前>: 」で始まる本文)。
func Validate(name, body string) string {
	t, bad := teams.Parse(name, body, tickets.Types)
	if bad == "" && len(t.Notify) > 0 {
		if _, nb := notify.ParseRules(strings.Join(t.Notify, "\n")); nb != "" {
			bad = "notify の規則: " + nb
		}
	}
	if bad == "" && len(t.Set) == 0 {
		bad = "本文に設定が 1 つもありません(" + strings.Join(teams.Keys, " ") + ")\n"
	}
	if bad != "" {
		return teams.Key(name) + ": " + strings.TrimRight(bad, "\n")
	}
	return ""
}

// Ops はチームの操作。
func Ops(env *app.Env) []app.Op {
	pass := func(context.Context, *app.Env, string, any) app.Decision { return app.Decision{} }
	set := app.Command(env, "team.set", app.Cmd("cmd:team:set", "tb team set"),
		func(ctx context.Context, in SetReq) (Result, error) {
			p, _ := define.PrincipalFrom(ctx)
			return withDB(env, func(db *store.DB) (Result, error) { return set(db, app.Who(p), in) })
		},
		define.Doc("チームの設定 team:<名前> を書く(tb team set。検査を通らない本文は書かない。人だけが既定)"),
		define.Authz("cmd:team:set", define.Resource("team", "name")),
		define.Expose(define.Internal, define.REST),
		define.HTTP("PUT /v1/teams/{name}"),
	)
	rm := app.Command(env, "team.rm", app.Cmd("cmd:team:rm", "tb team rm"),
		func(ctx context.Context, in RmReq) (Result, error) {
			p, _ := define.PrincipalFrom(ctx)
			return withDB(env, func(db *store.DB) (Result, error) { return rm(db, app.Who(p), in) })
		},
		define.Doc("チームの設定 team:<名前> の行を消す(tb team rm。台帳とチケットの team の値は残す。人だけが既定)"),
		define.Authz("cmd:team:rm", define.Resource("team", "name")),
		define.Expose(define.Internal, define.REST),
		define.HTTP("DELETE /v1/teams/{name}"),
	)
	show := app.Query(env, "team.show", pass,
		func(_ context.Context, in ShowReq) (TextResult, error) {
			return withDB(env, func(db *store.DB) (TextResult, error) { return showTeam(db, in) })
		},
		define.Doc("チームの設定・メンバー・受付のチケットの数(tb team show)"),
		define.Authz("cmd:team:show", define.Resource("team", "name")),
		define.Expose(define.Internal, define.REST),
		define.HTTP("GET /v1/teams/{name}"),
	)
	list := app.Query(env, "team.list", pass,
		func(_ context.Context, in ListReq) (TextResult, error) {
			return withDB(env, func(db *store.DB) (TextResult, error) { return listTeams(db, in) })
		},
		define.Doc("チームの一覧(tb team list)"),
		define.Authz("cmd:team:list"),
		define.Expose(define.Internal, define.REST),
		define.HTTP("GET /v1/teams"),
	)
	return []app.Op{set, rm, show, list}
}

func source(db *store.DB, name string) string {
	_, shared, ok := config.DBRow(db.DB, db.Session, teams.Key(name))
	switch {
	case !ok:
		return "none"
	case shared:
		return "db:*"
	}
	return "db:" + db.Session
}

func set(db *store.DB, who string, in SetReq) (Result, error) {
	if !teams.NameRE.MatchString(in.Name) {
		return Result{}, badName(in.Name)
	}
	body := strings.TrimRight(in.Body, "\n")
	if msg := Validate(in.Name, body); msg != "" {
		return Result{}, define.Errorf(define.CodeInvalidArgument, "%s\n(何も書いていません)", msg)
	}
	if err := config.DBPut(db.DB, db.Session, teams.Key(in.Name), body, "team", in.Shared, who); err != nil {
		return Result{}, ierr(err)
	}
	return Result{Name: in.Name, Source: source(db, in.Name)}, nil
}

func rm(db *store.DB, who string, in RmReq) (Result, error) {
	if !teams.NameRE.MatchString(in.Name) {
		return Result{}, badName(in.Name)
	}
	has, err := config.HasRow(db.DB, db.Session, teams.Key(in.Name), in.Shared)
	if err != nil {
		return Result{}, ierr(err)
	}
	if !has {
		where := "このセッション"
		if in.Shared {
			where = "共通(*)"
		}
		return Result{}, define.Errorf(define.CodeNotFound, "チーム %s の設定は%sの行にありません", in.Name, where)
	}
	if err := config.UnsetBy(db.DB, db.Session, teams.Key(in.Name), in.Shared, who); err != nil {
		return Result{}, ierr(err)
	}
	return Result{Name: in.Name, Source: source(db, in.Name)}, nil
}

// ledgerRow は台帳の 1 行(名前・状態・台帳の team)。
type ledgerRow struct{ name, state, team string }

// ledger は台帳の agent(名前の順)。
func ledger(db *store.DB) []ledgerRow {
	rows, err := db.Query(`SELECT name, COALESCE(state,''), COALESCE(team,'') FROM agents ORDER BY name`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []ledgerRow
	for rows.Next() {
		var r ledgerRow
		if rows.Scan(&r.name, &r.state, &r.team) == nil {
			out = append(out, r)
		}
	}
	return out
}

// membership は台帳の agent ごとのチーム(チーム名 → メンバー)。チームの設定と台帳は 1 回だけ読む。
func membership(db *store.DB, all []teams.Team) map[string][]Member {
	roles := agents.NewRoles(db.DB, db.Session)
	out := map[string][]Member{}
	for _, r := range ledger(db) {
		if t, by := teams.OfAmong(all, r.team, r.name, roles.Match); t != "" {
			out[t] = append(out[t], Member{Name: r.name, State: r.state, By: by})
		}
	}
	return out
}

func ticketCounts(db *store.DB, name string) []Count {
	out := []Count{}
	rows, err := db.Query(`SELECT status, COUNT(*) FROM tasks WHERE team=? GROUP BY status ORDER BY status`, name)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var c Count
		if rows.Scan(&c.Status, &c.N) == nil {
			out = append(out, c)
		}
	}
	return out
}

func info(db *store.DB, t teams.Team, ms map[string][]Member) Info {
	i := Info{Name: t.Name, Source: t.Src, Intake: t.Intake.String(), Lead: t.Lead, Values: []Value{},
		Members: ms[t.Name], Tickets: ticketCounts(db, t.Name)}
	for _, k := range teams.Keys {
		if v := value(t, k); v != "" {
			i.Values = append(i.Values, Value{k, v})
		}
	}
	if i.Members == nil {
		i.Members = []Member{}
	}
	return i
}

// value は本文に書いた値(表示の形。何行でも書けるキーは改行でつなぐ)。
func value(t teams.Team, k string) string {
	kv := func(kvs []teams.KV) string {
		var f []string
		for _, x := range kvs {
			f = append(f, x.K+"="+x.V)
		}
		return strings.Join(f, " ")
	}
	switch k {
	case "intake":
		return t.Intake.String()
	case "lead":
		return t.Lead
	case "members":
		return strings.Join(t.Members, " ")
	case "model":
		return t.Model
	case "limits":
		return kv(t.Limits)
	case "spawn":
		return kv(t.Spawn)
	case "routes":
		return strings.Join(t.Routes, "\n")
	case "notify":
		return strings.Join(t.Notify, "\n")
	case "roles":
		if t.RolesNone {
			return "-"
		}
		return kv(t.Roles)
	}
	return ""
}

func showTeam(db *store.DB, in ShowReq) (TextResult, error) {
	if !teams.NameRE.MatchString(in.Name) {
		return TextResult{}, badName(in.Name)
	}
	t, ok := teams.Load(db.DB, db.Session, in.Name)
	if !ok {
		return TextResult{}, define.Errorf(define.CodeNotFound, "チーム %s の設定がありません(tb team list で一覧、tb team set %s < 本文 で作る)", in.Name, in.Name)
	}
	i := info(db, t, membership(db, teams.All(db.DB, db.Session)))
	res := TextResult{Teams: []Info{i}}
	if in.JSON {
		b, _ := json.Marshal(i)
		res.Text = string(b) + "\n"
		return res, nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "team %s (%s)\n", t.Name, t.Src)
	pending := false
	for _, k := range teams.Keys {
		v := value(t, k)
		if v == "" {
			continue
		}
		note := ""
		for _, x := range NotYet {
			if x == k {
				note, pending = "  (まだ効きません)", true
			}
		}
		for j, line := range strings.Split(v, "\n") {
			label := k
			if j > 0 {
				label = ""
			}
			fmt.Fprintf(&b, "  %-8s %s%s\n", label, line, note)
		}
	}
	if len(i.Members) == 0 {
		b.WriteString("メンバー: (台帳にいません)\n")
	} else {
		var ms []string
		for _, m := range i.Members {
			by := "台帳"
			if p, ok := strings.CutPrefix(m.By, "members:"); ok {
				by = "members " + p
			}
			ms = append(ms, fmt.Sprintf("%s(%s、%s)", m.Name, m.State, by))
		}
		b.WriteString("メンバー: " + strings.Join(ms, " ") + "\n")
	}
	if len(i.Tickets) == 0 {
		b.WriteString("チケット: 0\n")
	} else {
		var f []string
		for _, c := range i.Tickets {
			f = append(f, fmt.Sprintf("%s %d", c.Status, c.N))
		}
		b.WriteString("チケット: " + strings.Join(f, " / ") + "\n")
	}
	if pending {
		b.WriteString("(「まだ効きません」の上書きは ADR 0004 の段 3 の続きで効かせます。今は保存と表示だけです)\n")
	}
	res.Text = b.String()
	return res, nil
}

func listTeams(db *store.DB, in ListReq) (TextResult, error) {
	var res TextResult
	all := teams.All(db.DB, db.Session)
	ms := membership(db, all)
	for _, t := range all {
		res.Teams = append(res.Teams, info(db, t, ms))
	}
	if in.JSON {
		out := res.Teams
		if out == nil {
			out = []Info{}
		}
		b, _ := json.Marshal(out)
		res.Text = string(b) + "\n"
		return res, nil
	}
	if len(res.Teams) == 0 {
		res.Text = "(チームはありません。tb team set <名前> < 本文 で作ります)\n"
		return res, nil
	}
	var b strings.Builder
	for _, i := range res.Teams {
		lead := i.Lead
		if lead == "" {
			lead = "-"
		}
		intake := i.Intake
		if intake == "" {
			intake = "-"
		}
		n := 0
		for _, c := range i.Tickets {
			n += c.N
		}
		fmt.Fprintf(&b, "%s\tlead=%s\tintake=%s\tmembers=%d\ttickets=%d\t%s\n", i.Name, lead, intake, len(i.Members), n, i.Source)
	}
	res.Text = b.String()
	return res, nil
}
