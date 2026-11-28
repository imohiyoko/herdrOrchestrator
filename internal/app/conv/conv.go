// Package conv は会話チームの操作(tb conv <サブコマンド>。ADR 0008)。
// サブコマンドが多く、引数の読み方は internal/conv が持つので、引数と標準入力をそのまま渡す操作で包む(ADR 0008 の「引数ごと渡す操作」)。
package conv

import (
	"bytes"
	"context"
	"errors"
	"strings"

	"github.com/imohiyoko/API/define"

	"github.com/imohiyoko/herdrorchestrator/internal/app"
	"github.com/imohiyoko/herdrorchestrator/internal/conv"
	"github.com/imohiyoko/herdrorchestrator/internal/kernel/perms"
)

// subs は tb conv のサブコマンド(古い名前は conv-<サブコマンド>)。
var subs = map[string]func(*conv.Env, []string) error{
	"route": (*conv.Env).Route, "routes-set": (*conv.Env).RoutesSet, "draft": (*conv.Env).Draft, "voice": (*conv.Env).Voice,
	"voice-check": (*conv.Env).VoiceCheck, "length": (*conv.Env).Length, "kinds": (*conv.Env).KindsCmd, "patterns": (*conv.Env).Patterns,
	"lint": (*conv.Env).Lint, "pair-add": (*conv.Env).PairAdd, "pairs": (*conv.Env).Pairs, "pair-show": (*conv.Env).PairShow,
	"candidate-add": (*conv.Env).CandidateAdd, "ledger": (*conv.Env).Ledger, "candidate-adopt": (*conv.Env).CandidateAdopt,
	"candidate-reject": (*conv.Env).CandidateReject, "scan": (*conv.Env).Scan, "learn-purge": (*conv.Env).LearnPurge,
	"stage": (*conv.Env).Stage, "stage-set": (*conv.Env).StageSet, "stage-reset": (*conv.Env).StageReset,
	"stage-log": (*conv.Env).StageLogCmd, "incident": (*conv.Env).Incident, "gate": (*conv.Env).Gate,
}

// HasSub は tb conv のサブコマンドか。
func HasSub(sub string) bool { _, ok := subs[sub]; return ok }

// RunReq は conv.run の入力。標準入力は Env.In、標準出力は Env.Out(無ければ結果の Stdout)、標準エラーは Env の警告。
type RunReq struct {
	Sub      string   `api:"sub"`
	Args     []string `api:"args,optional"`
	StdinTTY bool     `api:"stdin_tty,optional"`
}

// RunResult はサブコマンドの結果。Code は tb の終了コード(0 は成功)、Message は tb が「tb: …」で出す文言(空なら出さない)。
// Pending は承認待ちに積んだとき(policy が ask のとき。動かしていない)。
type RunResult struct {
	Code    int          `api:"code" json:"code"`
	Message string       `api:"message,optional" json:"message,omitempty"`
	Stdout  string       `api:"stdout,optional" json:"stdout,omitempty"`
	Pending *app.Pending `api:"pending,optional" json:"pending,omitempty"`
}

// SetPending は app.PendingSetter。
func (r *RunResult) SetPending(p *app.Pending) { r.Pending = p }

// Ops は会話チームの操作。
func Ops(env *app.Env) []app.Op {
	// サブコマンドごとの行(cmd:conv:<サブコマンド>)で判定する。場所が inner の行(人だけの書き込み)は app.Cmd、entry の行は app.Entry
	gate := func(ctx context.Context, env *app.Env, who string, in any) app.Decision {
		r, _ := in.(RunReq)
		if !HasSub(r.Sub) {
			return app.Decision{Err: define.Errorf(define.CodeInvalidArgument, "conv: 不明なサブコマンド %s(tb conv で一覧)", r.Sub)}
		}
		op, what := "cmd:conv:"+r.Sub, "tb conv "+r.Sub
		if row, ok := perms.RowOf(op); ok && row.Where == "inner" {
			return app.Cmd(op, what)(ctx, env, who, in)
		}
		return app.Entry(op, what)(ctx, env, who, in)
	}
	return []app.Op{app.Command(env, "conv.run", gate,
		func(_ context.Context, in RunReq) (RunResult, error) { return run(env, in) },
		define.Doc("tb conv <サブコマンド> を引数ごと動かす(引数と文面は tb help。標準入力・出力は呼び手の Env)"),
		define.Authz("cmd:conv:help"),
		define.Expose(define.Internal, define.REST), // 実行できるプロトコルが REST だけなので宣言する(外へ出す口は無い)
		define.HTTP("POST /v1/conv/run"),
	)}
}

func run(env *app.Env, in RunReq) (RunResult, error) {
	f, ok := subs[in.Sub]
	if !ok {
		return RunResult{}, define.Errorf(define.CodeInvalidArgument, "conv: 不明なサブコマンド %s(tb conv で一覧)", in.Sub)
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
	stdin := env.In
	if stdin == nil {
		stdin = strings.NewReader("")
	}
	e := &conv.Env{DB: db.DB, Sess: db.Session, W: w, Err: env.Warner(), In: stdin, StdinIsTTY: in.StdinTTY}
	err = f(e, in.Args)
	r := RunResult{Stdout: buf.String()}
	var ce *conv.Err
	switch {
	case errors.As(err, &ce):
		r.Code, r.Message = ce.Code, ce.Msg
	case err != nil:
		return r, define.Errorf(define.CodeInternal, "%s", err.Error())
	}
	return r, nil
}
