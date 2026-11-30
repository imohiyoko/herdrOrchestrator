# shellcheck shell=bash
# --- チームの上書き(ADR 0004 の段 3): model / limits(max_running_agents・max_working_agents)/ roles が、agent の個別の値 > チーム > 全体 で効く。
# DB は自分のもの($TMP/to.db)、役割の置き場も自分のもの($TMP/to-roles)
_to_saved=$(declare -p HERDR_PANE_ID TB_DB TB_ROLES TB_ROLE_MODELS TB_CONFIG FAKE_AGENTS FAKE_DYNAMIC 2>/dev/null || true)
unset HERDR_PANE_ID
export TB_DB=$TMP/to.db TB_ROLES=$TMP/to-roles TB_ROLE_MODELS=$TMP/to-role-models.conf
mkdir -p "$TB_ROLES"; rm -f "$TB_ROLE_MODELS"
export FAKE_AGENTS="[]" FAKE_DYNAMIC=1
rm -f "$FAKE_LOG".*
toerr() { "$@" 2>&1; echo "rc=$?"; }
tosql() { sqlite3 "$TB_DB" "$@"; }

printf 'worker の文面\n' | $TB role-write worker >/dev/null
printf 'web-worker の文面\n' | $TB role-write web-worker >/dev/null
printf 'tow-* = worker\ntoo-* = worker\n' | $TB role-write @map >/dev/null
printf 'worker = haiku\n' >"$TB_ROLE_MODELS"
printf 'members = tow-*\nmodel = sonnet\nlimits = max_running_agents=2\nroles = worker=web-worker\n' | $TB team set toweb >/dev/null
printf 'members = ton-*\nroles = -\n' | $TB team set tonone >/dev/null

# ---- model: --model > チーム > role-models
: >"$FAKE_LOG"
$TB agent open tow-1 --cwd "$TMP" >/dev/null
$TB agent open too-1 --cwd "$TMP" >/dev/null
$TB agent open tow-2 --cwd "$TMP" --model opus >/dev/null
eq "model: team member gets the team model; others the role-models value; --model wins" \
  "$(grep -c '^start tow-1 .* -- --model sonnet$' "$FAKE_LOG") $(grep -c '^start too-1 .* -- --model haiku$' "$FAKE_LOG") $(grep -c '^start tow-2 .* -- --model opus$' "$FAKE_LOG")" "1 1 1"

# ---- limits: チームの max_running_agents(メンバーだけ数える)
eq "limits: the team is full (2 running) → 4, nothing created" "$(rc $TB agent open tow-3 --cwd "$TMP") $(tosql "SELECT COUNT(*) FROM agents WHERE name='tow-3';")" "4 0"
eq "limits: the reason names the team" "$($TB agent open tow-3 --cwd "$TMP" 2>&1 | grep -c 'チーム toweb の動作中の agent が上限です(動作中 2、チームの max_running_agents=2)')" "1"
eq "limits: --team counts against that team too" "$(rc $TB agent open tox-1 --cwd "$TMP" --team toweb)" "4"
eq "limits: agents outside the team are not limited" "$($TB agent open too-2 --cwd "$TMP" | cut -d' ' -f1-2)" "too-2 started"

# ---- roles: 対応表の worker をチームの web-worker に置き換える。- なら渡さない。個別の --role は置き換えない
$TB agent open ton-1 --cwd "$TMP" >/dev/null
eq "roles: replaced for team members; others keep the map" "$($TB role-show tow-1 | grep -c 'web-worker の文面') $($TB role-show too-1 | grep -c '^worker の文面')" "1 1"
eq "roles: roles = - gives no role text" "$($TB role-show ton-1 2>/dev/null | grep -c 'の文面')" "0"
printf 'members = tow-*\nlimits = max_running_agents=9\nroles = worker=nope\n' | $TB team set toweb >/dev/null
eq "roles: a replacement without a definition gives nothing (not the original)" "$($TB role-show tow-1 2>/dev/null | grep -c 'の文面')" "0"
printf 'members = tow-*\nlimits = max_running_agents=9\nroles = worker=web-worker\n' | $TB team set toweb >/dev/null
$TB agent open tow-4 --cwd "$TMP" --role worker >/dev/null
eq "roles: an explicit --role is not replaced" "$($TB role-show tow-4 | grep -c '^worker の文面')" "1"

# ---- max_working_agents: 宛先のチームのメンバーだけ数える
unset FAKE_DYNAMIC; rm -f "$FAKE_LOG".*
export TB_CONFIG=$TMP/to-projects.conf; printf '*=tocon\n' >"$TB_CONFIG"
printf 'tocon send:task * = allow\n' | $TB config set policy >/dev/null
toag() { printf '{"pane_id":"%s","name":"%s","agent_status":"%s","agent_session":{"value":"s-%s"}}' "$2" "$1" "$3" "$1"; }
export FAKE_AGENTS="[$(toag tocon wC:p1 idle),$(toag tow-1 wT:p1 working),$(toag tow-2 wT:p2 idle),$(toag too-1 wO:p1 working),$(toag too-2 wO:p2 working),$(toag too-3 wO:p3 idle)]"
printf 'members = tow-*\nlimits = max_working_agents=1\n' | $TB team set toweb >/dev/null
out=$(HERDR_PANE_ID=wC:p1 $TB send tow-2 --kind task --text hi 2>&1)
eq "working: the team is at its cap (1 working) → held in the outbox" "$(grep -c 'チーム toweb の作業中の agent が上限です(作業中 1、チームの max_working_agents=1)' <<<"$out")" "1"
out=$(HERDR_PANE_ID=wC:p1 $TB send too-3 --kind task --text hi 2>&1)
eq "working: outside the team, the global value (0 = unlimited) applies" "$(grep -c '上限' <<<"$out") $(tosql "SELECT status FROM outbox WHERE target='too-3';")" "0 sent"

unset HERDR_PANE_ID TB_DB TB_ROLES TB_ROLE_MODELS TB_CONFIG FAKE_AGENTS FAKE_DYNAMIC
eval "$_to_saved"
