// Package review はレビュー材料の操作(tb review pack。ADR 0008)。
package review

import (
	"context"
	"errors"
	"strings"

	"github.com/imohiyoko/API/define"

	"github.com/imohiyoko/herdrorchestrator/internal/app"
	"github.com/imohiyoko/herdrorchestrator/internal/review"
	"github.com/imohiyoko/herdrorchestrator/internal/tickets"
)

// PackReq は review.pack の入力。Since が空なら前回 mark 以降(初回は 24 時間)。Mark なら次の回はこの回の後から。
type PackReq struct {
	Since string `api:"since,optional"`
	Mark  bool   `api:"mark,optional"`
}

// PackResult は会計役に渡すレビュー材料(集計と上位だけ)。
// LogUnreadable は scheduler のログに読めない行があり、途中で止めたこと(Text はそこまで。mark は書いていない。tb は 5 で終わる)。
// Failed は ほかの理由で途中で止めたときの理由(Text はそこまで。mark は書いていないことがある。tb は 1 で終わる)。
type PackResult struct {
	Text          string `api:"text" json:"text"`
	LogUnreadable bool   `api:"log_unreadable,optional" json:"log_unreadable,omitempty"`
	Failed        string `api:"failed,optional" json:"failed,omitempty"`
}

// Ops はレビューの操作。
func Ops(env *app.Env) []app.Op {
	return []app.Op{app.Command(env, "review.pack", app.Entry("cmd:review:pack", "tb review pack"),
		func(_ context.Context, in PackReq) (PackResult, error) {
			db, done, err := env.DB()
			if err != nil {
				return PackResult{}, define.Errorf(define.CodeInternal, "%s", err.Error())
			}
			defer done()
			st := tickets.LoadStatuses(db.DB, db.Session)
			var b strings.Builder
			err = review.Pack(db.DB, db.Session, in.Since, in.Mark, st.SQLList("active", "review", "blocked"), env.SchedLogs, &b)
			switch {
			case errors.Is(err, review.ErrSince):
				return PackResult{}, define.Errorf(define.CodeInvalidArgument, "%s", err.Error())
			case errors.Is(err, review.ErrJq):
				return PackResult{Text: b.String(), LogUnreadable: true}, nil
			case err != nil: // そこまでの本文は返す(tb は出してから 1 で終わる)
				return PackResult{Text: b.String(), Failed: err.Error()}, nil
			}
			return PackResult{Text: b.String()}, nil
		},
		define.Doc("会計役に渡すレビュー材料(集計と上位だけ。mark なら次の回はこの回の後から)"),
		define.Authz("cmd:review:pack"),
		define.Expose(define.Internal, define.REST),
		define.HTTP("POST /v1/review/pack"),
	)}
}
