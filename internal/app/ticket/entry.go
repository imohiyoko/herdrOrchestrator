package ticket

// tb の入口が引数を確かめる・表示を組むときに使うタスクの部品(ADR 0008)。中身は internal/tickets。

import (
	"database/sql"
	"io"

	"github.com/imohiyoko/herdrorchestrator/internal/kernel/store"
	"github.com/imohiyoko/herdrorchestrator/internal/tickets"
)

type (
	// StatusSet はこのセッションの状態の定義(状態名と分類)。
	StatusSet = tickets.StatusSet
	// Change は tb update の 1 つの変更(UpdateReq.Changes)。
	Change = tickets.Change
	// CommentSpec は書くコメントの中身。
	CommentSpec = tickets.CommentSpec
	// Refused は tickets の断り(Invalid なら使い方の誤り)。
	Refused = tickets.Refused
)

var (
	// Types はタスクの種別、Priorities は優先度、Categories は状態の分類。
	Types      = tickets.Types
	Priorities = tickets.Priorities
	Categories = tickets.Categories
)

// LoadStatuses はこのセッションの状態の定義を読む。
func LoadStatuses(db *sql.DB, session string) StatusSet { return tickets.LoadStatuses(db, session) }

// Order は一覧の並べ方(--sort)の SQL(知らない名前なら false)。
func Order(sort string) (string, bool) { return tickets.Order(sort) }

// Text は DB の値を tb の表示の文字列にする。
func Text(v any) string { return tickets.Text(v) }

// ValidType・ValidPriority・ValidPoints・NeedDue は tb add / update の値の確かめ(断りは *Refused)。
func ValidType(v string) error     { return tickets.ValidType(v) }
func ValidPriority(v string) error { return tickets.ValidPriority(v) }
func ValidPoints(v string) error   { return tickets.ValidPoints(v) }
func NeedDue(v string) error       { return tickets.NeedDue(v) }

// LabelsJSON は引数(それぞれカンマ区切り可)→ ラベルの配列(重複なし・辞書順)。
func LabelsJSON(args []string) ([]string, error) { return tickets.LabelsJSON(args) }

// SystemLabelOf は設定 system-labels の用途のラベル(team の {team} は置き換えない)。
func SystemLabelOf(db *store.DB, warn io.Writer, use string) string {
	return tickets.SystemLabelOf(db, warn, use)
}

// CheckComment はコメントの中身の確かめ(書く前。断りは *Refused)。
func CheckComment(db *store.DB, sp CommentSpec) ([]string, error) {
	return tickets.CheckComment(db, sp)
}

// LinkCheck はタスクのつながりの確かめ(書く前。断りは *Refused)。
func LinkCheck(db *store.DB, name, from, typ, to string) error {
	return tickets.LinkCheck(db, name, from, typ, to)
}

// SetupEvents は接続ごとの履歴(task_events)のトリガーを、変えた者 actor で作る。
func SetupEvents(db *sql.DB, actor string) error { return tickets.SetupEvents(db, actor) }
