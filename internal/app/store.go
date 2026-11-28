package app

// 入口が DB を開く・渡すときの型(ADR 0008)。中身は internal/kernel/store。

import "github.com/imohiyoko/herdrorchestrator/internal/kernel/store"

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
