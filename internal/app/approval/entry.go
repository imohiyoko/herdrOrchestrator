package approval

// tb の入口が ask で止めたコマンドを積む・承認されたコマンドを依頼者として 1 回だけ動かす(ADR 0007 の段 4)。
// プロセスに結びつく部分(標準入力を読む、呼び出し元の名前、TB_PRIORITY、承認された子の pane の付け替え)は tb に残し、
// 表 requests を読み書きする部分をここに置く(ADR 0008)。

import (
	"database/sql"
	"encoding/json"
	"strconv"
	"strings"

	herdr "github.com/imohiyoko/herdrorchestrator/internal/kernel/herdr"
	"github.com/imohiyoko/herdrorchestrator/internal/kernel/store"
	"github.com/imohiyoko/herdrorchestrator/internal/requests"
)

var (
	// ReQID は承認待ちの ID(Q-<n>)、ReOID は前の送信の ID(O-<n>)。
	ReQID = requests.ReQID
	ReOID = requests.ReOID
)

// Num は Q-<n> / O-<n> / L-<n> の数(読めなければ 0)。
func Num(s string) int64 { return requests.Num(s) }

// CutHash は「<名前>#<ハッシュ>」のハッシュを落とす。
func CutHash(s string) string { return requests.CutHash(s) }

// Refused は断り(tb は 1、Usage なら使い方の誤りで 2)。
type Refused = requests.Refused

// IO は承認したコマンドを動かす子の出力の先と環境(requests.IO)。
type IO = requests.IO

// Cmd は requests に積むコマンドの 1 行。Tier は ask(pending)/ allow(allowed)/ deny(denied)。
// Stdin は WithStdin のときだけ残す(allow は標準入力を読まない)。Now は記録の時刻。
type Cmd struct {
	Tier, Op, Target, Rule, Who string
	Priority                    int
	Args                        []string
	Stdin                       []byte
	WithStdin                   bool
	Now                         string
}

// InsertCmd は requests にコマンドの 1 行を足し、Q-<n> を返す。ask なら承認できる人・agent に知らせる。
// 会話(tb conv)の文面は DB・記録に書かない約束(README)なので、引数と標準入力は残さず、コマンドの語だけ残す(承認しても実行できない)。
func InsertCmd(db *sql.DB, session string, c Cmd) (string, error) {
	status, decidedBy, decidedAt := "pending", sql.NullString{}, sql.NullString{}
	switch c.Tier {
	case "allow":
		status = "allowed"
	case "deny":
		status = "denied"
	}
	if c.Tier != "ask" {
		decidedBy = sql.NullString{String: "policy", Valid: true}
		decidedAt = sql.NullString{String: c.Now, Valid: true}
	}
	pl := map[string]any{"args": c.Args}
	if c.WithStdin {
		pl["stdin"] = string(c.Stdin)
	}
	detail := "tb " + strings.Join(c.Args, " ")
	if words, ok := requests.ConvWords(c.Args); ok {
		pl = map[string]any{"args": []string{}, "redacted": true}
		detail = "tb " + strings.Join(words, " ") + "(会話の文面を含みうるため、引数と標準入力は残していません)"
	}
	payload, _ := json.Marshal(pl)
	id, err := requests.InsertCmd(db, requests.CmdRow{Session: session, Requester: c.Who, Op: c.Op, Target: c.Target, Priority: c.Priority, Detail: detail,
		Payload: string(payload), Status: status, Tier: c.Tier, Rule: c.Rule, DecidedBy: decidedBy, DecidedAt: decidedAt, CreatedAt: c.Now})
	if err != nil {
		return "", err
	}
	if c.Tier == "ask" {
		NotifyApprovers(db, session, id)
	}
	return "Q-" + strconv.FormatInt(id, 10), nil
}

// RunOwn は tb approval run Q-<n>: 承認された自分の依頼を、自分で 1 回だけ実行する(依頼した agent だけ。who は呼び手の名前)。
// 実行する前に 1 行を o.Out に出す。戻り値は子の終了コード。断りは *Refused。
func RunOwn(db *store.DB, o IO, qid, who string) (int, error) {
	r, ok, err := requests.Load(db.DB, requests.Num(qid))
	if err != nil {
		return 0, err
	}
	if !ok || r.Source != "cmd" || who != r.Requester {
		return 0, &Refused{Msg: qid + " を実行できるのは、依頼した agent だけです"}
	}
	switch r.Status {
	case "approved":
	case "pending":
		return 0, &Refused{Msg: r.QID() + " はまだ承認されていません"}
	case "running", "done", "failed":
		return 0, &Refused{Msg: r.QID() + " はもう実行しました(" + r.Status + "。ワンタイムのため 2 回目は実行しません。もう一度要るなら、もう一度依頼してください)"}
	default:
		return 0, &Refused{Msg: r.QID() + " は承認されていません(" + r.Status + ")"}
	}
	pl, err := r.Cmd()
	if err != nil {
		return 0, err
	}
	_, _ = o.Out.Write([]byte(r.QID() + " を実行します(" + r.DecidedBy.String + " が承認): tb " + strings.Join(pl.Args, " ") + "\n"))
	if f, ok := o.Out.(interface{ Flush() error }); ok {
		_ = f.Flush()
	}
	return requests.RunApproved(db, o, r, pl)
}

// Claimed は承認された子が依頼者として動くための中身。Requester は依頼者、Tier と Op は承認された判定と操作。
type Claimed struct {
	Requester, Tier, Op string
}

// Claim は tb approval approve が立てた子(承認したコマンドの機械的な実行)の確かめ。
// 鍵が合い、承認済みでまだ実行していないときだけ 1 回だけ実行中にする。args は子の引数(積んだコマンドと同じでないと断る)。断りは *Refused。
func Claim(db *sql.DB, qid, key string, args []string) (Claimed, error) {
	r, ok, err := requests.Load(db, requests.Num(qid))
	if err != nil || !ok || r.Source != "cmd" || r.Status != "approved" || key == "" {
		return Claimed{}, &Refused{Msg: "承認済みの依頼ではありません: " + qid}
	}
	var pl struct {
		Args []string `json:"args"`
	}
	_ = json.Unmarshal([]byte(r.Payload.String), &pl)
	if strings.Join(pl.Args, "\x00") != strings.Join(args, "\x00") {
		return Claimed{}, &Refused{Msg: "承認済みの依頼とコマンドが違います: " + qid}
	}
	claimed, err := requests.ClaimRun(db, r.ID, key)
	if err != nil {
		return Claimed{}, err
	}
	if !claimed {
		return Claimed{}, &Refused{Msg: "承認済みの依頼の鍵が合わないか、もう実行しました: " + qid}
	}
	return Claimed{Requester: r.Requester, Tier: r.Tier, Op: r.Op}, nil
}

// PaneOf は動いている agent の pane(herdr agent list。いなければ空、herdr を呼べなければ err)。
// 承認された子が依頼者として動くために、依頼者の pane を引く。
func PaneOf(name string) (string, error) {
	as, err := herdr.Agents()
	if err != nil {
		return "", err
	}
	pane := ""
	for _, a := range as {
		if a.Name == name {
			pane = a.PaneID
		}
	}
	return pane, nil
}
