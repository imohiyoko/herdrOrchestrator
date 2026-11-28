package rowfmt

// 入口が JSON の行や表示を組むときの部品(ADR 0008)。中身は internal/kernel/jv と kernel/util。

import (
	"github.com/imohiyoko/herdrorchestrator/internal/kernel/jv"
	"github.com/imohiyoko/herdrorchestrator/internal/kernel/util"
)

type (
	// Obj は鍵の順を保つ JSON のオブジェクト。KV はその 1 つ。
	Obj = jv.Obj
	KV  = jv.KV
)

// Compact は jq -c の形の JSON。Scalar は jq -r の形の 1 つの値。
func Compact(v any) string { return jv.Compact(v) }
func Scalar(v any) string  { return jv.Scalar(v) }

// Number は数の文字列を JSON の数として出す値。NumStr は数を jq と同じ形の文字列にする。
func Number(s string) any               { return jv.Number(s) }
func NumStr(f float64) string           { return jv.NumStr(f) }
func DecodeAll(b []byte) ([]any, error) { return jv.DecodeAll(b) }

// Oneline は改行を空白にして n 字で切る。JQString は jq の @json と同じ文字列の書き方。
func Oneline(s string, n int) string { return util.Oneline(s, n) }
func JQString(s string) string       { return util.JQString(s) }
