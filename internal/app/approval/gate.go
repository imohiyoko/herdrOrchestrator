package approval

// tb の入口の門(ADR 0006 / 0007 の perms.Gate)を入口から使う口(ADR 0008)。
// 門の中身は internal/kernel/perms。ask で止めたコマンドを積む・allow / deny を残すのは tb の入口が渡す関数(InsertCmd を呼ぶ)。

import (
	"database/sql"

	"github.com/imohiyoko/herdrorchestrator/internal/kernel/perms"
	util "github.com/imohiyoko/herdrorchestrator/internal/kernel/util"
)

// OpenDB は門が設定 policy を読むときだけ開く DB(開いた DB・セッション・閉じる関数)。
type OpenDB = func() (*sql.DB, string, func(), error)

// Denied は門の断り(Code は tb の終了コード。1 か 20)。
type Denied = perms.Denied

// InstallGate は門が使う関数を入れる(tb の入口が起動のたびに呼ぶ)。
// queue は ask で止めたコマンドを積んで Q-<n> を返し、record は agent の呼び出しの allow / deny を残す。
func InstallGate(open OpenDB, queue func(op, target, rule, what string) (string, error), record func(tier, op, target, rule, what string) string) {
	perms.OpenDB = open
	perms.Queue = queue
	perms.Record = record
}

// Gate は tb の引数 args の入口の門(断りは *Denied)。
func Gate(args []string, open OpenDB) error { return perms.Gate(args, open) }

// RequireHuman はコマンドの中の人だけの確かめ(断りは *Denied)。
func RequireHuman(what string, open OpenDB) error { return perms.RequireHuman(what, open) }

// RequirePolicyWrite は設定 policy を old から new に変える前の確かめ(変わる行ごとに policy:<操作> を見る。断りは *Denied)。
func RequirePolicyWrite(old, new, what string, open OpenDB) error {
	return perms.RequirePolicyWrite(old, new, what, open)
}

// RunApprovedAs は承認された子として動く印(ask は通す。denyOp が空でなければ、人が例外として承認した deny の操作だけ通す)。
func RunApprovedAs(denyOp string) {
	perms.Approved = true
	if denyOp != "" {
		perms.ApprovedDeny = denyOp
	}
}

// HumanPane は呼び手が人の端末か(pane の外で、scheduler などでもない)。
func HumanPane() bool { return perms.HumanPane() }

// ValidatePolicy は設定 policy の本文の誤り(無ければ空)。
func ValidatePolicy(body string) string { return perms.ValidatePolicy(body) }

// SplitAct は「<操作>:<対象>」を操作と対象に分ける。
func SplitAct(a string) (op, target string) { return perms.SplitAct(a) }

// OpsOf はパターンに当たるコマンドの中の操作。OpsAllowDefaults は既定が allow の操作。
func OpsOf(op string) []string   { return perms.OpsOf(op) }
func OpsAllowDefaults() []string { return perms.OpsAllowDefaults() }

// Glob は policy の操作のパターンの照合(* と ?)。
func Glob(pattern, s string) bool { return util.Glob(pattern, s) }

// ConvertLegacy は policy の本文の前の主体の行を @default / @agent:<名前> に変える(ADR 0011)。
func ConvertLegacy(body string) (string, int) { return perms.ConvertLegacy(body) }
