package config

// tb の入口が設定を読む・書くときに使う部品(ADR 0008)。中身は internal/kernel/config。
// 書き込みの確かめ(人だけ・policy の変更)は呼ぶ側が先にする。

import (
	"database/sql"

	kconfig "github.com/imohiyoko/herdrorchestrator/internal/kernel/config"
)

type (
	// Key は設定のキーの情報(ファイル名・環境変数)。
	Key = kconfig.Key
	// ErrSymlink は書く先がシンボリックリンクのとき(書かない)。
	ErrSymlink = kconfig.ErrSymlink
)

// Keys は設定のキーの一覧。
var Keys = kconfig.Keys

// Info はキーの情報(知らないキーなら false)。Dir は checkout の設定の置き場(TB_CONFIG_DIR)。
func Info(key string) (Key, bool) { return kconfig.Info(key) }
func Dir() string                 { return kconfig.Dir() }

// Lookup は今効いている本文と出どころ(db:<セッション> / db:* / file:<パス> / none)。
func Lookup(db *sql.DB, session, key string) (body, src string, ok bool) {
	return kconfig.Lookup(db, session, key)
}

// LookupStrict は Lookup と同じで、読めなかった理由も返す。
func LookupStrict(db *sql.DB, session, key string) (body, src string, ok bool, readErr string) {
	return kconfig.LookupStrict(db, session, key)
}

// DBRowAt は DB の行そのもの(shared なら全セッション共通の行)。HasRowAt はその行があるか。
func DBRowAt(db *sql.DB, session, key string, shared bool) (string, error) {
	return kconfig.DBRowAt(db, session, key, shared)
}
func HasRowAt(db *sql.DB, session, key string, shared bool) (bool, error) {
	return kconfig.HasRow(db, session, key, shared)
}

// DBPut は DB の行を書く。Unset は DB の行を消す。WriteFile は設定のファイルを書く(シンボリックリンクには書かない)。
func DBPut(db *sql.DB, session, key, body, how string, shared bool, by string) error {
	return kconfig.DBPut(db, session, key, body, how, shared, by)
}
func Unset(db *sql.DB, session, key string, shared bool) error {
	return kconfig.Unset(db, session, key, shared)
}
func WriteFile(f, body string) error { return kconfig.WriteFile(f, body) }

// Msg は設定 messages の文言(無ければ def)。
func Msg(db *sql.DB, session, code, def string, kv ...string) string {
	return kconfig.Msg(db, session, code, def, kv...)
}

// Trim・Lines・IsSpace は設定の本文の読み方(空白の扱いを設定の読み取りと同じにする)。
func Trim(s string) string       { return kconfig.Trim(s) }
func Lines(body string) []string { return kconfig.Lines(body) }
func IsSpace(r rune) bool        { return kconfig.IsSpace(r) }
