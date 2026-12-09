package store

import (
	"database/sql"
	"strings"
)

// 表や列があるかを確かめる口。DB ごとに確かめ方(SQLite では sqlite_master と pragma_table_info)が違うので、
// ほかのパッケージはこの関数を使い、カタログを直接引かない。

// Querier は QueryRow を持つもの(*sql.DB・*DB・*sql.Tx)。
type Querier interface {
	QueryRow(query string, args ...any) *sql.Row
}

// HasTableSQL は表 ? があれば 1 行を返す SQL(引数は表の名前)。関数で問い合わせる口(rowfmt.Q など)に渡す。
func HasTableSQL() string {
	return `SELECT 1 FROM main.sqlite_master WHERE type='table' AND name=?`
}

// TableExists は表 name があるか。確かめられなければエラー。
func TableExists(q Querier, name string) (bool, error) {
	var one int
	switch err := q.QueryRow(HasTableSQL(), name).Scan(&one); err {
	case nil:
		return true, nil
	case sql.ErrNoRows:
		return false, nil
	default:
		return false, err
	}
}

// RelationExists は表かビュー name があるか(どちらでもよいとき)。確かめられなければエラー。
func RelationExists(q Querier, name string) (bool, error) {
	var n int
	if err := q.QueryRow(`SELECT COUNT(*) FROM main.sqlite_master WHERE type IN ('table','view') AND name=?`, name).Scan(&n); err != nil {
		return false, err
	}
	return n > 0, nil
}

// HasTable は表 name があるか。確かめられなければ false。
func HasTable(q Querier, name string) bool {
	ok, _ := TableExists(q, name)
	return ok
}

// Columns は表(またはビュー)table の列名を定義の順に返す。表が無ければ空。
func Columns(q Querier, table string) ([]string, error) {
	var s sql.NullString
	if err := q.QueryRow(`SELECT group_concat(name, char(31)) FROM (SELECT name FROM pragma_table_info(?) ORDER BY cid)`, table).Scan(&s); err != nil {
		return nil, err
	}
	if s.String == "" {
		return nil, nil
	}
	return strings.Split(s.String, "\x1f"), nil
}

// HasColumn は表(またはビュー)table に列 col があるか。確かめられなければ false。
func HasColumn(q Querier, table, col string) bool {
	var n int
	return q.QueryRow(`SELECT COUNT(*) FROM pragma_table_info(?) WHERE name=?`, table, col).Scan(&n) == nil && n > 0
}

// WithColumn は main にある種類 typ("table" か "view")のうち、列 col を持つものの名前を返す。
func WithColumn(db *sql.DB, typ, col string) ([]string, error) {
	rows, err := db.Query(`SELECT m.name FROM main.sqlite_master m WHERE m.type=? AND EXISTS
		(SELECT 1 FROM pragma_table_info(m.name) p WHERE p.name=?) ORDER BY m.name`, typ, col)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		names = append(names, n)
	}
	return names, rows.Err()
}
