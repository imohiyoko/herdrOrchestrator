package proposal

import (
	"github.com/imohiyoko/herdrorchestrator/internal/approval"
	"github.com/imohiyoko/herdrorchestrator/internal/kernel/store"
)

// humanOK は、既定では人(と決まった agent)だけの操作 human:<op> を、who が policy で明示に許されているか(ops.tbl の既定は deny)。
func humanOK(db *store.DB, who, op, target string) bool {
	_, ok := approval.NewJudge(db.DB, db.Session).HumanOK(who, op, target)
	return ok
}
