// Package gate はマージ・承認の門とレビュー結果の記録の操作(tb gate / tb review submit。ADR 0008)。
// 引数の読み方はここ(cli.go)が持つので、引数をそのまま渡す操作で包む(ADR 0008 の「引数ごと渡す操作」)。
package gate

import (
	"bytes"
	"context"
	"errors"
	"strings"

	"github.com/imohiyoko/API/define"

	"github.com/imohiyoko/herdrorchestrator/internal/app"
)

// RunReq は gate.run の入力。Sub は evaluate / execute / ingest-review / ingest-events / reviewers / review-submit。
type RunReq struct {
	Sub  string   `api:"sub"`
	Args []string `api:"args,optional"`
}

// RunResult は結果。Code は tb の終了コード(0 は成功)、Message は tb が「tb: …」で出す文言(空なら出さない)。
// 出力は Env.Out(無ければ Stdout)、警告は Env の警告、標準入力(evaluate --facts-stdin)は Env.In。
type RunResult struct {
	Code    int          `api:"code" json:"code"`
	Message string       `api:"message,optional" json:"message,omitempty"`
	Stdout  string       `api:"stdout,optional" json:"stdout,omitempty"`
	Pending *app.Pending `api:"pending,optional" json:"pending,omitempty"`
}

// SetPending は app.PendingSetter。
func (r *RunResult) SetPending(p *app.Pending) { r.Pending = p }

var rows = map[string]string{
	"evaluate": "cmd:gate:evaluate", "execute": "cmd:gate:execute", "ingest-review": "cmd:gate:ingest-review",
	"ingest-events": "cmd:gate:ingest-events", "reviewers": "cmd:gate:reviewers", "review-submit": "cmd:review:submit",
	"": "cmd:gate:help",
}

// Ops は門の操作。
func Ops(env *app.Env) []app.Op {
	gate := func(ctx context.Context, env *app.Env, who string, v any) app.Decision {
		in, _ := v.(RunReq)
		op, ok := rows[in.Sub]
		if !ok {
			op = "cmd:gate:help" // 使い方は本体が返す
		}
		// 送信者・取り込み口は、このプロセスの pane で決める(tb の入口から人として呼ぶ前提)。ほかの主体なら断る
		if who != "human" {
			return app.Decision{Err: &define.Error{Code: define.CodePermissionDenied, Message: "gate.run は tb の入口からだけ呼べます(送信者は pane で決めるため)", Reasons: []string{"principal_not_allowed"}}}
		}
		what := "tb gate " + in.Sub
		if in.Sub == "review-submit" {
			what = "tb review submit"
		}
		return app.Entry(op, what)(ctx, env, who, v)
	}
	return []app.Op{app.Command(env, "gate.run", gate,
		func(_ context.Context, in RunReq) (RunResult, error) { return run(env, in) },
		define.Doc("tb gate <動詞> / tb review submit を引数ごと動かす(引数と文面は tb help)"),
		define.Authz("cmd:gate:help"),
		define.Expose(define.Internal, define.REST), // 実行できるプロトコルが REST だけなので宣言する(外へ出す口は無い)
		define.HTTP("POST /v1/gate/run"),
	)}
}

func run(env *app.Env, in RunReq) (RunResult, error) {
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
	stdin := env.In
	if stdin == nil {
		stdin = strings.NewReader("")
	}
	if in.Sub == "review-submit" {
		err = reviewSubmit(db, in.Args, w)
	} else {
		args := in.Args
		if in.Sub != "" {
			args = append([]string{in.Sub}, args...)
		}
		err = cmdGate(db, args, w, env.Warner(), stdin)
	}
	r := RunResult{Stdout: buf.String()}
	var ee *exitE
	switch {
	case errors.As(err, &ee):
		r.Code, r.Message = ee.code, ee.msg
	case err != nil:
		return r, define.Errorf(define.CodeInternal, "%s", err.Error())
	}
	return r, nil
}
