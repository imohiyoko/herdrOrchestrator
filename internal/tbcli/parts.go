package tbcli

import (
	"fmt"
	"io"
	"strings"

	apprecipe "github.com/imohiyoko/herdrorchestrator/internal/app/recipe"
)

// 部品(taskboard/lib/recipes.sh の cmd_parts / cmd_part-check / cmd_part-risk)。読むだけで DB は使わない。

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

func dashIfEmpty(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func cmdParts(args []string, w, stderr io.Writer) error {
	json := false
	for _, a := range args {
		if a != "--json" {
			return usage("parts: 不明な引数 %s", a)
		}
		json = true
	}
	var r apprecipe.PartsResult
	if err := callAppRead("recipe.part.list", apprecipe.PartsReq{}, &r); err != nil {
		return err
	}
	for _, p := range r.Parts {
		if json {
			fmt.Fprintln(w, jsonC("name", p.Name, "side", p.Side, "risk", p.Risk, "human_only", p.HumanOnly, "runner", p.Runner,
				"ops", p.Ops, "args", p.Args, "desc", p.Desc))
			continue
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", p.Name, p.Side, p.Risk, yesNo(p.HumanOnly), p.Runner,
			dashIfEmpty(strings.Join(p.Ops, " ")), dashIfEmpty(strings.Join(p.Args, " ")), p.Desc)
	}
	return nil
}

func cmdPartCheck(args []string, w, stderr io.Writer) error {
	if len(args) < 1 || strings.HasPrefix(args[0], "-") {
		return usage("part-check <部品> [<名前>=<値> ...](部品の一覧は tb parts)")
	}
	var r apprecipe.PartCheckResult
	if err := callAppRead("recipe.part.check", apprecipe.PartCheckReq{Part: args[0], Args: args[1:]}, &r); err != nil {
		return err
	}
	p := r.Part
	fmt.Fprintf(w, "part: %s\nrisk: %s\nhuman_only: %s\nrunner: %s\n", p.Name, p.Risk, yesNo(p.HumanOnly), p.Runner)
	if r.Failed != "" {
		return die("%s", r.Failed)
	}
	for _, o := range r.CheckedOp {
		fmt.Fprintf(w, "op: %s\n", o)
	}
	return nil
}

func cmdPartRisk(args []string, w, stderr io.Writer) error {
	if len(args) < 1 {
		return usage("part-risk <部品> ...(部品の並びのリスク階層 = 最大)")
	}
	for _, a := range args {
		if a == "" || strings.Contains(a, ",") { // 操作には , 区切りで渡すので、ここで断る(部品の名前に , は無い)
			return die("部品の一覧にありません: %s(tb parts)", a)
		}
	}
	var r apprecipe.PartRiskResult
	if err := callAppRead("recipe.part.risk", apprecipe.PartRiskReq{Parts: strings.Join(args, ",")}, &r); err != nil {
		return err
	}
	fmt.Fprintln(w, r.Risk)
	return nil
}
