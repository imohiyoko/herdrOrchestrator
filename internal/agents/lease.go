package agents

import (
	"database/sql"
	"fmt"
	"os"
	"strconv"
	"time"
)

// agent ごとの借用(ADR 0010 の 1・1a)。届け物・眠り・起こすの 3 つは、状態の確認から外への操作
// (送信、pane を閉じる、起動)が終わるまでを借用の中で行う。1 体につき持ち主は 1 つ。

const leaseTS = "2006-01-02T15:04:05.000Z"

// LeaseTTL は借用の期限(TB_AGENT_LEASE_SEC、既定 300 秒)。起こす(起動・MCP の接続・最初の指示)より長くする。
func LeaseTTL() time.Duration {
	if f, err := strconv.ParseFloat(os.Getenv("TB_AGENT_LEASE_SEC"), 64); err == nil && f > 0 {
		return time.Duration(f * float64(time.Second))
	}
	return 300 * time.Second
}

// LeaseWork は借用を持つ操作の ctx の期限: 借用の期限より短くする(期限を過ぎた持ち主が herdr を呼ぶ前に止まるように)。
// 借用の期限の 8 割(最低でも 1 秒短い)。
func LeaseWork(ttl time.Duration) time.Duration {
	w := ttl * 8 / 10
	if ttl-w < time.Second {
		w = ttl - time.Second
	}
	if w <= 0 {
		w = ttl / 2
	}
	return w
}

// NewHolder は借用の持ち主の名前(主体・プロセス・時刻で一意)。
func NewHolder(by string) string {
	return fmt.Sprintf("%s:%d:%d", by, os.Getpid(), time.Now().UnixNano())
}

// AcquireLease は name の借用を holder が取る。空いているか期限が切れているときだけ取れる(取れたら true)。
// purpose は何のための借用か(deliver / sleep / wake)。
func AcquireLease(db *sql.DB, session, name, holder, purpose string, ttl time.Duration) bool {
	now := time.Now().UTC()
	n, e := now.Format(leaseTS), now.Add(ttl).Format(leaseTS)
	res, err := db.Exec(`INSERT INTO main.agent_leases (herdr_session, name, holder, purpose, acquired_at, expires_at) VALUES (?1, ?2, ?3, ?4, ?5, ?6)
	  ON CONFLICT(herdr_session, name) DO UPDATE SET holder=excluded.holder, purpose=excluded.purpose,
	    acquired_at=excluded.acquired_at, expires_at=excluded.expires_at
	  WHERE agent_leases.expires_at <= ?5`, session, name, holder, purpose, n, e)
	if err != nil {
		return false
	}
	c, _ := res.RowsAffected()
	return c == 1
}

// ReleaseLease は holder が持っている name の借用を返す(ほかの持ち主に移っていれば何もしない)。
func ReleaseLease(db *sql.DB, session, name, holder string) {
	_, _ = db.Exec(`DELETE FROM main.agent_leases WHERE herdr_session=? AND name=? AND holder=?`, session, name, holder)
}

// LeaseHolder は name の借用の持ち主と目的(期限の切れていないものだけ。無ければ空)。
func LeaseHolder(db *sql.DB, session, name string) (holder, purpose string) {
	_ = db.QueryRow(`SELECT holder, purpose FROM main.agent_leases WHERE herdr_session=? AND name=? AND expires_at > ?`,
		session, name, time.Now().UTC().Format(leaseTS)).Scan(&holder, &purpose)
	return
}
