package tbcli

// tb limits(taskboard/lib/limits.sh の cmd_limits): 動作 agent 数などの制限を見る・変える。

import (
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/imohiyoko/herdrorchestrator/internal/app"
	"github.com/imohiyoko/herdrorchestrator/internal/app/agent"
	"github.com/imohiyoko/herdrorchestrator/internal/kernel/store"
)

func atoi(s string) int { n, _ := strconv.Atoi(s); return n }

func limitsUsageErr() error { return usage("limits show|set|unset|mode|get|check|watcher-enabled") }

func cmdLimits(args []string, w, stderr io.Writer) error {
	if len(args) < 1 {
		return limitsUsageErr()
	}
	db, _, err := openCmd(stderr)
	if err != nil {
		return err
	}
	defer db.Close()
	sub, args := args[0], args[1:]
	call := func(op string, in, out any) error { return callAppW(db, app.Human(), stderr, op, in, out) }
	var kv agent.LimitKV
	switch sub {
	case "show":
		return limitsShow(db, args, w, stderr)
	case "get":
		if len(args) != 1 {
			return usage("limits get <キー>")
		}
		if err := call("agent.limits.get", agent.LimitKeyReq{Key: args[0]}, &kv); err != nil {
			return err
		}
		fmt.Fprintln(w, kv.Value)
		return nil
	case "set":
		if len(args) != 2 {
			return usage("limits set <キー> <値>(キー: %s。空にする値は '')", strings.Join(agent.LimitKeys, " "))
		}
		if err := appErr(agent.CheckLimit(args[0], &args[1])); err != nil {
			return err
		}
		if err := requireHuman("tb limits set"); err != nil {
			return err
		}
		if err := call("agent.limits.set", agent.LimitSetReq{Key: args[0], Value: args[1]}, &kv); err != nil {
			return err
		}
		fmt.Fprintf(w, "%s = %s\n", kv.Key, kv.Value)
		return nil
	case "unset":
		if len(args) != 1 {
			return usage("limits unset <キー>")
		}
		if err := appErr(agent.CheckLimit(args[0], nil)); err != nil {
			return err
		}
		if err := requireHuman("tb limits unset"); err != nil {
			return err
		}
		if err := call("agent.limits.unset", agent.LimitKeyReq{Key: args[0]}, &kv); err != nil {
			return err
		}
		fmt.Fprintf(w, "%s unset(既定に戻る)\n", args[0])
		return nil
	case "mode":
		if len(args) != 1 {
			return usage("limits mode normal|lean|minimal")
		}
		if !agent.ValidLimitMode(args[0]) {
			return usage("limits mode: normal|lean|minimal のどれか: %s", args[0])
		}
		if err := requireHuman("tb limits mode"); err != nil {
			return err
		}
		var r agent.LimitModeResult
		if err := call("agent.limits.mode", agent.LimitModeReq{Mode: args[0]}, &r); err != nil {
			return err
		}
		fmt.Fprintf(w, "mode %s\n", r.Mode)
		for _, x := range r.Values {
			v := x.Value
			if x.Unset {
				v = "(既定)"
			}
			fmt.Fprintf(w, "  %-18s = %s\n", x.Key, v)
		}
		return nil
	case "watcher-enabled":
		if len(args) != 1 {
			return usage("limits watcher-enabled <見張りの名前>")
		}
		var r agent.WatcherResult
		if err := call("agent.limits.watcher", agent.WatcherReq{Name: args[0]}, &r); err != nil {
			return err
		}
		if !r.Enabled {
			return &exit{exitErr, ""}
		}
		return nil
	case "check":
		if len(args) != 1 {
			return usage("limits check incident-open|running")
		}
		var r agent.LimitCheckResult
		if err := call("agent.limits.check", agent.LimitCheckReq{What: args[0]}, &r); err != nil {
			return err
		}
		fmt.Fprintln(w, r.Text)
		return nil
	}
	return usage("limits: 不明なサブコマンド %s(show|set|unset|mode|get|check|watcher-enabled)", sub)
}

func limitsShow(db *store.DB, args []string, w, stderr io.Writer) error {
	js, line := false, false
	for _, a := range args {
		switch a {
		case "--json":
			js = true
		case "--line":
			line = true
		default:
			return usage("limits show: 不明な引数 %s", a)
		}
	}
	var r agent.LimitsShowResult
	if err := callAppW(db, app.Human(), io.Discard, "agent.limits.show", agent.LimitsShowReq{JSON: js, Line: line}, &r); err != nil {
		return err
	}
	fmt.Fprint(w, r.Text)
	if r.Unsynced && !js && !line {
		flush(w) // 標準出力の行との順を bash と同じにする
		fmt.Fprintln(stderr, "注意: herdr agent list に失敗したため、台帳の値で数えました")
	}
	fmt.Fprint(w, r.Tail)
	return nil
}
