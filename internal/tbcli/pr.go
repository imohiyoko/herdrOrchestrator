package tbcli

import (
	"fmt"
	"io"
	"strings"

	apppr "github.com/imohiyoko/herdrorchestrator/internal/app/pr"
)

const prUsage = `tb pr queue add|list|show|approve|reject|retry|run|scan ...   PR 作成キュー(引数は tb help)
tb pr watch   許可リストの PR を gh の読み取りだけで見て、新規・approve・変更依頼・マージを積む
(古い名前 tb pr-queue / tb pr-watch も同じに使える)
`

// cmdPr は tb pr queue|watch。legacy は古い名前(pr-queue / pr-watch)で呼ばれたときのその名前。
func cmdPr(args []string, w, stderr io.Writer, legacy string) error {
	sub := legacy
	if sub == "" {
		if len(args) == 0 {
			fmt.Fprint(w, prUsage)
			return &exit{exitUsage, ""}
		}
		sub, args = args[0], args[1:]
		switch sub {
		case "help", "-h", "--help":
			fmt.Fprint(w, prUsage)
			return nil
		case "queue", "watch":
			sub = "pr-" + sub
		default:
			return usage("pr: 不明なサブコマンド %s(queue / watch)", sub)
		}
	}
	db, _, err := openCmd(stderr)
	if err != nil {
		return err
	}
	defer db.Close()
	var r apppr.RunResult
	if err := callAppCLI(db, w, stderr, nil, "pr.run", apppr.RunReq{Sub: strings.TrimPrefix(sub, "pr-"), Args: args}, &r); err != nil {
		return err
	}
	if r.Pending != nil {
		return pendingExit(w, r.Pending)
	}
	return cliExit(r.Code, r.Message)
}
