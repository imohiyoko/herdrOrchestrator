// Package pr は PR 作成キューと PR の見張りの操作(tb pr queue / watch。ADR 0008)。
// 引数の読み方は internal/pr が持つので、引数をそのまま渡す操作で包む(ADR 0008 の「引数ごと渡す操作」)。
package pr

import (
	"bytes"
	"context"
	"errors"
	"io"

	"github.com/imohiyoko/API/define"

	"github.com/imohiyoko/herdrorchestrator/internal/app"
	"github.com/imohiyoko/herdrorchestrator/internal/app/rowfmt"
	"github.com/imohiyoko/herdrorchestrator/internal/kernel/perms"
	"github.com/imohiyoko/herdrorchestrator/internal/pr"
)

// RunReq は pr.run の入力。Sub は queue か watch、Args は tb pr queue の引数(watch は無し)。
type RunReq struct {
	Sub  string   `api:"sub"`
	Args []string `api:"args,optional"`
}

// RunResult は結果。Code は tb の終了コード(0 は成功)、Message は tb が「tb: …」で出す文言(空なら出さない)。
// 出力は Env.Out(無ければ Stdout)、警告は Env の警告。Pending は承認待ちに積んだとき。
type RunResult struct {
	Code    int          `api:"code" json:"code"`
	Message string       `api:"message,optional" json:"message,omitempty"`
	Stdout  string       `api:"stdout,optional" json:"stdout,omitempty"`
	Stderr  string       `api:"stderr,optional" json:"stderr,omitempty"` // 警告と止めた理由(Env の警告にも書く)
	Pending *app.Pending `api:"pending,optional" json:"pending,omitempty"`
}

// SetPending は app.PendingSetter。
func (r *RunResult) SetPending(p *app.Pending) { r.Pending = p }

// opOf はサブコマンドの行(cmd:pr:watch / cmd:pr:queue-<動詞>。動詞が無いか知らなければ queue-help)。
func opOf(in RunReq) string {
	if in.Sub == "watch" {
		return "cmd:pr:watch"
	}
	if len(in.Args) > 0 {
		if op := "cmd:pr:queue-" + in.Args[0]; func() bool { _, ok := perms.RowOf(op); return ok }() {
			return op
		}
	}
	return "cmd:pr:queue-help"
}

// Ops は PR の操作。
func Ops(env *app.Env) []app.Op {
	gate := func(ctx context.Context, env *app.Env, who string, v any) app.Decision {
		in, _ := v.(RunReq)
		if in.Sub != "queue" && in.Sub != "watch" {
			return app.Decision{Err: define.Errorf(define.CodeInvalidArgument, "pr: 不明なサブコマンド %s(queue / watch)", in.Sub)}
		}
		op := opOf(in)
		if row, ok := perms.RowOf(op); ok && row.Where == "inner" {
			return app.Cmd(op, "tb pr "+in.Sub)(ctx, env, who, v)
		}
		return app.Entry(op, "tb pr "+in.Sub)(ctx, env, who, v)
	}
	return []app.Op{app.Command(env, "pr.run", gate,
		func(_ context.Context, in RunReq) (RunResult, error) { return run(env, in) },
		define.Doc("tb pr queue <動詞> / tb pr watch を引数ごと動かす(引数と文面は tb help)"),
		define.Authz("cmd:pr:help"),
		define.Expose(define.Internal, define.REST), // 実行できるプロトコルが REST だけなので宣言する(外へ出す口は無い)
		define.HTTP("POST /v1/pr/run"),
	)}
}

func run(env *app.Env, in RunReq) (RunResult, error) {
	if in.Sub == "watch" && len(in.Args) != 0 {
		return RunResult{}, define.Errorf(define.CodeInvalidArgument, "pr-watch(引数なし)")
	}
	db, done, err := env.DB()
	if err != nil {
		return RunResult{}, define.Errorf(define.CodeInternal, "%s", err.Error())
	}
	defer done()
	var buf bytes.Buffer
	w := env.Out
	if w == nil {
		w = &buf
	}
	var errBuf bytes.Buffer
	q := &pr.Q{DB: db.DB, Sess: db.Session, W: w, Err: io.MultiWriter(&errBuf, env.Warner())}
	if in.Sub == "watch" {
		err = q.Watch()
	} else {
		err = q.Cmd(in.Args, rowfmt.RowJSON)
	}
	r := RunResult{Stdout: buf.String(), Stderr: errBuf.String()}
	var pe *pr.Err
	switch {
	case errors.As(err, &pe):
		r.Code, r.Message = pe.Code, pe.Msg
		if r.Code != 2 && r.Code != 0 {
			r.Code = 1 // tb は die(1)
		}
	case errors.Is(err, pr.ErrStop):
		r.Code = 1
	case err != nil:
		return r, define.Errorf(define.CodeInternal, "%s", err.Error())
	}
	return r, nil
}
