package app

// 入口が DB を開く・渡すときの型(ADR 0008)。中身は internal/kernel/store。

import (
	"database/sql"

	"github.com/imohiyoko/herdrorchestrator/internal/kernel/store"
)

type (
	// DB は herdr のセッションに結びついた DB(操作の Env.DB が返すものと同じ)。
	DB = store.DB
	// StoreOptions は DB を開くときの選び(スキーマの置き場など)。
	StoreOptions = store.Options
)

// OpenDB は path の DB を session のものとして開く(スキーマを当てる)。
func OpenDB(path, session string, opt *StoreOptions) (*DB, error) {
	return store.Open(path, session, opt)
}

// OpenRO は path の DB を読むだけで開く(timeoutMS はロックを待つ時間)。
func OpenRO(path string, timeoutMS int) (*sql.DB, error) { return store.OpenRO(path, timeoutMS) }

// Each は q の行を 1 つずつ f に渡す。
func Each(db *sql.DB, q string, args []any, f func(cols []string, vals []any) error) error {
	return store.Each(db, q, args, f)
}

// QuoteSQL は SQL の文字列の書き方('…')。
func QuoteSQL(s string) string { return store.Quote(s) }
