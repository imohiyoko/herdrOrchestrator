# shellcheck shell=bash
# --- tb agent sleep --idle(ADR 0010 の段 C): 使われていない待機中の agent を眠らせる。sleep_after(既定 0 = 誰も眠らせない)、
#     always-on(agent ごとに眠らせない)、担当のチケット・承認待ち・動いている子があれば眠らせない
_saved_env=$(declare -p HERDR_PANE_ID TB_DB TB_POLICY_A TB_PROTECT TB_ALWAYS_ON TB_LIMITS TB_LIMIT_SLEEP_AFTER TB_SPAWN_RETRY_SEC TB_AGENT_CWD FAKE_AGENTS FAKE_DYNAMIC FAKE_STATUS 2>/dev/null)
unset HERDR_PANE_ID FAKE_STATUS TB_LIMIT_SLEEP_AFTER
export TB_DB=$TMP/sleepidle.db TB_POLICY_A=$TMP/si-policy.conf TB_PROTECT=$TMP/si-protect.conf TB_ALWAYS_ON=$TMP/si-always-on.conf TB_LIMITS=$TMP/si-lim.conf
export TB_SPAWN_RETRY_SEC=0 TB_AGENT_CWD=$TMP FAKE_DYNAMIC=1
: >"$TB_POLICY_A"; : >"$TB_PROTECT"; : >"$TB_LIMITS"
printf 'si-on = 受け口\n' >"$TB_ALWAYS_ON"
si_sql() { sqlite3 "$TB_DB" "$@"; }
si_ag() { printf '{"pane_id":"%s","name":"%s","agent_status":"%s","agent_session":{"value":"s-%s"},"cwd":"%s"}' "$2" "$1" "${3:-idle}" "$1" "$TMP"; }
si_reset() { : >"$FAKE_LOG"; rm -f "$FAKE_LOG.closed" "$FAKE_LOG.started" "$FAKE_LOG.ready" "$FAKE_LOG.working"; }
si_st() { si_sql "SELECT state FROM agents WHERE name='$1';"; }
export FAKE_AGENTS="[$(si_ag si-old w1:p1),$(si_ag si-new w2:p1),$(si_ag si-busy w3:p1 working),$(si_ag si-tk w4:p1),$(si_ag si-on w5:p1),$(si_ag si-par w6:p1),$(si_ag si-kid w7:p1 working),$(si_ag si-req w8:p1)]"
si_reset
$TB agents >/dev/null
# 全員ずっと前に作られた。si-new だけ最近プロンプトがあった
si_sql "UPDATE agents SET cwd='$TMP', created_at='2026-01-01T00:00:00Z';"
si_sql "INSERT INTO agent_activity (session_id, herdr_session, last_prompt_at, updated_at) VALUES ('s-si-new','default',strftime('%Y-%m-%dT%H:%M:%fZ','now','-5 minutes'),'t'), ('s-si-old','default','2026-01-01T00:00:00.000Z','t');"
si_sql "INSERT INTO tasks (id, project, title, status, owner_agent, created_at, updated_at, herdr_session) VALUES ('T-si-001','si','担当中','in_progress','si-tk','t','t','default');"
si_sql "INSERT INTO agent_parents (herdr_session, child, parent, added_at) VALUES ('default','si-kid','si-par','t');"
si_sql "INSERT INTO requests (herdr_session, source, requester, op, created_at) VALUES ('default','cmd','si-req','cmd:ticket:cancel','t');"

# ---- 既定(sleep_after=0)は誰も眠らせない
out=$($TB agent sleep --idle --apply 2>&1; echo "rc=$?")
eq "idle: sleep_after=0 → nothing, rc 0" "$(tail -1 <<<"$out") $(grep -c '^sleep_after=0 のため誰も眠らせません' <<<"$out") $(grep -c '^pane-close' "$FAKE_LOG")" "rc=0 1 0"
eq "limits: sleep_after default and bounds" "$($TB limits get sleep_after) $(rc $TB limits set sleep_after 10081) $(rc $TB limits set sleep_after x)" "0 2 2"

# ---- --dry-run(既定): 候補を出すだけで閉じない
export TB_LIMIT_SLEEP_AFTER=60
out=$($TB agent sleep --idle 2>&1; echo "rc=$?")
eq "idle: dry-run lists the candidate only" "$(tail -1 <<<"$out") $(grep -c '^would-sleep si-old: 最後のやりとりから' <<<"$out") $(grep -c '^would-sleep' <<<"$out") $(grep -c '^pane-close' "$FAKE_LOG")" "rc=0 1 1 0"
eq "idle: recent activity is kept" "$(grep -c '^keep si-new: 最後のやりとりから 5 分(sleep_after=60)' <<<"$out")" "1"
eq "idle: a working agent is kept" "$(grep -c '^keep si-busy: working のため' <<<"$out")" "1"
eq "idle: an agent with an active ticket is kept" "$(grep -c '^keep si-tk: 担当のチケットがある(T-si-001)' <<<"$out")" "1"
eq "idle: a parent with a running child is kept" "$(grep -c '^keep si-par: 子が動いている(si-kid)' <<<"$out")" "1"
eq "idle: an agent with a pending request is kept" "$(grep -c '^keep si-req: 承認待ちの依頼がある(1 件)' <<<"$out")" "1"
eq "idle: usage → 2" "$(rc $TB agent sleep --idle --bogus)" "2"

# ---- always-on は agent ごとに眠らせない(既定は空。人が tb agent sleep で眠らせるのは止めない)
eq "idle: always-on keeps the agent" "$(grep -c '^keep si-on: always-on(受け口)' <<<"$out")" "1"
printf 'role:never\n' >"$TB_ALWAYS_ON"
eq "idle: role:<glob> that does not match → candidate" "$($TB agent sleep --idle | grep -c '^would-sleep si-on:')" "1"
printf 'si-o* = 受け口\n' >"$TB_ALWAYS_ON"
eq "idle: a glob covers several agents" "$($TB agent sleep --idle | grep -c '^keep si-o.*: always-on(受け口)')" "2"
eq "always-on: config validates like protect" "$(echo 'bad name!' | rc $TB config set always-on) $($TB config show always-on 2>&1 | grep -c 'bad')" "1 0"
printf 'si-on = 受け口\n' >"$TB_ALWAYS_ON"

# ---- agent からは policy の agent:sleep * が allow のときだけ
eq "idle: from an agent pane without policy → 4" "$(HERDR_PANE_ID=w2:p1 rc $TB agent sleep --idle --apply) $(grep -c '^pane-close' "$FAKE_LOG")" "4 0"

# ---- --apply: 候補だけを眠らせ、op=sleep を残す
si_reset
out=$($TB agent sleep --idle --apply 2>&1; echo "rc=$?")
eq "idle: apply sleeps only the candidate" "$(tail -1 <<<"$out") $(grep -c '^sleep si-old: si-old sleeping' <<<"$out") $(grep -c '^pane-close' "$FAKE_LOG") $(grep -c '^pane-close w1:p1$' "$FAKE_LOG")" "rc=0 1 1 1"
eq "idle: ledger" "$(si_st si-old) $(si_st si-new) $(si_st si-tk) $(si_st si-par)" "sleeping running running running"
eq "idle: recorded as op=sleep with idle args" "$(si_sql "SELECT op||' '||status||' '||args FROM agent_ops ORDER BY id DESC LIMIT 1;")" 'sleep done {"idle":1}'
# 起きた直後(woke_at)は、まだプロンプトが無くても眠らせない
si_sql "UPDATE agents SET woke_at=strftime('%Y-%m-%dT%H:%M:%fZ','now') WHERE name='si-tk';"; si_sql "UPDATE tasks SET status='done';"
eq "idle: just woken is kept" "$($TB agent sleep --idle | grep -c '^keep si-tk: 最後のやりとりから 0 分')" "1"

unset HERDR_PANE_ID TB_DB TB_POLICY_A TB_PROTECT TB_ALWAYS_ON TB_LIMITS TB_LIMIT_SLEEP_AFTER TB_SPAWN_RETRY_SEC TB_AGENT_CWD FAKE_AGENTS FAKE_DYNAMIC FAKE_STATUS
eval "$_saved_env"
