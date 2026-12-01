# shellcheck shell=bash
# --- tb agent sleep / wake(ADR 0010 の段 A): 眠らせる(会話を残して pane を閉じる)・同じ会話で起こす・借用・枠・権限・orphan
# DB・設定はこのケースのものだけを使う
_saved_env=$(declare -p HERDR_PANE_ID TB_DB TB_POLICY_A TB_PROTECT TB_LIMITS TB_SPAWN_RETRY_SEC TB_AGENT_CWD TB_LIMIT_WAKE_MIN_INTERVAL_SEC TB_AGENT_DELIVER_LEASE_SEC FAKE_AGENTS FAKE_DYNAMIC FAKE_STATUS 2>/dev/null)
unset HERDR_PANE_ID FAKE_STATUS
export TB_DB=$TMP/sleep.db TB_POLICY_A=$TMP/sleep-policy.conf TB_PROTECT=$TMP/sleep-protect.conf TB_LIMITS=$TMP/sleep-lim.conf
export TB_SPAWN_RETRY_SEC=0 TB_AGENT_CWD=$TMP FAKE_DYNAMIC=1
export TB_LIMIT_WAKE_MIN_INTERVAL_SEC=0   # 起こす間隔は 98_agent_wake_deliver で見る
export TB_AGENT_DELIVER_LEASE_SEC=0.001   # 起きた直後の届け物の借用(眠らせない間)も 98_agent_wake_deliver で見る
: >"$TB_POLICY_A"; : >"$TB_PROTECT"; : >"$TB_LIMITS"
sl_sql() { sqlite3 "$TB_DB" "$@"; }
sl_ag() { printf '{"pane_id":"%s","name":"%s","agent_status":"%s","agent_session":{"value":"%s"},"cwd":"%s"}' "$2" "$1" "${3:-idle}" "${4:-s-$1}" "$TMP"; }
sl_reset() { : >"$FAKE_LOG"; rm -f "$FAKE_LOG.closed" "$FAKE_LOG.started" "$FAKE_LOG.ready" "$FAKE_LOG.working"; }
sl_row() { sl_sql "SELECT state||' '||COALESCE(pane_id,'-')||' '||COALESCE(session_id,'-') FROM agents WHERE name='$1';"; }
sl_last() { sl_sql "SELECT op||' '||status||' '||requested_by FROM agent_ops ORDER BY id DESC LIMIT 1;"; }
SL_LEAD=$(sl_ag sl-lead wL:p1); SL_KID=$(sl_ag sl-kid wK:p1); SL_W=$(sl_ag sl-w1 wW:p1 idle s1)
export FAKE_AGENTS="[$SL_LEAD,$SL_KID,$SL_W]"
sl_reset
$TB agents >/dev/null
sl_sql "UPDATE agents SET cwd='$TMP';"
sl_sql "INSERT INTO agent_parents (herdr_session, child, parent, added_at) VALUES ('default','sl-kid','sl-lead','t');"

# ---- 人が眠らせる: pane を閉じ、台帳は sleeping(pane は持ち越さない。session は残す)
out=$($TB agent sleep sl-w1 2>&1; echo "rc=$?")
eq "sleep: human run succeeds" "$(tail -1 <<<"$out") $(grep -c '^sl-w1 sleeping (session s1' <<<"$out")" "rc=0 1"
eq "sleep: pane closed once" "$(grep -c '^pane-close wW:p1$' "$FAKE_LOG")" "1"
eq "sleep: ledger is sleeping, pane cleared, session kept" "$(sl_row sl-w1)" "sleeping - s1"
eq "sleep: recorded as op=sleep" "$(sl_last)" "sleep done human"
eq "sleep: the lease is returned" "$(sl_sql "SELECT COUNT(*) FROM agent_leases;")" "0"
eq "sleep: a sync does not turn sleeping into stopped" "$($TB agents >/dev/null; sl_row sl-w1)" "sleeping - s1"
eq "sleep: tb agents still lists the sleeping agent" "$($TB agents --json | jq -r 'select(.name=="sl-w1") | .state')" "sleeping"
eq "sleep: again → 1 (already sleeping)" "$(rc $TB agent sleep sl-w1)" "1"
eq "sleep: usage → 2" "$(rc $TB agent sleep) $(rc $TB agent sleep sl-w1 extra)" "2 2"

# ---- 起こす: 同じ session を --resume で起動し、--prompt を最初の指示として渡す
sl_reset; export FAKE_AGENTS="[$SL_LEAD,$SL_KID]"
sl_sql "UPDATE agents SET killable='yes', killable_reason='手が空いた', killable_by='human', killable_at='2026-01-01T00:00:00Z', killable_session='s1' WHERE name='sl-w1';"
out=$($TB agent wake sl-w1 --prompt '続きをどうぞ' 2>&1; echo "rc=$?")
eq "wake: human run succeeds" "$(tail -1 <<<"$out") $(grep -c '^sl-w1 woke (resume s1' <<<"$out")" "rc=0 1"
eq "wake: resumed with the same session" "$(grep -c '^start sl-w1 --kind claude --pane wA:p1 -- --resume s1$' "$FAKE_LOG")" "1"
eq "wake: the prompt is sent once" "$(grep -c '^prompt sl-w1.*続きをどうぞ' "$FAKE_LOG")" "1"
eq "wake: ledger running with the new pane, counted" "$(sl_row sl-w1) $(sl_sql "SELECT wake_count FROM agents WHERE name='sl-w1';")" "running wA:p1 s1 1"
eq "wake: recorded as op=wake" "$(sl_last)" "wake done human"
eq "wake: the killable verdict is kept (same life, not re-judged)" "$(sl_sql "SELECT killable||' '||killable_reason||' '||killable_by||' '||killable_at||' '||killable_session FROM agents WHERE name='sl-w1';")" "yes 手が空いた human 2026-01-01T00:00:00Z s1"
eq "wake: a running agent → 1 (only sleeping ones)" "$(rc $TB agent wake sl-w1)" "1"
# 起こしたあと running にする書き込みが失敗しても: 成功を返さず、判定(killable)は失われず、次の同期で running になる
export FAKE_AGENTS="[$SL_LEAD,$SL_KID,$(sl_ag sl-w1 wA:p1 idle s1)]"; $TB agent sleep sl-w1 >/dev/null; sl_reset; export FAKE_AGENTS="[$SL_LEAD,$SL_KID]"
sl_sql "CREATE TRIGGER sl_block AFTER UPDATE OF state ON agents WHEN OLD.state='waking' AND NEW.state='running' BEGIN SELECT RAISE(ABORT,'blocked'); END;"
eq "wake: the final ledger write fails → 1, still waking, killable kept" "$(rc $TB agent wake sl-w1) $(sl_sql "SELECT state||' '||killable||' '||killable_reason FROM agents WHERE name='sl-w1';")" "1 waking yes 手が空いた"
sl_sql "DROP TRIGGER sl_block;"
eq "wake: the next sync marks it running (the pane is up)" "$($TB agents >/dev/null; sl_sql "SELECT state||' '||killable FROM agents WHERE name='sl-w1';")" "running yes"

# ---- 眠らせない条件
export FAKE_AGENTS="[$SL_LEAD,$SL_KID,$(sl_ag sl-w1 wA:p1 working s1)]"; sl_reset
eq "sleep: working → 1, nothing closed" "$(rc $TB agent sleep sl-w1) $(grep -c '^pane-close' "$FAKE_LOG")" "1 0"
export FAKE_AGENTS="[$SL_LEAD,$SL_KID,$(printf '{"pane_id":"wA:p1","name":"sl-w1","agent_status":"idle","cwd":"%s"}' "$TMP")]"
sl_sql "UPDATE agents SET session_id=NULL WHERE name='sl-w1';"
eq "sleep: no session id → 1, nothing closed" "$(rc $TB agent sleep sl-w1) $(grep -c '^pane-close' "$FAKE_LOG")" "1 0"
export FAKE_AGENTS="[$SL_LEAD,$SL_KID,$(sl_ag sl-w1 wA:p1 idle s2)]"
eq "sleep: the session is taken from herdr (not the stale ledger)" "$(rc $TB agent sleep sl-w1) $(sl_row sl-w1)" "0 sleeping - s2"
eq "sleep: a name that is not running → 1" "$(rc $TB agent sleep nobody)" "1"
eq "sleep: bad name → 2" "$(rc $TB agent sleep 'Bad Name')" "2"

# ---- protect は眠りを止めない(止めるのとは違う)
printf 'sl-lead = 受け口\n' >"$TB_PROTECT"; sl_reset
eq "sleep: a protected agent can sleep" "$(rc $TB agent sleep sl-lead) $(sl_row sl-lead)" "0 sleeping - s-sl-lead"
: >"$TB_PROTECT"

# ---- 眠っている親は居るものとして数える(子は orphan にならない)。止まった親なら orphan
export FAKE_AGENTS="[$SL_KID]"
eq "shed: a sleeping parent keeps the child from being an orphan" "$($TB agent-shed | grep -c 'orphan.*sl-kid')" "0"
sl_sql "UPDATE agents SET state='waking' WHERE name='sl-lead';
  INSERT INTO agent_leases (herdr_session, name, holder, purpose, acquired_at, expires_at) VALUES ('default','sl-lead','w:1:1','wake','t', strftime('%Y-%m-%dT%H:%M:%fZ','now','+60 seconds'));"
eq "shed: a waking parent also counts" "$($TB agent-shed | grep -c 'orphan.*sl-kid')" "0"
sl_sql "DELETE FROM agent_leases; UPDATE agents SET state='stopped' WHERE name='sl-lead';"
eq "shed: a stopped parent → orphan" "$($TB agent-shed | grep -c '^orphan *sl-kid')" "1"

# ---- 起こしている途中(waking)は、借用が生きているあいだ herdr に現れても同期で running にしない
sl_sql "UPDATE agents SET state='waking' WHERE name='sl-lead';
  INSERT INTO agent_leases (herdr_session, name, holder, purpose, acquired_at, expires_at) VALUES ('default','sl-lead','w:1:1','wake','t', strftime('%Y-%m-%dT%H:%M:%fZ','now','+60 seconds'));"
sl_reset; export FAKE_AGENTS="[$SL_LEAD,$SL_KID]"
eq "sync: waking (live lease) stays waking while it shows up in herdr" "$($TB agents >/dev/null; sl_sql "SELECT state FROM agents WHERE name='sl-lead';")" "waking"
# 起こす側が落ちて借用が切れた waking は、同期が片付ける(一覧にいれば running、いなければ stopped)
sl_sql "UPDATE agent_leases SET expires_at=strftime('%Y-%m-%dT%H:%M:%fZ','now','-1 seconds');"
eq "sync: a waking row whose lease expired and is listed → running" "$($TB agents >/dev/null; sl_sql "SELECT state FROM agents WHERE name='sl-lead';")" "running"
sl_sql "UPDATE agents SET state='waking' WHERE name='sl-lead';"; export FAKE_AGENTS="[$SL_KID]"
eq "sync: a waking row whose lease expired and is not listed → stopped" "$($TB agents >/dev/null; sl_sql "SELECT state FROM agents WHERE name='sl-lead';")" "stopped"
sl_sql "DELETE FROM agent_leases; UPDATE agents SET state='sleeping', pane_id=NULL WHERE name='sl-lead';"

# ---- 起こさない・起こせない
export FAKE_AGENTS="[$SL_KID]"; sl_reset
sl_sql "UPDATE agents SET state='stopped' WHERE name='sl-kid';"
eq "wake: a stopped agent is not woken (→ 1, points to revive)" "$($TB agent wake sl-kid 2>&1 | grep -c 'tb agent revive sl-kid'); $(rc $TB agent wake sl-kid) $(grep -c '^start' "$FAKE_LOG")" "1; 1 0"
sl_sql "UPDATE agents SET state='running' WHERE name='sl-kid';"
# 上限: running と waking を数える。上限なら眠ったまま(4)
printf 'max_running_agents = 1\n' >"$TB_LIMITS"
eq "wake: at max_running_agents → 4, still sleeping, nothing started" "$(rc $TB agent wake sl-lead) $(sl_sql "SELECT state FROM agents WHERE name='sl-lead';") $(grep -c '^start' "$FAKE_LOG")" "4 sleeping 0"
: >"$TB_LIMITS"
# 起こす側が落ちて waking のまま残った agent が実は動いている(一覧に居る)なら、枠に数えてから確保する
sl_sql "UPDATE agents SET state='waking' WHERE name='sl-kid';"
printf 'max_running_agents = 1\n' >"$TB_LIMITS"   # 動いているのは sl-kid だけ(台帳では waking)
eq "wake: a stale waking agent that is running counts toward the limit (→ 4)" "$(rc $TB agent wake sl-lead) $(sl_sql "SELECT state FROM agents WHERE name='sl-kid';") $(sl_sql "SELECT state FROM agents WHERE name='sl-lead';") $(grep -c '^start' "$FAKE_LOG")" "4 running sleeping 0"
# 借用の生きている waking(ほかの起こしの途中)も数える
sl_sql "UPDATE agents SET state='waking' WHERE name='sl-kid';
  INSERT INTO agent_leases (herdr_session, name, holder, purpose, acquired_at, expires_at) VALUES ('default','sl-kid','w:1:1','wake','t', strftime('%Y-%m-%dT%H:%M:%fZ','now','+60 seconds'));"
eq "wake: a waking agent (live lease) counts toward the limit (→ 4)" "$(rc $TB agent wake sl-lead) $(sl_sql "SELECT state FROM agents WHERE name='sl-lead';") $(grep -c '^start' "$FAKE_LOG")" "4 sleeping 0"
sl_sql "DELETE FROM agent_leases; UPDATE agents SET state='running' WHERE name='sl-kid';"
: >"$TB_LIMITS"
# 借用: ほかの操作が持っている間は起こさない。期限が切れていれば取れる
sl_sql "INSERT INTO agent_leases (herdr_session, name, holder, purpose, acquired_at, expires_at) VALUES ('default','sl-lead','other:1:1','deliver','t', strftime('%Y-%m-%dT%H:%M:%fZ','now','+60 seconds'));"
eq "wake: a lease held by another → 1, still sleeping" "$($TB agent wake sl-lead 2>&1 | grep -c 'ほかの操作の途中です(deliver'); $(rc $TB agent wake sl-lead) $(sl_sql "SELECT state FROM agents WHERE name='sl-lead';")" "1; 1 sleeping"
sl_sql "UPDATE agent_leases SET expires_at=strftime('%Y-%m-%dT%H:%M:%fZ','now','-1 seconds');"
eq "wake: an expired lease is taken over" "$(rc $TB agent wake sl-lead) $(sl_sql "SELECT state FROM agents WHERE name='sl-lead';") $(sl_sql "SELECT COUNT(*) FROM agent_leases WHERE purpose!='deliver';")" "0 running 0"
# 会話に戻れないなら新しい会話にせず stopped
export FAKE_AGENTS="[$SL_KID,$(sl_ag sl-lead wA:p1)]"; sl_reset
$TB agent sleep sl-lead >/dev/null
sl_sql "UPDATE agents SET session_id=NULL WHERE name='sl-lead';"; sl_reset
eq "wake: no session → 1, stopped, never a fresh conversation" "$(rc $TB agent wake sl-lead) $(sl_sql "SELECT state FROM agents WHERE name='sl-lead';") $(grep -c '^start' "$FAKE_LOG")" "1 stopped 0"
sl_sql "UPDATE agents SET state='sleeping', session_id='s-sl-lead', cwd='/no/such/dir' WHERE name='sl-lead';"
eq "wake: cwd missing → 1, stopped" "$(rc $TB agent wake sl-lead) $(sl_sql "SELECT state FROM agents WHERE name='sl-lead';") $(grep -c '^start' "$FAKE_LOG")" "1 stopped 0"
sl_sql "UPDATE agents SET state='sleeping', cwd='$TMP' WHERE name='sl-lead';"; export FAKE_AGENTS="[$SL_KID]"
eq "wake: start fails → stopped, recorded as failed" "$(FAKE_START_RC=1 rc $TB agent wake sl-lead) $(sl_sql "SELECT state FROM agents WHERE name='sl-lead';") $(sl_last)" "11 stopped wake failed human"

# ---- agent からは policy の agent:sleep / agent:wake が allow のときだけ(既定は deny。承認待ちには積まない)
sl_reset; export FAKE_AGENTS="[$SL_KID,$(sl_ag sl-w1 wW:p1 idle s1)]"; $TB agents >/dev/null
sl_sql "UPDATE agents SET state='running', session_id='s1' WHERE name='sl-w1';"
eq "sleep: from an agent pane without policy → 4, rejected row" "$(HERDR_PANE_ID=wK:p1 rc $TB agent sleep sl-w1) $(sl_last) $(grep -c '^pane-close' "$FAKE_LOG")" "4 sleep rejected sl-kid 0"
printf '@default agent:sleep sl-w1 = ask\n' >"$TB_POLICY_A"
eq "sleep: ask is not queued for approval (→ 4)" "$(HERDR_PANE_ID=wK:p1 rc $TB agent sleep sl-w1) $(sl_sql "SELECT COUNT(*) FROM agent_ops WHERE status='pending';")" "4 0"
printf '@default agent:sleep sl-w1 = allow\n' >"$TB_POLICY_A"
eq "sleep: self → 1 even when allowed" "$(HERDR_PANE_ID=wW:p1 rc $TB agent sleep sl-w1) $(grep -c '^pane-close' "$FAKE_LOG")" "1 0"
eq "sleep: an agent allowed by policy" "$(HERDR_PANE_ID=wK:p1 rc $TB agent sleep sl-w1) $(sl_last)" "0 sleep done sl-kid"
eq "wake: from an agent pane without policy → 4" "$(HERDR_PANE_ID=wK:p1 rc $TB agent wake sl-w1) $(sl_sql "SELECT state FROM agents WHERE name='sl-w1';")" "4 sleeping"
: >"$TB_POLICY_A"

unset HERDR_PANE_ID TB_DB TB_POLICY_A TB_PROTECT TB_LIMITS TB_SPAWN_RETRY_SEC TB_AGENT_CWD TB_LIMIT_WAKE_MIN_INTERVAL_SEC TB_AGENT_DELIVER_LEASE_SEC FAKE_AGENTS FAKE_DYNAMIC FAKE_STATUS
eval "$_saved_env"
