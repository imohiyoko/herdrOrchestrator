package tbcli

import (
	"fmt"
	"io"

	"github.com/imohiyoko/herdrorchestrator/internal/app"
	appgate "github.com/imohiyoko/herdrorchestrator/internal/app/gate"
	appreview "github.com/imohiyoko/herdrorchestrator/internal/app/review"
	"github.com/imohiyoko/herdrorchestrator/internal/kernel/store"
)

// cmdGate は tb gate <evaluate|execute|ingest-review|ingest-events|reviewers>(API の gate.run)。
func cmdGate(args []string, w, stderr io.Writer, stdin io.Reader) error {
	db, _, err := openCmd(stderr) // tb 共通の起動処理(DB を開けなければ 1)
	if err != nil {
		return err
	}
	defer db.Close()
	sub := ""
	if len(args) > 0 {
		sub, args = args[0], args[1:]
	}
	return gateRun(db, sub, args, w, stderr, stdin)
}

func gateRun(db *store.DB, sub string, args []string, w, stderr io.Writer, stdin io.Reader) error {
	var r appgate.RunResult
	if err := callAppCLI(db, w, stderr, stdin, "gate.run", appgate.RunReq{Sub: sub, Args: args}, &r); err != nil {
		return err
	}
	if r.Pending != nil {
		return pendingExit(w, r.Pending)
	}
	return cliExit(r.Code, r.Message)
}

// cmdReview は tb review <pack|submit> と、古い名前 review-pack / review-submit。
func cmdReview(args []string, w, stderr io.Writer, legacy string) error {
	sub := legacy
	if sub == "" {
		if len(args) == 0 {
			fmt.Fprint(w, reviewUsage)
			return &exit{exitUsage, ""}
		}
		sub, args = args[0], args[1:]
		switch sub {
		case "help", "-h", "--help":
			fmt.Fprint(w, reviewUsage)
			return nil
		case "pack":
			sub = "review-pack"
		case "submit":
			sub = "review-submit"
		default:
			return usage("review: 不明なサブコマンド %s(pack / submit)", sub)
		}
	}
	db, _, err := openCmd(stderr)
	if err != nil {
		return err
	}
	defer db.Close()
	if sub == "review-pack" {
		return reviewPack(db, args, w)
	}
	return reviewSubmit(db, args, w, stderr)
}

const reviewUsage = `tb review pack [--since ISO8601] [--mark]   会計役に渡すレビュー材料(集計と上位だけ)
tb review submit <task-id> --lineage L --sha S --blocker N --should N --verdict pass|fail [--pr o/r#n] [--evidence PATH]   レビュー結果を記録する
(古い名前 tb review-pack / tb review-submit も同じに使える)
`

func reviewPack(db *store.DB, args []string, w io.Writer) error {
	since, mark := "", false
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--since":
			if i+1 >= len(args) {
				return usage("--since に値が必要です")
			}
			since = args[i+1]
			i++
		case "--mark":
			mark = true
		default:
			return usage("review-pack: 不明な引数 %s", args[i])
		}
	}
	var r appreview.PackResult
	if err := callAppW(db, app.Human(), io.Discard, "review.pack", appreview.PackReq{Since: since, Mark: mark}, &r); err != nil {
		return err
	}
	fmt.Fprint(w, r.Text)
	if r.LogUnreadable { // bash は pipefail と set -e でその場で終わる(終了コード 5、何も言わない)
		return &exit{code: 5}
	}
	if r.Failed != "" {
		return die("%s", r.Failed)
	}
	return nil
}

// reviewSubmit は cmd_review-submit(API の gate.run)。終了コード: 0 記録した / 2 使い方 / 3 送信者を特定できない / 4 作者と同一・作者を確かめられない / 5 役割・系統が許されない / 1 その他。
func reviewSubmit(db *store.DB, args []string, w, stderr io.Writer) error {
	return gateRun(db, "review-submit", args, w, stderr, nil)
}
