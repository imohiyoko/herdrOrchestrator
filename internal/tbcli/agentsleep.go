package tbcli

import (
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/imohiyoko/herdrorchestrator/internal/app"
	"github.com/imohiyoko/herdrorchestrator/internal/app/agent"
)

// tb agent sleep <名前> / tb agent wake <名前> [--prompt P](ADR 0010 の段 A)。中身は agent.sleep / agent.wake。

func cmdAgentSleep(args []string, w, stderr io.Writer) error {
	if len(args) >= 1 && args[0] == "--idle" {
		return cmdAgentSleepIdle(args[1:], w, stderr)
	}
	if len(args) != 1 || strings.HasPrefix(args[0], "-") {
		return usage("agent sleep <名前> | agent sleep --idle [--dry-run|--apply]")
	}
	return agentSleepCall(args[0], "agent.sleep", agent.SleepReq{Name: args[0]}, w, stderr)
}

func cmdAgentWake(args []string, w, stderr io.Writer) error {
	if len(args) < 1 || strings.HasPrefix(args[0], "-") {
		return usage("agent wake <名前> [--prompt P]")
	}
	in := agent.WakeReq{Name: args[0]}
	for i := 1; i < len(args); i++ {
		switch a := args[i]; a {
		case "--prompt":
			if i+1 >= len(args) {
				return usage("%s に値が必要です", a)
			}
			in.Prompt = args[i+1]
			i++
		default:
			return usage("agent wake: 不明な引数 %s", a)
		}
	}
	if utf8.RuneCountInString(in.Prompt) > 4000 {
		return usage("agent wake: --prompt は 4000 字まで")
	}
	return agentSleepCall(in.Name, "agent.wake", in, w, stderr)
}

func agentSleepCall(name, op string, in any, w, stderr io.Writer) error {
	if err := validAgentName(name); err != nil {
		return err
	}
	db, _, err := openCmd(stderr)
	if err != nil {
		return err
	}
	defer db.Close()
	by, err := requester()
	if err != nil {
		return err
	}
	var res agent.SleepResult
	if err := callAppW(db, app.PrincipalOf(by), stderr, op, in, &res); err != nil {
		return err
	}
	fmt.Fprintln(w, res.Out)
	return nil
}

// cmdAgentSleepIdle は tb agent sleep --idle [--dry-run|--apply](ADR 0010 の段 C。job agent-sleep が呼ぶ)。中身は agent.sleep.idle。
// 既定は --dry-run(眠らせずに候補だけを出す)。
func cmdAgentSleepIdle(args []string, w, stderr io.Writer) error {
	apply := false
	for _, a := range args {
		switch a {
		case "--dry-run":
			apply = false
		case "--apply":
			apply = true
		default:
			return usage("agent sleep --idle: 不明な引数 %s", a)
		}
	}
	db, _, err := openCmd(stderr)
	if err != nil {
		return err
	}
	defer db.Close()
	by, err := requester()
	if err != nil {
		return err
	}
	var r agent.SleepIdleResult
	if err := callAppW(db, app.PrincipalOf(by), stderr, "agent.sleep.idle", agent.SleepIdleReq{Apply: apply}, &r); err != nil {
		return err
	}
	for _, l := range r.Lines {
		fmt.Fprintln(w, l)
	}
	return nil
}
