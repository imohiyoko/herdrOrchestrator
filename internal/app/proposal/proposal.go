// Package proposal は改善提案の操作(tb proposal add / list / show / resolve。ADR 0008)。
package proposal

import (
	"context"
	"errors"
	"io"
	"regexp"
	"strconv"
	"strings"

	"github.com/imohiyoko/API/define"

	"github.com/imohiyoko/herdrorchestrator/internal/app"
	"github.com/imohiyoko/herdrorchestrator/internal/app/rowfmt"
	"github.com/imohiyoko/herdrorchestrator/internal/kernel/config"
	"github.com/imohiyoko/herdrorchestrator/internal/proposal"
)

var (
	// ReNo は提案の番号 P-<n>。
	ReNo   = regexp.MustCompile(`^P-[0-9]+$`)
	reRole = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}(\.md|\.conf)?$|^-$`)
)

// blank は core.sh の blank(ASCII の空白だけなら真)。
func blank(s string) bool { return strings.TrimFunc(s, config.IsSpace) == "" }

// no は P-<n> の n(大きすぎる番号は無い番号として 0)。
func no(s string) int64 {
	n, err := strconv.ParseInt(strings.TrimPrefix(s, "P-"), 10, 64)
	if err != nil {
		return 0
	}
	return n
}

// AddReq は proposal.add の入力。Role は roles/ のファイル名(全体に関わるなら -)。
type AddReq struct {
	Role  string `api:"role"`
	Title string `api:"title"`
	Text  string `api:"text"`
}

// AddResult は保存した提案。Delivered は設定役へ届けられたか。
type AddResult struct {
	ID        string `api:"id" json:"id"`
	Delivered bool   `api:"delivered" json:"delivered"`
}

// ListReq は proposal.list の入力。Status は open / applied / rejected(空なら全部)。
type ListReq struct {
	Status string `api:"status,optional"`
}

// TextResult は tb の出力そのまま。
type TextResult struct {
	Text string `api:"text" json:"text"`
}

// GetReq は proposal.show の入力。
type GetReq struct {
	ID string `api:"id,path"`
}

// ResolveReq は proposal.resolve の入力。
type ResolveReq struct {
	ID     string `api:"id,path"`
	Status string `api:"status"`
	Note   string `api:"note,optional"`
}

// ResolveResult は閉じた提案。
type ResolveResult struct {
	ID     string `api:"id" json:"id"`
	Status string `api:"status" json:"status"`
}

func pass(context.Context, *app.Env, string, any) app.Decision { return app.Decision{} }

func internal(err error) error { return define.Errorf(define.CodeInternal, "%s", err.Error()) }

// who は呼び手の主体(perms の書き方)。
func who(ctx context.Context) string {
	p, _ := define.PrincipalFrom(ctx)
	return app.Who(p)
}

// Ops は改善提案の操作。
func Ops(env *app.Env) []app.Op {
	return []app.Op{
		app.Command(env, "proposal.add", app.Entry("cmd:proposal:add", "tb proposal"),
			func(ctx context.Context, in AddReq) (AddResult, error) { return add(ctx, env, in) },
			define.Doc("改善提案を保存して設定役(projects の proposal の行)へ送る。提案者は呼び手の agent"),
			define.Authz("cmd:proposal:add"),
			define.Expose(define.Internal, define.REST),
			define.HTTP("POST /v1/proposals"),
		),
		app.Query(env, "proposal.list", pass,
			func(_ context.Context, in ListReq) (TextResult, error) { return list(env, in.Status) },
			define.Doc("改善提案の一覧(tb proposal list と同じ TSV)"),
			define.Authz("cmd:proposal:list"),
			define.Expose(define.Internal, define.REST),
			define.HTTP("GET /v1/proposals"),
		),
		app.Query(env, "proposal.show", pass,
			func(_ context.Context, in GetReq) (TextResult, error) { return show(env, in.ID) },
			define.Doc("改善提案の全文"),
			define.Authz("cmd:proposal:show"),
			define.Expose(define.Internal, define.REST),
			define.HTTP("GET /v1/proposals/{id}"),
		),
		app.Command(env, "proposal.resolve", app.Entry("cmd:proposal:resolve", "tb proposal resolve"),
			func(ctx context.Context, in ResolveReq) (ResolveResult, error) { return resolve(ctx, env, in) },
			define.Doc("open の改善提案を applied / rejected で閉じる(設定役か人だけ)"),
			define.Authz("cmd:proposal:resolve"),
			define.Expose(define.Internal, define.REST),
			define.HTTP("POST /v1/proposals/{id}/resolve"),
		),
	}
}

func add(ctx context.Context, env *app.Env, in AddReq) (AddResult, error) {
	if !reRole.MatchString(in.Role) {
		return AddResult{}, define.Errorf(define.CodeInvalidArgument, "proposal: --role は roles/ のファイル名(全体に関わるなら -)")
	}
	if blank(in.Title) {
		return AddResult{}, define.Errorf(define.CodeInvalidArgument, "proposal: --title が必要です")
	}
	if blank(in.Text) {
		return AddResult{}, define.Errorf(define.CodeInvalidArgument, "proposal: --text か --text-file が必要です")
	}
	by := who(ctx)
	if by == "" || by == app.Who(app.Human()) || strings.HasPrefix(by, "system:") {
		return AddResult{}, define.Errorf(define.CodeFailedPrecondition, "提案者(agent)を特定できないため保存しません")
	}
	db, done, err := env.DB()
	if err != nil {
		return AddResult{}, internal(err)
	}
	defer done()
	id, err := proposal.Add(db.DB, db.Session, in.Role, in.Title, in.Text, by, proposal.Target(db.DB, db.Session))
	if err != nil {
		return AddResult{}, internal(err)
	}
	r := AddResult{ID: "P-" + strconv.FormatInt(id, 10)}
	if rc, err := proposal.Deliver(db.DB, db.Session, id, io.Discard); err == nil && rc == 0 { // bash は >/dev/null 2>&1
		r.Delivered = true
	}
	return r, nil
}

func list(env *app.Env, status string) (TextResult, error) {
	switch status {
	case "", "open", "applied", "rejected":
	default:
		return TextResult{}, define.Errorf(define.CodeInvalidArgument, "proposals: --status は open|applied|rejected")
	}
	db, done, err := env.DB()
	if err != nil {
		return TextResult{}, internal(err)
	}
	defer done()
	var b strings.Builder
	if err := proposal.List(db.DB, status, func(cols []string, vals []any) error {
		return rowfmt.EmitRow(&b, false, cols, vals, "-")
	}); err != nil {
		return TextResult{}, internal(err)
	}
	return TextResult{Text: b.String()}, nil
}

func show(env *app.Env, id string) (TextResult, error) {
	if !ReNo.MatchString(id) {
		return TextResult{}, define.Errorf(define.CodeInvalidArgument, "proposal show P-<n>")
	}
	db, done, err := env.DB()
	if err != nil {
		return TextResult{}, internal(err)
	}
	defer done()
	r, err := proposal.Get(db.DB, no(id))
	if errors.Is(err, proposal.ErrNotFound) {
		return TextResult{}, define.Errorf(define.CodeNotFound, "提案が見つかりません: %s", id)
	}
	if err != nil {
		return TextResult{}, internal(err)
	}
	return TextResult{Text: proposal.Show(r) + "\n"}, nil
}

func resolve(ctx context.Context, env *app.Env, in ResolveReq) (ResolveResult, error) {
	if !ReNo.MatchString(in.ID) {
		return ResolveResult{}, define.Errorf(define.CodeInvalidArgument, "proposal-resolve P-<n> --status applied|rejected [--note N]")
	}
	if in.Status != "applied" && in.Status != "rejected" {
		return ResolveResult{}, define.Errorf(define.CodeInvalidArgument, "proposal-resolve: --status は applied|rejected")
	}
	db, done, err := env.DB()
	if err != nil {
		return ResolveResult{}, internal(err)
	}
	defer done()
	if by := who(ctx); by != app.Who(app.Human()) && !strings.HasPrefix(by, "system:") { // agent は設定役だけ
		if pt := proposal.Target(db.DB, db.Session); (pt == "" || by != pt) && !humanOK(db, by, "proposal-resolve", "*") {
			return ResolveResult{}, define.Errorf(define.CodeFailedPrecondition, "提案を閉じられるのは設定役(%s。projects の proposal の行)か人だけです", pt)
		}
	}
	n := no(in.ID)
	cur, err := proposal.Status(db.DB, n)
	if err != nil {
		return ResolveResult{}, internal(err)
	}
	if cur != "open" {
		return ResolveResult{}, define.Errorf(define.CodeFailedPrecondition, "%s は open ではありません", in.ID)
	}
	ok, err := proposal.Resolve(db.DB, db.Session, n, in.Status, in.Note)
	if err != nil {
		return ResolveResult{}, internal(err)
	}
	if !ok { // 確かめた後に閉じられた
		return ResolveResult{}, define.Errorf(define.CodeFailedPrecondition, "%s は open ではありません", in.ID)
	}
	return ResolveResult{ID: in.ID, Status: in.Status}, nil
}
