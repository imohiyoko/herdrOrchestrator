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
// 借用の期限の 8 割。ただし借用の期限より少なくとも 1 秒短くし(例: 2 秒なら 1 秒)、それができない(1 秒以下)なら半分。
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
// purpose は何のための借用か(deliver / sleep / wake)。DB に書けなければ err(ほかの持ち主がいるのとは分ける)。
func AcquireLease(db *sql.DB, session, name, holder, purpose string, ttl time.Duration) (bool, error) {
	now := time.Now().UTC()
	n, e := now.Format(leaseTS), now.Add(ttl).Format(leaseTS)
	res, err := db.Exec(`INSERT INTO main.agent_leases (herdr_session, name, holder, purpose, acquired_at, expires_at) VALUES (?1, ?2, ?3, ?4, ?5, ?6)
	  ON CONFLICT(herdr_session, name) DO UPDATE SET holder=excluded.holder, purpose=excluded.purpose,
	    acquired_at=excluded.acquired_at, expires_at=excluded.expires_at
	  WHERE agent_leases.expires_at <= ?5`, session, name, holder, purpose, n, e)
	if err != nil {
		return false, err
	}
	c, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return c == 1, nil
}

// LiveLeaseSQL は「name の借用がまだ切れていない」の SQL(agents の行の中で使う)。
const LiveLeaseSQL = `EXISTS (SELECT 1 FROM main.agent_leases l WHERE l.herdr_session=agents.herdr_session AND l.name=agents.name
    AND l.expires_at > strftime('%Y-%m-%dT%H:%M:%fZ','now'))`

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

// DeliverLeaseTTL は届け物の借用の期限(TB_AGENT_DELIVER_LEASE_SEC、既定 30 秒)。
// 届けた直後は、herdr の状態がまだ idle のことがあるので、そのあいだ眠らせない。
func DeliverLeaseTTL() time.Duration {
	if f, err := strconv.ParseFloat(os.Getenv("TB_AGENT_DELIVER_LEASE_SEC"), 64); err == nil && f > 0 {
		return time.Duration(f * float64(time.Second))
	}
	return 30 * time.Second
}

// AcquireDeliverLease は動いている name に届ける前の借用(purpose=deliver)。届け物どうしは分け合う:
// 空いている・期限が切れている・持ち主が届け物のときに取れる(期限は遠いほうに延ばす)。眠り・起こすが持っていれば false。
// 届け物の借用は返さない(期限まで眠りを止める)。
func AcquireDeliverLease(db *sql.DB, session, name, holder string, ttl time.Duration) (bool, error) {
	now := time.Now().UTC()
	n, e := now.Format(leaseTS), now.Add(ttl).Format(leaseTS)
	res, err := db.Exec(`INSERT INTO main.agent_leases (herdr_session, name, holder, purpose, acquired_at, expires_at) VALUES (?1, ?2, ?3, 'deliver', ?4, ?5)
	  ON CONFLICT(herdr_session, name) DO UPDATE SET holder=excluded.holder, purpose='deliver', acquired_at=excluded.acquired_at,
	    expires_at=MAX(excluded.expires_at, CASE WHEN agent_leases.purpose='deliver' THEN agent_leases.expires_at ELSE '' END)
	  WHERE agent_leases.expires_at <= ?4 OR agent_leases.purpose='deliver'`, session, name, holder, n, e)
	if err != nil {
		return false, err
	}
	c, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return c == 1, nil
}

// HandOverToDeliver は holder が持っている name の借用を、届け物の借用(期限 ttl)に替える。
// 起こし終えた直後に使う: 起こした側が返す前に、眠らせる操作が割り込まないように(届け物は分け合えるので送れる)。
// 替えられたか(holder がもう持っていない・書けないなら false)を返す。
func HandOverToDeliver(db *sql.DB, session, name, holder string, ttl time.Duration) bool {
	now := time.Now().UTC()
	res, err := db.Exec(`UPDATE main.agent_leases SET holder=?, purpose='deliver', acquired_at=?, expires_at=? WHERE herdr_session=? AND name=? AND holder=?`,
		NewHolder("deliver"), now.Format(leaseTS), now.Add(ttl).Format(leaseTS), session, name, holder)
	if err != nil {
		return false
	}
	n, err := res.RowsAffected()
	return err == nil && n == 1
}
