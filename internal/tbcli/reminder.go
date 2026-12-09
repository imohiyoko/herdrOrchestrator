package tbcli

import (
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/imohiyoko/herdrorchestrator/internal/app"
	appreminder "github.com/imohiyoko/herdrorchestrator/internal/app/reminder"
)

const reminderUsage = `tb reminder list [--json]          人が忘れているかもしれないものを優先度順に出す(何も書かない)
tb reminder check                  出すものがあれば 0、無ければ 3(何も出さず、何も書かない)
tb reminder publish [--json]       まとめを出し、前回の記録を更新する(同じ項目は「継続(N 日目)」の 1 行。1 日 1 回は全件)
tb reminder scan [-p project] [--within N]   期限切れ・期限間近のタスクに履歴のイベントを 1 日 1 回ずつ残す
tb reminder nudge [<宛先> ...] [--pool] [--dry-run] [--wake <分類|状態>[,...]] [--idle-min N] [--max N] [--json]   チケットを握ったまま休んでいる agent に催促する
tb reminder parents [--dry-run] [--after-min N] [--json]   子の承認待ち・質問が N 分片付かないとき、idle な親に 1 体ずつ回す
(古い名前 tb reminders [--check | --publish] / tb due-scan / tb nudge も同じに使える。期限ファイルの取り込みは tb deadlines-import のまま)
`

// cmdReminder は tb reminder <list|check|publish|scan|nudge> と、古い名前 reminders / due-scan / nudge。
func cmdReminder(args []string, w, stderr io.Writer, legacy string) error {
	sub := legacy
	if sub == "" {
		if len(args) == 0 {
			fmt.Fprint(w, reminderUsage)
			return &exit{exitUsage, ""}
		}
		sub, args = args[0], args[1:]
		switch sub {
		case "help", "-h", "--help":
			fmt.Fprint(w, reminderUsage)
			return nil
		case "list", "publish":
			for _, a := range args {
				if a != "--json" {
					return usage("reminder %s: 不明な引数 %s(--json だけ)", sub, a)
				}
			}
			if sub == "publish" {
				args = append([]string{"--publish"}, args...)
			}
			sub = "reminders"
		case "check":
			if len(args) != 0 {
				return usage("reminder check(引数なし)")
			}
			sub, args = "reminders", []string{"--check"}
		case "scan":
			sub = "due-scan"
		case "nudge":
		case "parents":
			return reminderParents(args, w, stderr)
		default:
			return usage("reminder: 不明なサブコマンド %s(list / check / publish / scan / nudge / parents)", sub)
		}
	}
	switch sub {
	case "reminders":
		return reminders(args, w, stderr)
	case "due-scan":
		return dueScan(args, w, stderr)
	default:
		return nudge(args, w, stderr)
	}
}

// reminders は cmd_reminders。
func reminders(args []string, w, stderr io.Writer) error {
	mode, js := "show", false
	for _, a := range args {
		switch a {
		case "--check":
			mode = "check"
		case "--publish":
			mode = "publish"
		case "--json":
			js = true
		default:
			return usage("reminders: 不明な引数 %s(--check | --publish [--json] | --json)", a)
		}
	}
	db, _, err := openCmd(stderr)
	if err != nil {
		return err
	}
	defer db.Close()
	if mode == "publish" {
		return remindersPublish(db, js, w, stderr)
	}
	td, err := today() // TB_TODAY が日付でなければ、ここで使い方の誤り
	if err != nil {
		return err
	}
	var r appreminder.ListResult
	if err := callAppW(db, app.Human(), stderr, "reminder.list", appreminder.ListReq{Today: td}, &r); err != nil {
		return err
	}
	if mode == "check" { // 何も書かない・何も出さない
		if r.Changed {
			return nil
		}
		return &exit{appreminder.NoChange, ""}
	}
	if js {
		fmt.Fprintln(w, `{"full":`+strconv.FormatBool(r.Full)+`,"removed":`+r.Removed+`,"items":`+r.Items+"}")
	} else {
		fmt.Fprintln(w, r.Text)
	}
	return nil
}

// remindersPublish は reminders --publish(reminder.publish)。
func remindersPublish(db *app.DB, js bool, w, stderr io.Writer) error {
	td, err := today() // TB_TODAY が日付でなければ、ここで使い方の誤り
	if err != nil {
		return err
	}
	var r appreminder.PublishResult
	if err := callAppNoHerdr(db, "tb reminder publish", stderr, "reminder.publish", appreminder.PublishReq{Today: td}, &r); err != nil {
		return err
	}
	if js {
		fmt.Fprintln(w, `{"full":`+strconv.FormatBool(r.Full)+`,"removed":`+r.Removed+`,"items":`+r.Items+"}")
	} else {
		fmt.Fprintln(w, r.Text)
	}
	return nil
}

var reProject = regexp.MustCompile(`^[A-Za-z0-9_]+$`)

var reWithin = regexp.MustCompile(`^[0-9]{1,3}$`)

// dueScan は cmd_due-scan。
func dueScan(args []string, w, stderr io.Writer) error {
	within, project := 1, ""
	for i := 0; i < len(args); i++ {
		switch a := args[i]; a {
		case "-p", "--project":
			if i+1 >= len(args) {
				return usage("%s に値が必要です", a)
			}
			if !reProject.MatchString(args[i+1]) {
				return usage("project は英数字と _ のみ: %s", args[i+1])
			}
			project = args[i+1]
			i++
		case "--within":
			if i+1 >= len(args) {
				return usage("%s に値が必要です", a)
			}
			if !reWithin.MatchString(args[i+1]) {
				return usage("due-scan: --within は 0〜999 の日数: %s", args[i+1])
			}
			within, _ = strconv.Atoi(args[i+1])
			i++
		default:
			return usage("due-scan: 不明な引数 %s", a)
		}
	}
	db, _, err := openCmd(stderr)
	if err != nil {
		return err
	}
	defer db.Close()
	td, err := today()
	if err != nil {
		return err
	}
	var r appreminder.ScanResult
	if err := callAppNoHerdr(db, "tb reminder scan", stderr, "reminder.scan", appreminder.ScanReq{Project: project, Within: &within, Today: td}, &r); err != nil {
		return err
	}
	over, soon := r.Overdue, r.DueSoon
	fmt.Fprintf(w, "overdue %d due_soon %d\n", over, soon)
	return nil
}

// nudge は cmd_nudge。
func nudge(args []string, w, stderr io.Writer) error {
	var in appreminder.NudgeReq
	js := false
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "--dry-run":
			in.DryRun = true
		case a == "--wake":
			if i+1 >= len(args) {
				return usage("%s に値が必要です", a)
			}
			in.Wake = append(in.Wake, args[i+1])
			i++
		case a == "--json":
			js = true
		case a == "--pool":
			in.Pool = true
		case a == "--idle-min" || a == "--max":
			if i+1 >= len(args) {
				return usage("%s に値が必要です", a)
			}
			if a == "--max" {
				in.Max = args[i+1]
			} else {
				in.IdleMin = args[i+1]
			}
			i++
		case strings.HasPrefix(a, "-"):
			return usage("nudge [<宛先> ...] [--pool] [--dry-run] [--wake <分類|状態>[,...]] [--idle-min N] [--max N] [--json]")
		default: // 宛先(agent 名の glob か @役割の glob)。明示したら ignore は適用しない
			in.Targets = append(in.Targets, a)
		}
	}
	idle, mx := appreminder.NudgeLimits()
	if in.IdleMin != "" || hasArg(args, "--idle-min") {
		idle = in.IdleMin
	}
	if in.Max != "" || hasArg(args, "--max") {
		mx = in.Max
	}
	if !appreminder.ValidLimits(idle, mx) { // 人だけの確かめより先に(使い方の誤りは 2)
		return usage("nudge: --idle-min / --max(TB_NUDGE_IDLE_MIN / TB_NUDGE_MAX)は数字(--max は unlimited も可)")
	}
	in.IdleMin, in.Max = idle, mx
	if !in.DryRun {
		if err := requireHuman("tb nudge"); err != nil {
			return err
		}
	}
	db, _, err := openCmd(stderr)
	if err != nil {
		return err
	}
	defer db.Close()
	var r appreminder.NudgeResult
	if err := callAppW(db, app.Human(), stderr, "reminder.nudge", in, &r); err != nil {
		return err
	}
	for _, x := range r.Rows {
		if js {
			fmt.Fprintf(w, `{"agent":%s,"task":%s,"result":%s,"reason":%s}`+"\n", jqString(x.Agent), jqString(x.Task), jqString(x.Result), jqString(x.Reason))
		} else {
			fmt.Fprintln(w, strings.Join([]string{x.Agent, x.Task, x.Result, x.Reason}, "\t"))
		}
	}
	return nil
}

// reminderParents は tb reminder parents(ADR 0012)。
func reminderParents(args []string, w, stderr io.Writer) error {
	const use = "reminder parents [--dry-run] [--after-min N] [--json]"
	var in appreminder.ParentsReq
	js := false
	for i := 0; i < len(args); i++ {
		switch a := args[i]; a {
		case "--dry-run":
			in.DryRun = true
		case "--json":
			js = true
		case "--after-min":
			if i+1 >= len(args) {
				return usage("%s に値が必要です", a)
			}
			in.AfterMin = args[i+1]
			i++
		default:
			return usage(use)
		}
	}
	if in.AfterMin == "" {
		in.AfterMin = appreminder.ParentsMin()
	}
	if !reDigitsOnly.MatchString(in.AfterMin) { // 人だけの確かめより先に(使い方の誤りは 2)
		return usage("reminder parents: --after-min(TB_PARENT_FOLLOWUP_MIN)は数字")
	}
	if !in.DryRun {
		if err := requireHuman("tb reminder parents"); err != nil {
			return err
		}
	}
	db, _, err := openCmd(stderr)
	if err != nil {
		return err
	}
	defer db.Close()
	var r appreminder.ParentsResult
	if err := callAppW(db, app.Human(), stderr, "reminder.parents", in, &r); err != nil {
		return err
	}
	for _, x := range r.Rows {
		if js {
			fmt.Fprintf(w, `{"item":%s,"child":%s,"parent":%s,"result":%s,"reason":%s}`+"\n", jqString(x.Item), jqString(x.Child), jqString(x.Parent), jqString(x.Result), jqString(x.Reason))
		} else {
			fmt.Fprintln(w, strings.Join([]string{x.Item, x.Child, x.Parent, x.Result, x.Reason}, "\t"))
		}
	}
	return nil
}

var reDigitsOnly = regexp.MustCompile(`^[0-9]+$`)

// hasArg は args に name があるか。
func hasArg(args []string, name string) bool { return slices.Contains(args, name) }
