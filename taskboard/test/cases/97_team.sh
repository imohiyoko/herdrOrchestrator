# shellcheck shell=bash
# --- チーム(ADR 0004 の段 3): tb team set/show/list/rm、tb agent open --team、チケットの受付(intake)で決まる tasks.team。
# DB は自分のもの($TMP/tm.db)、project は tmweb / tmapi / tmother だけを使う
_tm_saved=$(declare -p HERDR_PANE_ID TB_DB FAKE_AGENTS 2>/dev/null || true)
unset HERDR_PANE_ID
export TB_DB=$TMP/tm.db
tmag() { printf '{"pane_id":"%s","name":"%s","agent_status":"%s","agent_session":{"value":"s-%s"}}' "$2" "$1" "${3:-idle}" "$1"; }
export FAKE_AGENTS="[$(tmag tmw1 wW:p1)]"
tmerr() { "$@" 2>&1; echo "rc=$?"; }
tmsql() { sqlite3 "$TB_DB" "$@"; }

# ---- 使い方
eq "team: no args → usage, 2" "$($TB team >/dev/null 2>&1; echo $?) $($TB team | head -1 | cut -d' ' -f1-3)" "2 tb team list"
eq "team: unknown sub → 2" "$(rc $TB team bogus)" "2"
eq "team show: no name → 2" "$(rc $TB team show)" "2"
eq "team list: none yet" "$($TB team list)" "(チームはありません。tb team set <名前> < 本文 で作ります)"
eq "team list --json: none yet" "$($TB team list --json)" "[]"

# ---- 書く(人だけ・検査)
eq "team set: bad name → 2" "$(printf 'lead = x\n' | rc $TB team set Web)" "2"
eq "team set: unknown key → 2, nothing written" "$(printf 'foo = 1\n' | tmerr $TB team set web | tail -1) $(tmsql "SELECT COUNT(*) FROM config WHERE key='team:web';")" "rc=2 0"
eq "team set: error names the line" "$(printf 'lead = a\nlead = b\n' | $TB team set web 2>&1 | head -1)" "tb: team:web: 2 行目: lead は 1 回だけ書けます"
eq "team set: bad intake type → 2" "$(printf 'intake = type:nope\n' | rc $TB team set web)" "2"
eq "team set: bad notify rule → 2" "$(printf 'notify = created -> nowhere\n' | rc $TB team set web)" "2"
eq "team set: members may not name a team → 2" "$(printf 'members = team:x\n' | rc $TB team set web)" "2"
eq "team set: empty body → 2" "$(printf '# only a comment\n' | rc $TB team set web)" "2"
eq "team set: from an agent pane → refused (human only)" "$(printf 'lead = x\n' | HERDR_PANE_ID=wW:p1 rc $TB team set web) $(tmsql "SELECT COUNT(*) FROM config WHERE key='team:web';")" "1 0"
cat >"$TMP/tm-web.conf" <<'EOF'
# web チーム
intake  = project:tmweb type:bug,task
lead    = tmlead
members = tmw-* @tmrole
model   = sonnet       # コメント
limits  = max_working_agents=3
routes  = @worker -> team:web
routes  = tmlead -> tmw-*
notify  = created type=bug -> webui
roles   = worker=web-worker
EOF
eq "team set: ok → source" "$(tmerr $TB team set web <"$TMP/tm-web.conf")" $'team:web: db:default\nrc=0'
printf 'intake = label:api\nmembers = tmapi-*\n' | $TB team set api >/dev/null
printf 'intake = project:tmapi\n' | $TB team set zeta --shared >/dev/null
eq "team set --shared: the shared row" "$(tmsql "SELECT herdr_session FROM config WHERE key='team:zeta';")" "*"
eq "team set: history row" "$(tmsql "SELECT how FROM config_changes WHERE key='team:web';")" "team"

# ---- 読む(誰でも)
eq "team show: not found → 1" "$(rc $TB team show nope)" "1"
out=$(HERDR_PANE_ID=wW:p1 $TB team show web)
eq "team show: from an agent pane, header" "$(head -1 <<<"$out")" "team web (db:default)"
eq "team show: values (several lines for routes)" "$(grep -c '^  routes   @worker -> team:web$' <<<"$out") $(grep -c '^           tmlead -> tmw-\*$' <<<"$out") $(grep -c '^  model    sonnet$' <<<"$out")" "1 1 1"
eq "team show --json: intake / lead" "$($TB team show web --json | jq -r '[.intake, .lead, (.values[] | select(.key=="model") | .value)] | join(" ")')" "project:tmweb type:bug,task tmlead sonnet"
eq "team list: three teams, by name" "$($TB team list | cut -f1,2)" $'api\tlead=-\nweb\tlead=tmlead\nzeta\tlead=-'

# ---- 受付(intake)でチケットのチームが決まる
t1=$($TB add -p tmweb -t "bug one" --type bug)
t2=$($TB add -p tmweb -t "a story" --type story)
t3=$($TB add -p tmother -t "api work" --label api)
t4=$($TB add -p tmapi -t "a task")
t5=$($TB add -p tmother -t "no team")
eq "intake: project+type → web; type not in intake → none; label → api; shared team; none" \
  "$(for t in $t1 $t2 $t3 $t4 $t5; do tmsql "SELECT COALESCE(team,'-') FROM tasks WHERE id='$t';"; done | tr '\n' ' ')" "web - api zeta - "
eq "team show: ticket counts" "$($TB team show web | grep '^チケット')" "チケット: todo 1"

# ---- agent open --team
eq "agent open --team: unknown team → 2, nothing created" "$(rc $TB agent open tmx1 --cwd "$TMP" --team nope) $(tmsql "SELECT COUNT(*) FROM agents WHERE name='tmx1';")" "2 0"
eq "agent open --team: bad name → 2" "$(rc $TB agent open tmx1 --cwd "$TMP" --team 'A B')" "2"
eq "agent open --team: ok, ledger has the team" "$($TB agent open tmx1 --cwd "$TMP" --team web | grep -c ', team web)') $(tmsql "SELECT team FROM agents WHERE name='tmx1';")" "1 web"
tmsql "INSERT INTO agents (name, herdr_session, state, killable, created_by, created_at, updated_at) VALUES ('tmw-9','default','running','unknown','tb','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z'), ('tmapi-1','default','stopped','unknown','tb','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z');"
eq "team show --json: members by ledger and by members glob" "$($TB team show web --json | jq -r '[.members[] | .name + ":" + .by] | join(" ")')" "tmw-9:members:tmw-* tmx1:ledger"
eq "team show --json: stopped agents are still listed" "$($TB team show api --json | jq -r '.members[0] | .name + ":" + .state')" "tmapi-1:stopped"
# 台帳の team は members より強い(tmw-9 を api に)
tmsql "UPDATE agents SET team='api' WHERE name='tmw-9';"
eq "team: the ledger wins over members" "$($TB team show web --json | jq -r '[.members[].name] | join(" ")') / $($TB team show api --json | jq -r '[.members[].name] | join(" ")')" "tmx1 / tmapi-1 tmw-9"

# ---- 消す
eq "team rm: from an agent pane → refused" "$(HERDR_PANE_ID=wW:p1 rc $TB team rm api) $(tmsql "SELECT COUNT(*) FROM config WHERE key='team:api';")" "1 1"
eq "team rm: ok" "$(tmerr $TB team rm api)" $'team:api: none\nrc=0'
eq "team rm: again → 1" "$(rc $TB team rm api)" "1"
eq "team rm: ledger and tickets keep the value" "$(tmsql "SELECT team FROM agents WHERE name='tmw-9';") $(tmsql "SELECT team FROM tasks WHERE id='$t3';")" "api api"
eq "team rm --shared: the shared row" "$(tmerr $TB team rm zeta) / $(tmerr $TB team rm zeta --shared)" $'tb: チーム zeta の設定はこのセッションの行にありません\nrc=1 / team:zeta: none\nrc=0'

unset HERDR_PANE_ID TB_DB FAKE_AGENTS
eval "$_tm_saved"
