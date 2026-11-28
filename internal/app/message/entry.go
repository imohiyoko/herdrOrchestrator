package message

// tb の入口が直接使っていた送信の部品(入力の確かめ、報告コメントの配送)。ADR 0008。

import (
	"database/sql"
	"io"

	"github.com/imohiyoko/herdrorchestrator/internal/kernel/store"
	"github.com/imohiyoko/herdrorchestrator/internal/message"
)

// SendKinds は送信の種別(task / info / answer)。
var SendKinds = message.SendKinds

// SendSpec は 1 通の送信。SendRefused は受け付けなかった理由(Usage なら使い方の誤り)。
type (
	SendSpec    = message.SendSpec
	SendRefused = message.SendRefused
)

// CheckSend は送信の入力の確かめ(送信者が決まる前に見るもの。断りは *SendRefused)。
func CheckSend(db *sql.DB, s SendSpec) error { return message.CheckSend(db, s) }

// CommentDelivery は報告コメントの配送の結果。ErrCommentNotFound はコメントが無いとき。
type (
	CommentDelivery    = message.CommentDelivery
	ErrCommentNotFound = message.ErrCommentNotFound
)

// DeliverComment は報告コメント C-<ref>(ref は数字だけ)を指揮役へ届ける。warn は送信の警告の書き込み先。
func DeliverComment(db *store.DB, ref, now string, warn io.Writer) (CommentDelivery, error) {
	return message.DeliverComment(db, ref, now, warn)
}
