package agents

import (
	"database/sql"

	"github.com/imohiyoko/herdrorchestrator/internal/teams"
)

// チーム(ADR 0004 の段 3)の、agent の側から見た引き方。決まり方は agent の個別の値 > チームの値 > 全体の設定。

// TeamOf は agent のチームの設定(台帳の team > members に当たる最初のチーム)。チームに入っていない・設定が無ければ ok=false。
// members の @役割 は役割で比べる(役割を決める filesFor の中では使わない。役割を決めるのに役割を使うと輪になる)。
func (r *Roles) TeamOf(name string) (teams.Team, bool) {
	n, _ := teams.Of(r.DB, r.Session, name, r.Match)
	if n == "" {
		return teams.Team{}, false
	}
	return teams.Load(r.DB, r.Session, n)
}

// TeamOf は Roles を作らずに agent のチームの設定を引く。
func TeamOf(db *sql.DB, session, name string) (teams.Team, bool) {
	return NewRoles(db, session).TeamOf(name)
}

// teamForRoles は役割を決めるときのチーム: 台帳の team か、members の名前の glob(@役割 は見ない)。
func (r *Roles) teamForRoles(name string) (teams.Team, bool) {
	n, _ := teams.Of(r.DB, r.Session, name, nil)
	if n == "" {
		return teams.Team{}, false
	}
	return teams.Load(r.DB, r.Session, n)
}

// teamRoles はチームの roles で、対応表(map)から決まった役割を置き換える。
// - なら役割を渡さない。置き換え先の定義が無ければ、その役割は渡さない(元の役割にも戻さない)。
func (r *Roles) teamRoles(t teams.Team, found []string) []string {
	if t.RolesNone {
		return nil
	}
	var out []string
	for _, x := range found {
		if to, ok := t.Role(x); ok {
			if to == "-" || !r.Exists(to) {
				continue
			}
			x = to
		}
		dup := false
		for _, y := range out {
			dup = dup || y == x
		}
		if !dup {
			out = append(out, x)
		}
	}
	return out
}
