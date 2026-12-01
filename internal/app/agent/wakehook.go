package agent

// 届け物で起こす(ADR 0010 の段 B)。transport.Send が、届け物の kind(transport.WakeKinds)のときに herdr に聞く前に呼ぶ。
// 届け物の経路(tb send・返信・nudge・flush・承認の結果・scheduler のプロンプト)は、どれも最後に transport.Send を通るので、
// ここ 1 か所で起こす。起こすかどうかの判定(権限・delivery の block / hold)は、各経路が transport.Send を呼ぶ前に済ませている。

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"time"

	"github.com/imohiyoko/herdrorchestrator/internal/agents"
	"github.com/imohiyoko/herdrorchestrator/internal/kernel/herdr"
	"github.com/imohiyoko/herdrorchestrator/internal/kernel/store"
	"github.com/imohiyoko/herdrorchestrator/internal/kernel/transport"
)

func init() { transport.Waker = wakeForDelivery }

// afterDeliverLease はテスト用: 届け物の借用を取った直後に呼ぶ(状態の読み直しを確かめる)。
var afterDeliverLease = func() {}

// WakeBy は届け物で起こすときの主体(agent_ops の requested_by)。
const WakeBy = "system:wake"

// sendLease は届け物の借用の期限: 届けた直後に眠らせない時間(DeliverLeaseTTL)と、送り終えるまで
// (herdr の状態の取得と送信の 2 回の呼び出し。それぞれ上限 HERDR_CALL_TIMEOUT_SEC)の長いほう。
func sendLease() time.Duration {
	return max(agents.DeliverLeaseTTL(), 2*herdr.CallTimeout()+5*time.Second)
}

// wakeForDelivery は transport.Waker の中身。
//   - 動いている(running)宛先: 届け物の借用(deliver)を取ってから、ふつうに送る(handled=false)。
//     眠らせる・起こす操作が借用を持っていれば送らない(Busy。送り直しは経路の決まりどおり)。
//     借用を取ったあとに状態を読み直し、そのあいだに眠らされていれば借用を返して眠っている宛先として扱う。
//   - 起こしている途中(waking): 送らない(Busy)。起きたあとの送り直しで届く。
//   - 眠っている(sleeping): 起こして(最初の指示なし)、入力待ちになったら同じ届け物をふつうに送る(結果はその送信のもの)。
//     上限・起こす速さ・ほかの操作の途中なら Busy、起きたが入力待ちにならなければ Busy(動いているので送り直しで届く)、
//     起こせなければ(会話に戻れない・起動の失敗。台帳は stopped になり人に知らせる)Failed。
//   - それ以外(台帳に無い・stopped): 今までどおり(handled=false)。

func wakeForDelivery(sdb *sql.DB, session, target, msg, id, kind string, stderr io.Writer) (int, bool) {
	busy := func(why string) (int, bool) {
		transport.LogMessage(sdb, session, kind, id, target, msg, "busy")
		fmt.Fprintf(stderr, "tb: 宛先 '%s' は%sのため送りません。未送信(pending に残す): %s\n", target, why, id)
		return transport.Busy, true
	}
	state := func() string {
		var st string
		_ = sdb.QueryRow(`SELECT state FROM main.agents WHERE herdr_session=? AND name=?`, session, target).Scan(&st)
		return st
	}
	st := state()
	if st == "running" {
		holder := agents.NewHolder("deliver")
		ok, err := agents.AcquireDeliverLease(sdb, session, target, holder, sendLease())
		if err != nil { // 借用を書けない(DB の一時的なロックなど): 眠らせる操作と排他できないので送らない(送り直しで届く)
			return busy("借用を書けない(" + err.Error() + ")")
		}
		if !ok {
			why := "ほかの操作の途中"
			switch _, p := agents.LeaseHolder(sdb, session, target); p {
			case "sleep":
				why = "眠らせている途中"
			case "wake":
				why = "起こしている途中"
			}
			return busy(why)
		}
		afterDeliverLease()
		// 状態を読んでから借用を取るまでに眠らされていた(眠り終えて借用が空いていた)なら、取った借用を返して読み直す
		if st = state(); st == "running" {
			return 0, false
		}
		agents.ReleaseLease(sdb, session, target, holder)
	}
	switch st {
	case "waking":
		return busy("起こしている途中")
	case "sleeping":
	default:
		return 0, false
	}
	db := &store.DB{DB: sdb, Session: session}
	fmt.Fprintf(stderr, "tb: 宛先 '%s' は眠っています。起こして届けます: %s\n", target, id)
	// 起こすときは最初の指示を渡さず、起きたあとに同じ届け物をふつうに送る(届け物の文面・記録・確かめ方を変えない)
	r := WakeContext(context.Background(), db, target, "", WakeBy, stderr)
	if r.busy || r.Code == 4 { // 起こしていない(送り直しのたびに agent_ops を増やさない。送れなかったことは messages に残る)
		return busy("眠っていて、いまは起こせない(" + r.Out + ")")
	}
	agents.RecordOp(sdb, session, "wake", target, jsonArgs("ref", id, "kind", kind), WakeBy, r.Code, r.Out)
	switch {
	case r.Code != 0:
		transport.LogMessage(sdb, session, kind, id, target, msg, "failed")
		fmt.Fprintf(stderr, "tb: 宛先 '%s' を起こせませんでした。未送信(pending に残す): %s: %s\n", target, id, r.Out)
		return transport.Failed, true
	}
	// 起きた直後の借用(起こした側が届け物の借用に替えたもの)を確かめる。替えられていなければここで取る。
	// 期限は入力待ちを待つ時間(WaitReady)のぶん延ばす。待つのが長引いて切れても、送る直前にもう一度取るので、
	// そのあいだに眠らされていれば、取れない(眠らせている途中 → Busy)か、台帳が sleeping に戻っていて起こし直すかのどちらかで、
	// 閉じた pane に送ることはない。取れなければ(眠らせる操作が先に取った・書けない)送らない
	if ok, err := agents.AcquireDeliverLease(sdb, session, target, agents.NewHolder("deliver"), sendLease()+transport.ReadyWait()); err != nil || !ok {
		return busy("起こしたが、届け物の借用を取れない")
	}
	if !transport.WaitReady(target) { // 起きたが入力待ちにならない: 動いているので、送り直しで届く
		return busy("起こしたが、まだ入力待ちにならない")
	}
	// 台帳はもう running なので、もう一度通すと届け物の借用を取ってふつうに送る
	return transport.Send(sdb, session, target, msg, id, kind, stderr), true
}
