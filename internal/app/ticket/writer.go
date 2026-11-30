package ticket

import (
	"github.com/imohiyoko/herdrorchestrator/internal/app"
	"github.com/imohiyoko/herdrorchestrator/internal/kernel/store"
	"github.com/imohiyoko/herdrorchestrator/internal/notify"
	"github.com/imohiyoko/herdrorchestrator/internal/tickets"
)

// writer はチケットを書く操作が使うもの(DB・状態の定義・今の時刻)。
type writer struct {
	db  *store.DB
	st  tickets.StatusSet
	now string
}

// change は DB を開き、履歴のトリガーを主体で作り直して f を呼び、通知の規則を流す。
// 結果の状態は分類 cat の代表の状態。
func change(env *app.Env, who, id string, f func(*writer) error, cat string) (StateResult, error) {
	db, done, err := env.DB()
	if err != nil {
		return StateResult{}, internal(err)
	}
	defer done()
	w := &writer{db: db, st: tickets.LoadStatuses(db.DB, db.Session), now: env.NowString()}
	if err := events(env, db, who); err != nil {
		return StateResult{}, internal(err)
	}
	if err := f(w); err != nil {
		return StateResult{}, refused(err)
	}
	notify.TicketRules(db.DB, db.Session, w.st)
	return StateResult{ID: id, Status: w.st.Main(cat)}, nil
}

// doneGuard は agent がチケットを done の分類へ動かす前の確かめ: 先に終わらせるタスク(blocks)が残っていれば断る。
// 人は通す(上書きは人だけ。ADR 0004 の段 4)。
func doneGuard(db *store.DB, st tickets.StatusSet, who, id string) error {
	if who == "human" || who == "" {
		return nil
	}
	if b := tickets.OpenBlockers(db.DB, st, id); b != "" {
		return &tickets.Refused{Msg: "done にできません(先に終わらせるタスクがあります: " + b + "。終わるのを待つか、人が done にする): " + id}
	}
	return nil
}

// Write は DB を開き、履歴の主体を who で作り直して f を呼び、通知の規則を流す。ほかのサービスの操作がチケットを書くときに使う
// (tb team ask / assign)。f の誤りは tickets の断り(Refused など)なら tb の終了コード 1 / 2 の誤りにする。
func Write[T any](env *app.Env, who string, f func(db *store.DB, st tickets.StatusSet, now string) (T, error)) (T, error) {
	return withWriter(env, who, true, func(w *writer) (T, error) { return f(w.db, w.st, w.now) })
}
