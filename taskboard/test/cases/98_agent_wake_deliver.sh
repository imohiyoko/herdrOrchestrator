# shellcheck shell=bash
# --- 届け物で起こす(ADR 0010 の段 B): tb send・flush・nudge が眠っている宛先を起こして届ける。起こす速さの上限(同時数・間隔)。
# 届けたあとは眠らせない借用(deliver)。DB・設定はこのケースのものだけを使う
_saved_env=$(declare -p HERDR_PANE_ID TB_DB TB_POLICY_A TB_PROTECT TB_LIMITS TB_CONFIG TB_DELIVERY TB_ROUTES TB_SPAWN_RETRY_SEC TB_AGENT_CWD TB_PROMPT_VERIFY_SEC TB_LIMIT_WAKE_MIN_INTERVAL_SEC TB_NUDGE_IDLE_MIN FAKE_AGENTS FAKE_DYNAMIC FAKE_STATUS 2>/dev/null)
unset HERDR_PANE_ID FAKE_STATUS TB_ROUTES
export TB_DB=$TMP/wake.db TB_POLICY_A=$TMP/wake-policy.conf TB_PROTECT=$TMP/wake-protect.conf TB_LIMITS=$TMP/wake-lim.conf
export TB_CONFIG=$TMP/wake-projects.conf TB_DELIVERY=$TMP/wake-delivery.conf
export TB_SPAWN_RETRY_SEC=0 TB_AGENT_CWD=$TMP TB_PROMPT_VERIFY_SEC=0 FAKE_DYNAMIC=1 TB_LIMIT_WAKE_MIN_INTERVAL_SEC=0
printf '@default send:* * = allow\n' >"$TB_POLICY_A"; : >"$TB_PROTECT"; : >"$TB_LIMITS"; printf '*=wd-lead\n' >"$TB_CONFIG"; rm -f "$TB_DELIVERY"
wd_sql() { sqlite3 "$TB_DB" "$@"; }
wd_ag() { printf '{"pane_id":"%s","name":"%s","agent_status":"%s","agent_session":{"value":"%s"},"cwd":"%s"}' "$2" "$1" "${3:-idle}" "${4:-s-$1}" "$TMP"; }
wd_reset() { : >"$FAKE_LOG"; rm -f "$FAKE_LOG.closed" "$FAKE_LOG.started" "$FAKE_LOG.ready" "$FAKE_LOG.working"; }
wd_log() { : >"$FAKE_LOG"; }   # 閉じた pane(眠らせた agent)は一覧から消えたままにする
wd_st() { wd_sql "SELECT state FROM agents WHERE name='$1';"; }
wd_last() { wd_sql "SELECT op||' '||status||' '||requested_by FROM agent_ops ORDER BY id DESC LIMIT 1;"; }
wd_sleep() { wd_sql "DELETE FROM agent_leases;"; $TB agent sleep "$1" >/dev/null; }
export FAKE_AGENTS="[$(wd_ag wd-lead wL:p1),$(wd_ag wd-w1 wW:p1 idle s1),$(wd_ag wd-w2 wX:p1 idle s2)]"
wd_reset
$TB agents >/dev/null
wd_sql "UPDATE agents SET cwd='$TMP';"

# ---- tb send: 眠っている宛先を同じ会話で起こし、届け物を最初の指示として渡す
wd_sleep wd-w1; wd_log
out=$(HERDR_PANE_ID=wL:p1 TB_SPAWN_READY_SEC=100 $TB send wd-w1 --text 'hello sleeper' 2>&1; echo "rc=$?")
eq "send: a sleeping target is woken and the message delivered (rc 0)" "$(tail -1 <<<"$out") $(wd_st wd-w1)" "rc=0 running"
eq "send: woken with --resume of the same session" "$(grep -c '^start wd-w1 .*--resume s1' "$FAKE_LOG")" "1"
eq "send: the message is delivered once after waking (no extra header)" "$(grep -c $'^prompt wd-w1\t\[from: wd-lead / wL:p1 / - / task / O-1\] hello sleeper$' "$FAKE_LOG") $(grep -c '^prompt' "$FAKE_LOG")" "1 1"
eq "send: outbox row is sent" "$(wd_sql "SELECT status FROM outbox ORDER BY id DESC LIMIT 1;")" "sent"
eq "send: recorded as op=wake by system:wake" "$(wd_last)" "wake done system:wake"
eq "send: tells the sender it woke the target" "$(grep -c "宛先 'wd-w1' は眠っています。起こして届けます" <<<"$out")" "1"
eq "send: a deliver lease is left so it is not put back to sleep right away" "$(wd_sql "SELECT purpose FROM agent_leases WHERE name='wd-w1';")" "deliver"
eq "send: the lease after waking also covers the wait for input (TB_SPAWN_READY_SEC)" "$(wd_sql "SELECT (julianday(expires_at)-julianday('now'))*86400 > 100 FROM agent_leases WHERE name='wd-w1';")" "1"
# 動いている宛先への届け物は借用(deliver)を残す。そのあいだは眠らせない
out=$(HERDR_PANE_ID=wL:p1 $TB send wd-w1 --text 'again' 2>&1; echo "rc=$?")
eq "send: a running target gets the message as before" "$(tail -1 <<<"$out")" "rc=0"
eq "send: a deliver lease is held after delivering to a running agent" "$(wd_sql "SELECT purpose FROM agent_leases WHERE name='wd-w1';")" "deliver"
eq "sleep: refused while the deliver lease is live (→ 1)" "$(rc $TB agent sleep wd-w1) $(wd_st wd-w1)" "1 running"
eq "send: deliveries share the deliver lease" "$(HERDR_PANE_ID=wL:p1 rc $TB send wd-w1 --text 'third')" "0"
eq "send: the deliver lease covers both herdr calls of the send (2 × HERDR_CALL_TIMEOUT_SEC)" "$(HERDR_PANE_ID=wL:p1 HERDR_CALL_TIMEOUT_SEC=100 rc $TB send wd-w1 --text 'fourth') $(wd_sql "SELECT (julianday(expires_at)-julianday('now'))*86400 > 200 FROM agent_leases WHERE name='wd-w1';")" "0 1"

# ---- 起こせないとき(上限)は outbox に queued で残し、flush で起こして届ける
wd_sleep wd-w1; wd_log
printf 'max_running_agents = 2\n' >"$TB_LIMITS"   # wd-lead と wd-w2 が動いている
out=$(HERDR_PANE_ID=wL:p1 $TB send wd-w1 --text 'queued while full' 2>&1; echo "rc=$?")
eq "send: at the running limit → rc 10, still sleeping, nothing started" "$(tail -1 <<<"$out") $(wd_st wd-w1) $(grep -c '^start' "$FAKE_LOG")" "rc=10 sleeping 0"
eq "send: the message stays queued" "$(wd_sql "SELECT status FROM outbox ORDER BY id DESC LIMIT 1;")" "queued"
eq "send: the reason names the limit" "$(grep -c 'max_running_agents=2' <<<"$out")" "1"
: >"$TB_LIMITS"
eq "flush: wakes the target and delivers the queued message" "$(rc $TB flush) $(wd_st wd-w1) $(wd_sql "SELECT status FROM outbox ORDER BY id DESC LIMIT 1;") $(grep -c $'^prompt wd-w1\t.*queued while full' "$FAKE_LOG")" "0 running sent 1"

# ---- 起こしている途中(waking)の宛先には送らず、queued で残す
wd_sql "UPDATE agents SET state='waking' WHERE name='wd-w2';"; wd_reset
eq "send: a waking target → rc 10, queued, nothing sent" "$(HERDR_PANE_ID=wL:p1 rc $TB send wd-w2 --text 'wait') $(wd_sql "SELECT status FROM outbox ORDER BY id DESC LIMIT 1;") $(grep -c '^prompt' "$FAKE_LOG")" "10 queued 0"
wd_sql "UPDATE agents SET state='running' WHERE name='wd-w2'; UPDATE outbox SET status='denied' WHERE status='queued';"

# ---- 起こせない(会話に戻れない)なら新しい会話にせず stopped。届け物は queued のまま
wd_sleep wd-w1; wd_sql "UPDATE agents SET session_id=NULL WHERE name='wd-w1';"; wd_log
eq "send: cannot resume → rc 11, stopped, no start, queued" "$(HERDR_PANE_ID=wL:p1 rc $TB send wd-w1 --text 'x') $(wd_st wd-w1) $(grep -c '^start' "$FAKE_LOG") $(wd_sql "SELECT status FROM outbox ORDER BY id DESC LIMIT 1;")" "11 stopped 0 queued"
eq "flush: a stopped target is not woken" "$(rc $TB flush 2>/dev/null) $(grep -c '^start' "$FAKE_LOG")" "0 0"
wd_sql "UPDATE outbox SET status='denied' WHERE status='queued';"
# stopped(人や判定役が止めた)には今までどおり送れない
eq "send: a stopped target is refused as before (not woken)" "$(HERDR_PANE_ID=wL:p1 rc $TB send wd-w1 --text 'x' 2>/dev/null) $(grep -c '^start' "$FAKE_LOG")" "1 0"

# ---- 起こす速さの上限: 同時に起こしている途中の数(wake_max_concurrent)と間隔(wake_min_interval_sec)
wd_sql "UPDATE agents SET state='running', session_id='s1', pane_id=NULL WHERE name='wd-w1';"
export FAKE_AGENTS="[$(wd_ag wd-lead wL:p1),$(wd_ag wd-w1 wW:p1 idle s1),$(wd_ag wd-w2 wX:p1 idle s2)]"; wd_reset; $TB agents >/dev/null
wd_sleep wd-w1; wd_sleep wd-w2; wd_log
wd_sql "UPDATE agents SET state='waking' WHERE name='wd-w2';
  INSERT INTO agent_leases (herdr_session, name, holder, purpose, acquired_at, expires_at) VALUES ('default','wd-w2','w:1:1','wake','t', strftime('%Y-%m-%dT%H:%M:%fZ','now','+60 seconds'));"
printf 'wake_max_concurrent = 1\n' >"$TB_LIMITS"
out=$($TB agent wake wd-w1 2>&1; echo "rc=$?")
eq "wake: another agent is waking and wake_max_concurrent=1 → 4" "$(tail -1 <<<"$out") $(wd_st wd-w1) $(grep -c 'wake_max_concurrent=1' <<<"$out")" "rc=4 sleeping 1"
wd_sql "UPDATE agents SET state='sleeping' WHERE name='wd-w2'; DELETE FROM agent_leases;"
: >"$TB_LIMITS"
eq "wake: the first wake starts (interval 0)" "$(rc $TB agent wake wd-w1) $(wd_st wd-w1)" "0 running"
out=$(TB_LIMIT_WAKE_MIN_INTERVAL_SEC=300 $TB agent wake wd-w2 2>&1; echo "rc=$?")
eq "wake: a second wake within wake_min_interval_sec → 4, still sleeping" "$(tail -1 <<<"$out") $(wd_st wd-w2) $(grep -c 'wake_min_interval_sec=300' <<<"$out")" "rc=4 sleeping 1"
eq "wake: the interval is measured from the last wake start" "$(wd_sql "SELECT wake_started_at IS NOT NULL FROM agents WHERE name='wd-w1';")" "1"
eq "wake: after the interval it wakes" "$(TB_LIMIT_WAKE_MIN_INTERVAL_SEC=0 rc $TB agent wake wd-w2) $(wd_st wd-w2)" "0 running"
eq "wake: right after waking it is not put back to sleep (deliver lease)" "$(rc $TB agent sleep wd-w2) $(wd_st wd-w2)" "1 running"
eq "limits: wake keys and defaults" "$(env -u TB_LIMIT_WAKE_MIN_INTERVAL_SEC $TB limits get wake_max_concurrent) $(env -u TB_LIMIT_WAKE_MIN_INTERVAL_SEC $TB limits get wake_min_interval_sec)" "2 5"

# ---- nudge: 眠っている担当にも催促し、届ける直前に起こす
wd_sql "DELETE FROM agent_leases;"
$TB add -p wd -t 'nudge me' >/dev/null
tid=$(wd_sql "SELECT id FROM tasks ORDER BY rowid DESC LIMIT 1;")
wd_sql "UPDATE tasks SET status='in_progress', owner_agent='wd-w2' WHERE id='$tid';
  INSERT OR REPLACE INTO agent_activity (session_id, pane_id, last_stop_at, updated_at, herdr_session) VALUES ('s2','wX:p1', strftime('%Y-%m-%dT%H:%M:%SZ','now','-60 minutes'), 't', 'default');"
wd_sleep wd-w2; wd_log
out=$(TB_NUDGE_IDLE_MIN=15 $TB nudge 2>&1)
eq "nudge: a sleeping owner is nudged (woken)" "$(grep -c "^wd-w2"$'\t'"$tid"$'\t'"sent" <<<"$out") $(wd_st wd-w2) $(grep -c $'^prompt wd-w2\t' "$FAKE_LOG")" "1 running 1"
# 上限で起こせない催促は取り下げる(後から古い催促を届けない)
wd_sql "DELETE FROM agent_leases; DELETE FROM outbox WHERE from_pane='nudge';"
wd_sleep wd-w2; wd_log
printf 'max_running_agents = 1\n' >"$TB_LIMITS"
out=$(TB_NUDGE_IDLE_MIN=15 $TB nudge 2>&1)
eq "nudge: cannot wake (limit) → withdrawn (denied), still sleeping" "$(grep -c "^wd-w2"$'\t'".*届かず取り下げ(rc 10)" <<<"$out") $(wd_st wd-w2) $(wd_sql "SELECT status FROM outbox WHERE from_pane='nudge' ORDER BY id DESC LIMIT 1;")" "1 sleeping denied"
: >"$TB_LIMITS"

unset HERDR_PANE_ID TB_DB TB_POLICY_A TB_PROTECT TB_LIMITS TB_CONFIG TB_DELIVERY TB_SPAWN_RETRY_SEC TB_AGENT_CWD TB_PROMPT_VERIFY_SEC TB_LIMIT_WAKE_MIN_INTERVAL_SEC TB_NUDGE_IDLE_MIN FAKE_AGENTS FAKE_DYNAMIC FAKE_STATUS
eval "$_saved_env"
