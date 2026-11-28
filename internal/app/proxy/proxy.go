// Package proxy は代行依頼の操作(tb proxy request / list / resolve / check。ADR 0008)。
package proxy

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/imohiyoko/API/define"

	"github.com/imohiyoko/herdrorchestrator/internal/app"
	"github.com/imohiyoko/herdrorchestrator/internal/app/rowfmt"
	"github.com/imohiyoko/herdrorchestrator/internal/app/ticket"
	"github.com/imohiyoko/herdrorchestrator/internal/proxy"
	"github.com/imohiyoko/herdrorchestrator/internal/tickets"
)

// ReID は代行依頼の ID(数字)。
var ReID = regexp.MustCompile(`^[0-9]+$`)

// Effects・Statuses は申告できる効果と状態(tb の確かめにも使う)。
var (
	Effects  = proxy.Effects
	Statuses = proxy.Statuses
)

// Trim・Blank は --cmd・--why の空白の扱い。
func Trim(s string) string     { return proxy.Trim(s) }
func Blank(s string) bool      { return proxy.Blank(s) }
func now() string              { return time.Now().UTC().Format("2006-01-02T15:04:05Z") }
func internal(err error) error { return define.Errorf(define.CodeInternal, "%s", err.Error()) }

func pass(context.Context, *app.Env, string, any) app.Decision { return app.Decision{} }

// allowlist は proxy.sh の ALLOWLIST: TB_ALLOWLIST > 設定の置き場(bin/tb が渡す TB_CONFIG_DIR)の proxy-allowlist.txt。
func allowlist() string {
	if p := os.Getenv("TB_ALLOWLIST"); p != "" {
		return p
	}
	if d := os.Getenv("TB_CONFIG_DIR"); d != "" {
		return filepath.Join(d, "proxy-allowlist.txt")
	}
	return "proxy-allowlist.txt"
}

// RequestReq は proxy.request の入力。
type RequestReq struct {
	Task   string `api:"task,path"`
	Cmd    string `api:"cmd"`
	Why    string `api:"why"`
	Effect string `api:"effect"`
	Expect string `api:"expect,optional"`
}

// RequestResult は積んだ依頼。Status が denied なら Result が理由。
type RequestResult struct {
	ID     int64  `api:"id" json:"id"`
	Status string `api:"status" json:"status"`
	Result string `api:"result" json:"result"`
}

// ListReq は proxy.list の入力。
type ListReq struct {
	Status string `api:"status,optional"`
	JSON   bool   `api:"json,optional"`
}

// TextResult は tb の出力そのまま。
type TextResult struct {
	Text string `api:"text" json:"text"`
}

// ResolveReq は proxy.resolve の入力。Result は本文かファイルのパス。
type ResolveReq struct {
	ID     string `api:"id,path"`
	Status string `api:"status"`
	Result string `api:"result,optional"`
}

// ResolveResult は閉じた依頼。
type ResolveResult struct {
	ID     string `api:"id" json:"id"`
	Status string `api:"status" json:"status"`
}

// CheckReq は proxy.check の入力。
type CheckReq struct {
	ID string `api:"id,path"`
}

// CheckResult は判定の行(1 行目が allow か human。mismatch: があれば申告の食い違い)。
type CheckResult struct {
	Lines []string `api:"lines" json:"lines"`
}

// Ops は代行依頼の操作。
func Ops(env *app.Env) []app.Op {
	return []app.Op{
		app.Command(env, "proxy.request", app.Entry("cmd:proxy:request", "tb proxy request"),
			func(_ context.Context, in RequestReq) (RequestResult, error) { return request(env, in) },
			define.Doc("コマンドの代行を依頼する(許可リストで自動に断ることがある)"),
			define.Authz("cmd:proxy:request", define.Resource("ticket", "task")),
			define.Expose(define.Internal, define.REST),
			define.HTTP("POST /v1/tickets/{task}/proxy"),
		),
		app.Query(env, "proxy.list", pass,
			func(_ context.Context, in ListReq) (TextResult, error) { return list(env, in) },
			define.Doc("代行依頼の一覧(tb proxy list と同じ出力)"),
			define.Authz("cmd:proxy:list"),
			define.Expose(define.Internal, define.REST),
			define.HTTP("GET /v1/proxy"),
		),
		app.Command(env, "proxy.resolve", app.Entry("cmd:proxy:resolve", "tb proxy resolve"),
			func(_ context.Context, in ResolveReq) (ResolveResult, error) { return resolve(env, in) },
			define.Doc("代行依頼を done / pending-human / denied にする"),
			define.Authz("cmd:proxy:resolve"),
			define.Expose(define.Internal, define.REST),
			define.HTTP("POST /v1/proxy/{id}/resolve"),
		),
		app.Query(env, "proxy.check", pass,
			func(_ context.Context, in CheckReq) (CheckResult, error) { return check(env, in.ID) },
			define.Doc("代行依頼を許可リストで判定する(allow なら自動で代行してよい)"),
			define.Authz("cmd:proxy:check"),
			define.Expose(define.Internal, define.REST),
			define.HTTP("GET /v1/proxy/{id}/check"),
		),
	}
}

func request(env *app.Env, in RequestReq) (RequestResult, error) {
	if !ticket.ReID.MatchString(in.Task) {
		return RequestResult{}, define.Errorf(define.CodeInvalidArgument, "タスク ID は T-<project>-NNN 形式: %s", in.Task)
	}
	c := Trim(in.Cmd)
	switch {
	case Blank(c):
		return RequestResult{}, define.Errorf(define.CodeInvalidArgument, "proxy-request: --cmd が必要です")
	case Blank(in.Why):
		return RequestResult{}, define.Errorf(define.CodeInvalidArgument, "proxy-request: --why が必要です")
	case in.Effect == "":
		return RequestResult{}, define.Errorf(define.CodeInvalidArgument, "proxy-request: --effect が必須です(read-only|write|external。迷ったら write)")
	case !slices.Contains(Effects, in.Effect):
		return RequestResult{}, define.Errorf(define.CodeInvalidArgument, "proxy-request: --effect は %s のどれか: %s", strings.Join(Effects, " "), in.Effect)
	}
	db, done, err := env.DB()
	if err != nil {
		return RequestResult{}, internal(err)
	}
	defer done()
	if ok, err := tickets.Exists(db.DB, in.Task); err != nil {
		return RequestResult{}, internal(err)
	} else if !ok {
		return RequestResult{}, define.Errorf(define.CodeNotFound, "タスクが見つかりません: %s", in.Task)
	}
	id, status, result, err := proxy.Request(db.DB, db.Session, in.Task, c, in.Why, in.Effect, in.Expect, now())
	if err != nil {
		return RequestResult{}, internal(err)
	}
	return RequestResult{ID: id, Status: status, Result: result}, nil
}

func list(env *app.Env, in ListReq) (TextResult, error) {
	if in.Status != "" && !slices.Contains(Statuses, in.Status) {
		return TextResult{}, define.Errorf(define.CodeInvalidArgument, "proxy-list: status は open|done|pending-human|denied: %s", in.Status)
	}
	db, done, err := env.DB()
	if err != nil {
		return TextResult{}, internal(err)
	}
	defer done()
	var b strings.Builder
	if err := proxy.List(db.DB, in.Status, in.JSON, func(cols []string, vals []any) error {
		return rowfmt.EmitRow(&b, in.JSON, cols, vals, "")
	}); err != nil {
		return TextResult{}, internal(err)
	}
	return TextResult{Text: b.String()}, nil
}

func resolve(env *app.Env, in ResolveReq) (ResolveResult, error) {
	if !ReID.MatchString(in.ID) {
		return ResolveResult{}, define.Errorf(define.CodeInvalidArgument, "代行依頼の ID は数字: %s", in.ID)
	}
	if in.Status != "done" && in.Status != "pending-human" && in.Status != "denied" {
		return ResolveResult{}, define.Errorf(define.CodeInvalidArgument, "proxy-resolve: --status は done|pending-human|denied のどれか")
	}
	db, done, err := env.DB()
	if err != nil {
		return ResolveResult{}, internal(err)
	}
	defer done()
	cur, err := proxy.Resolve(db.DB, db.Session, in.ID, in.Status, in.Result, now())
	switch {
	case errors.Is(err, proxy.ErrNotFound):
		return ResolveResult{}, define.Errorf(define.CodeNotFound, "代行依頼が見つかりません: %s", in.ID)
	case errors.Is(err, proxy.ErrFinal):
		return ResolveResult{}, define.Errorf(define.CodeFailedPrecondition, "解決済み(%s)の依頼は変更できません: %s", cur, in.ID)
	case err != nil:
		return ResolveResult{}, internal(err)
	}
	return ResolveResult{ID: in.ID, Status: in.Status}, nil
}

func check(env *app.Env, id string) (CheckResult, error) {
	if !ReID.MatchString(id) {
		return CheckResult{}, define.Errorf(define.CodeInvalidArgument, "代行依頼の ID は数字: %s", id)
	}
	db, done, err := env.DB()
	if err != nil {
		return CheckResult{}, internal(err)
	}
	defer done()
	r, err := proxy.Get(db.DB, id)
	if errors.Is(err, proxy.ErrNotFound) {
		return CheckResult{}, define.Errorf(define.CodeNotFound, "代行依頼が見つかりません: %s", id)
	} else if err != nil {
		return CheckResult{}, internal(err)
	}
	return CheckResult{Lines: proxy.Check(r, allowlist())}, nil
}
