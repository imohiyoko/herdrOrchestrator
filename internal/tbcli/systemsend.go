package tbcli

import (
	"io"

	"github.com/imohiyoko/herdrorchestrator/internal/app"
	appmessage "github.com/imohiyoko/herdrorchestrator/internal/app/message"
)

// tb system-send <宛先> --text T --job J(taskboard/lib/transport.sh の cmd_system-send)。
// scheduler(tick.sh)からのプロンプト送信。agent の pane からは使えない。記録は messages(kind=scheduler)。

func cmdSystemSend(args []string, w, stderr io.Writer) error {
	if len(args) < 3 || args[1] != "--text" {
		return usage("system-send <宛先> --text T --job J")
	}
	target, text, job := args[0], args[2], ""
	if len(args) > 3 && args[3] == "--job" && len(args) > 4 {
		job = args[4]
	}
	if !appmessage.ReSchedJob.MatchString(job) {
		return usage("system-send: --job が必要です")
	}
	if err := requireHuman("tb system-send"); err != nil {
		return err
	}
	db, _, err := openCmd(stderr)
	if err != nil {
		return err
	}
	defer db.Close()
	var r appmessage.SystemSendResult
	if err := callAppW(db, app.Human(), stderr, "message.system_send", appmessage.SystemSendReq{To: target, Text: text, Job: job}, &r); err != nil {
		return err
	}
	if r.Code != 0 {
		return &exit{r.Code, ""}
	}
	return nil
}
