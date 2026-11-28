package tbcli

import (
	"fmt"
	"io"
	"os"
	"strings"

	appconv "github.com/imohiyoko/herdrorchestrator/internal/app/conv"
)

const convUsage = `tb conv route|routes-set|draft|voice|voice-check|length|kinds|patterns|lint ...   会話チームの振り分けと下書き(引数は tb help)
tb conv pair-add|pairs|pair-show|candidate-add|ledger|candidate-adopt|candidate-reject|scan|learn-purge ...   会話の学習
tb conv stage|stage-set|stage-reset|stage-log|incident|gate ...   会話チームの段階
(古い名前 tb conv-<サブコマンド> も同じに使える)
`

// cmdConv は tb conv <サブコマンド>。legacy は古い名前(conv-route など)で呼ばれたときのその名前。
func cmdConv(args []string, w, stderr io.Writer, legacy string) error {
	sub := strings.TrimPrefix(legacy, "conv-")
	if legacy == "" {
		if len(args) == 0 {
			fmt.Fprint(w, convUsage)
			return &exit{exitUsage, ""}
		}
		sub, args = args[0], args[1:]
		if sub == "help" || sub == "-h" || sub == "--help" {
			fmt.Fprint(w, convUsage)
			return nil
		}
	}
	if !appconv.HasSub(sub) {
		return usage("conv: 不明なサブコマンド %s(tb conv で一覧)", sub)
	}
	db, _, err := openCmd(stderr)
	if err != nil {
		return err
	}
	defer db.Close()
	var r appconv.RunResult
	if err := callAppCLI(db, w, stderr, os.Stdin, "conv.run", appconv.RunReq{Sub: sub, Args: args, StdinTTY: stdinIsTTY()}, &r); err != nil {
		return err
	}
	if r.Pending != nil {
		return pendingExit(w, r.Pending)
	}
	return cliExit(r.Code, r.Message)
}
