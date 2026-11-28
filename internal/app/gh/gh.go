// Package gh は GitHub の操作(tb gh / tb git。ADR 0008)。
// 引数の読み方は internal/gh が持つので、引数をそのまま渡す操作で包む(ADR 0008 の「引数ごと渡す操作」)。
// 操作ごとの判定(gh:<操作> <owner/repo>)は internal/gh が本文を読む前に Authorize で呼ぶ。
package gh

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"strings"

	"github.com/imohiyoko/API/define"

	"github.com/imohiyoko/herdrorchestrator/internal/app"
	"github.com/imohiyoko/herdrorchestrator/internal/approval"
	"github.com/imohiyoko/herdrorchestrator/internal/gh"
	"github.com/imohiyoko/herdrorchestrator/internal/kernel/identity"
	"github.com/imohiyoko/herdrorchestrator/internal/kernel/perms"
	"github.com/imohiyoko/herdrorchestrator/internal/kernel/util"
)

// ValidRepo は <owner>/<repo> の形か。
func ValidRepo(r string) bool { return gh.ValidRepo(r) }

// RunReq は gh.run の入力。Sub は gh か git、Args は tb gh / tb git の引数。
type RunReq struct {
	Sub  string   `api:"sub"`
	Args []string `api:"args,optional"`
}

// RunResult は結果。Code は tb の終了コード(0 は成功。20 は承認待ちに積んだ、4 は deny)、Message は tb が「tb: …」で出す文言。
// 出力は Env.Out(無ければ Stdout)、警告は Env の警告、標準入力は Env.In。
// Pending は入口の門が承認待ちに積んだとき(動かしていない)。
type RunResult struct {
	Code    int          `api:"code" json:"code"`
	Message string       `api:"message,optional" json:"message,omitempty"`
	Stdout  string       `api:"stdout,optional" json:"stdout,omitempty"`
	Pending *app.Pending `api:"pending,optional" json:"pending,omitempty"`
}

// SetPending は app.PendingSetter。
func (r *RunResult) SetPending(p *app.Pending) { r.Pending = p }

// exitErr は判定で止めたときの終了コードと文言。
type exitErr struct {
	code int
	msg  string
}

func (e *exitErr) Error() string { return e.msg }

// Ops は GitHub の操作。
func Ops(env *app.Env) []app.Op {
	gate := func(ctx context.Context, env *app.Env, who string, v any) app.Decision {
		in, _ := v.(RunReq)
		switch in.Sub {
		case "gh", "git":
		default:
			return app.Decision{Err: define.Errorf(define.CodeInvalidArgument, "gh.run: sub は gh か git: %s", in.Sub)}
		}
		// 操作ごとの判定は、このプロセスの呼び出し元(pane の agent / TB_SYSTEM)で行う(tb の入口から人として呼ぶ前提)。
		// ほかの主体として呼ばれたら、その主体では判定できないので断る
		if who != "human" {
			return app.Decision{Err: &define.Error{Code: define.CodePermissionDenied, Message: "gh.run は tb の入口からだけ呼べます(呼び出し元は pane で決めるため)", Reasons: []string{"principal_not_allowed"}}}
		}
		return app.Entry("cmd:"+in.Sub+":run", "tb "+in.Sub)(ctx, env, who, v)
	}
	return []app.Op{app.Command(env, "gh.run", gate,
		func(_ context.Context, in RunReq) (RunResult, error) { return run(env, in) },
		define.Doc("tb gh / tb git を引数ごと動かす(引数と文面は tb help。入口の門は cmd:<sub>:run、操作ごとの判定は gh:<操作> <owner/repo>)"),
		define.Authz("cmd:gh:run"),
		define.Expose(define.Internal, define.REST), // 実行できるプロトコルが REST だけなので宣言する(外へ出す口は無い)
		define.HTTP("POST /v1/gh/run"),
	)}
}

func run(env *app.Env, in RunReq) (RunResult, error) {
	var buf bytes.Buffer
	w := env.Out
	if w == nil {
		w = &buf
	}
	stdin := env.In
	if stdin == nil {
		stdin = strings.NewReader("")
	}
	s := &gh.Svc{W: w, Err: env.Warner(), Stdin: stdin}
	s.Authorize = func(op, repo, what string) error {
		by, err := authorize(env, op, repo, what)
		s.Actor = by
		return err
	}
	var err error
	if in.Sub == "git" {
		err = s.Git(in.Args)
	} else {
		err = s.Run(in.Args)
	}
	if f, ok := w.(interface{ Flush() error }); ok {
		_ = f.Flush()
	}
	r := RunResult{Stdout: buf.String()}
	var ge *gh.Err
	var ee *exitErr
	switch {
	case errors.As(err, &ge):
		r.Code, r.Message = ge.Code, ge.Msg
	case errors.As(err, &ee):
		r.Code, r.Message = ee.code, ee.msg
	case err != nil:
		return r, define.Errorf(define.CodeInternal, "%s", err.Error())
	}
	return r, nil
}

// requester は呼び出し元(pane の agent 名、pane の外なら human)。
func requester() (string, error) {
	n := ""
	if pane := os.Getenv("HERDR_PANE_ID"); pane != "" {
		var err error
		if n, err = identity.PaneOwnerName(pane); err != nil {
			return "", &exitErr{1, "herdr agent list に失敗したため、実行者を特定できません"}
		}
	}
	if n == "human" {
		return "", &exitErr{1, "agent 名 human は予約名です(人と区別できないため、この agent からの操作は受けません)"}
	}
	if n == "" {
		n = "human"
	}
	return n, nil
}

// Judge は gh:<操作> <owner/repo> の効果と根拠。GitHub と同じく、owner/repo は大文字・小文字を区別せずに policy の対象と照合する
// (agent 名・役割は / を含まないので、今までどおり Roles.Match で照合する)。
func Judge(db *sql.DB, session, who, op, repo string) (tier, rule string) {
	j := approval.NewJudge(db, session)
	m := perms.Matcher{Rel: j.Relation, Name: func(name, pat string) int {
		if strings.Contains(name, "/") {
			if util.Glob(strings.ToLower(pat), strings.ToLower(name)) {
				return 0
			}
			return 1
		}
		return j.Roles.Match(name, pat)
	}}
	return perms.Authorize(db, session, who, op, strings.ToLower(repo), m)
}

// authorize は gh:<操作> <owner/repo> を設定 policy で判定する(既定は perms/ops.tbl)。
// allow なら通す。ask なら承認待ち Q-<n> に積んで 20(承認されると依頼者の権限で 1 回だけ実行)。deny なら 4。
// 呼び出し元(human / agent 名 / system:<名前>)も返す。
func authorize(env *app.Env, op, repo, what string) (string, error) {
	by, err := requester()
	if err != nil {
		return "", err
	}
	if by == "human" && identity.System != "" {
		by = identity.System
	}
	if env.DB == nil {
		return by, &exitErr{1, "DB を開けないため、" + what + " を判定できません"}
	}
	db, done, err := env.DB()
	if err != nil {
		return by, err
	}
	who := by
	if identity.System != "" {
		who = "human" // system:<名前> は Judge が identity.System から当てる
	}
	tier, rule := Judge(db.DB, db.Session, who, op, repo)
	done()
	if tier == "deny" {
		return by, &exitErr{4, what + " " + repo + " は実行できません(" + op + " = deny。" + rule + ")"}
	}
	err = perms.EnforceTarget(op, repo, tier, rule, what)
	var d *perms.Denied
	if errors.As(err, &d) {
		return by, &exitErr{d.Code, d.Msg}
	}
	return by, err
}
