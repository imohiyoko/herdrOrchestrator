package message

import (
	"context"
	"regexp"

	"github.com/imohiyoko/API/define"

	"github.com/imohiyoko/herdrorchestrator/internal/app"
	"github.com/imohiyoko/herdrorchestrator/internal/kernel/transport"
)

// ReSchedJob は scheduler のジョブ名(system-send の --job)。
var ReSchedJob = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*$`)

// SystemSendReq は message.system_send の入力(scheduler からのプロンプト。tb system-send)。
type SystemSendReq struct {
	To   string `api:"to"`
	Text string `api:"text"`
	Job  string `api:"job"`
}

// SystemSendResult は送信の結果。Code は herdr_send と同じ(0 送った / 10 宛先が使用中 / 11 状態取得・送信の失敗)。
// 送れなかった理由は Env の警告(tb の標準エラー)に書く。
type SystemSendResult struct {
	Code int `api:"code" json:"code"`
}

func systemSendOp(env *app.Env) app.Op {
	return app.Command(env, "message.system_send", app.Cmd("cmd:message:system-send", "tb system-send"),
		func(_ context.Context, in SystemSendReq) (SystemSendResult, error) {
			if !ReSchedJob.MatchString(in.Job) {
				return SystemSendResult{}, define.Errorf(define.CodeInvalidArgument, "system-send: --job が必要です")
			}
			db, done, err := env.DB()
			if err != nil {
				return SystemSendResult{}, define.Errorf(define.CodeInternal, "%s", err.Error())
			}
			defer done()
			return SystemSendResult{Code: transport.Send(db.DB, db.Session, in.To, in.Text, "job:"+in.Job, "scheduler", env.Warner())}, nil
		},
		define.Doc("scheduler からのプロンプトを送る(tb system-send。人だけ。記録は messages の kind=scheduler)"),
		define.Authz("cmd:message:system-send"),
		define.Expose(define.Internal, define.REST),
		define.HTTP("POST /v1/messages/system"),
	)
}
