# shellcheck shell=bash
# --- チケットで仕事を頼む(ADR 0004 の段 4): tb team ask / assign、子が親を blocks で止める、まとめ(digest)での知らせ。
# DB は自分のもの($TMP/ta.db)、project は taweb / taapi / tax だけを使う
_ta_saved=$(declare -p HERDR_PANE_ID TB_DB TB_CONFIG FAKE_AGENTS 2>/dev/null || true)
unset HERDR_PANE_ID
export TB_DB=$TMP/ta.db TB_CONFIG=$TMP/ta-projects.conf
printf 'taapi=taapi-lead\n' >"$TB_CONFIG"
taag() { printf '{"pane_id":"%s","name":"%s","agent_status":"idle","agent_session":{"value":"s-%s"}}' "$2" "$1" "$1"; }
export FAKE_AGENTS="[$(taag taweb-lead wL:p1),$(taag taapi-lead wA:p1),$(taag taweb-1 wW:p1),$(taag taapi-1 wA:p2),$(taag tax-1 wX:p1)]"
taerr() { "$@" 2>&1; echo "rc=$?"; }
tasql() { sqlite3 "$TB_DB" "$@"; }
tadry() { $TB digest --dry-run | grep "^$1"$'\t' | grep -o "$2" | wc -l | tr -d ' '; }
printf 'intake = project:taweb\nlead = taweb-lead\nmembers = taweb-*\n' | $TB team set taweb >/dev/null
printf 'lead = taapi-lead\nmembers = taapi-*\nroutes = taapi-1 -> team:taweb\nroutes = !taapi-* -> team:*\n' | $TB team set taapi >/dev/null

# ---- 使い方・断り
eq "ask: no args → 2" "$(rc $TB team ask)" "2"
eq "ask: no title → 2" "$(rc $TB team ask taweb)" "2"
eq "ask: unknown team → 1" "$(rc $TB team ask nope --title x)" "1"
eq "ask: no project in the intake → 2" "$(rc $TB team ask taapi --title x)" "2"
eq "ask: missing parent → 1" "$(rc $TB team ask taweb --title x --parent T-taweb-999)" "1"
eq "ask: an agent that is not a lead and has no route → refused" "$(HERDR_PANE_ID=wX:p1 taerr $TB team ask taweb --title x | tail -1) $(tasql "SELECT COUNT(*) FROM tasks;")" "rc=1 0"
eq "ask: a ! route refuses first" "$(HERDR_PANE_ID=wA:p2 rc $TB team ask taapi --title x -p taapi)" "1"

# ---- 頼む: 人、lead、routes のある agent
p=$(HERDR_PANE_ID=wA:p2 $TB add -p taapi -t "parent work")
HERDR_PANE_ID=wA:p2 $TB claim "$p" --owner taapi-1 >/dev/null
c1=$(HERDR_PANE_ID=wA:p2 $TB team ask taweb --title "fix 500" --type bug --parent "$p" 2>/dev/null)
eq "ask: routes lets taapi-1 ask taweb; the ticket is in the intake" "$(tasql "SELECT team || ' ' || project || ' ' || type || ' ' || status || ' ' || COALESCE(owner_agent,'-') FROM tasks WHERE id='$c1';")" "taweb taweb bug todo -"
eq "ask: the child blocks the parent" "$(tasql "SELECT COUNT(*) FROM task_links WHERE from_id='$c1' AND to_id='$p' AND link_type='blocks';")" "1"
eq "ask: the message on stderr" "$(HERDR_PANE_ID=wL:p1 $TB team ask taweb --title "second" 2>&1 >/dev/null | grep -c 'lead の taweb-lead に次のまとめで知らせます')" "1"
c2=$(tasql "SELECT MAX(id) FROM tasks WHERE title='second';")
eq "ask: a lead may ask (taweb-lead)" "$(tasql "SELECT team FROM tasks WHERE id='$c2';")" "taweb"
c3=$($TB team ask taapi --title "for api" -p taapi 2>/dev/null)
eq "ask: a human may ask any team, -p for a team without an intake project" "$(tasql "SELECT team || ' ' || project FROM tasks WHERE id='$c3';")" "taapi taapi"

# ---- 知らせ: 受付 → lead
eq "digest: the intake goes to the lead" "$(tadry taweb-lead "$c1 チーム taweb の受付") $(tadry taweb-lead "$c2 チーム taweb の受付")" "1 1"

# ---- assign: 人と lead だけ
eq "assign: wrong args → 2" "$(rc $TB team assign "$c1")" "2"
eq "assign: a member may not assign" "$(HERDR_PANE_ID=wW:p1 rc $TB team assign "$c1" taweb-1) $(tasql "SELECT COALESCE(owner_agent,'-') FROM tasks WHERE id='$c1';")" "1 -"
eq "assign: another team's lead may not assign" "$(HERDR_PANE_ID=wA:p1 rc $TB team assign "$c1" taweb-1)" "1"
eq "assign: the lead assigns" "$(HERDR_PANE_ID=wL:p1 $TB team assign "$c1" taweb-1)" "$c1 の担当を taweb-1 にしました。本人に次のまとめで知らせます"
eq "assign: a ticket without a team → 1" "$(rc $TB team assign "$p" taweb-1)" "1"
eq "assign: a non-member is noted" "$($TB team assign "$c2" tax-1 | grep -c 'メンバーではありません')" "1"
eq "digest: the new owner is told" "$(tadry taweb-1 "$c1 担当になりました")" "1"

# ---- 親は子が終わるまで agent からは done にできない(人は通る)
eq "done guard: the parent's owner cannot finish while the child is open" "$(HERDR_PANE_ID=wA:p2 taerr $TB done "$p" -d /tmp/x.md -m s | tail -1) $(tasql "SELECT status FROM tasks WHERE id='$p';")" "rc=1 in_progress"
eq "done guard: ticket move / update too" "$(HERDR_PANE_ID=wA:p2 rc $TB ticket move "$p" done) $(HERDR_PANE_ID=wA:p2 rc $TB update "$p" --status done)" "1 1"

# ---- 子が終わった・質問 → 親の担当
HERDR_PANE_ID=wW:p1 $TB claim "$c1" --owner taweb-1 >/dev/null
HERDR_PANE_ID=wW:p1 $TB comment "$c1" --kind question --text "A or B?" >/dev/null 2>&1
HERDR_PANE_ID=wW:p1 $TB done "$c1" -d /tmp/x.md -m fixed >/dev/null
eq "digest: the child's question and done go to the parent's owner" "$(tadry taapi-1 "$p の依頼 $c1")" "2"
eq "done guard: after the child is done the parent may finish" "$(HERDR_PANE_ID=wA:p2 rc $TB done "$p" -d /tmp/x.md -m s)" "0"
# 親に担当がいなければ、親のチームの lead に。チームも無ければ親を作った agent
p2=$(HERDR_PANE_ID=wX:p1 $TB add -p tax -t "no owner")
c4=$($TB team ask taweb --title child4 --parent "$p2" 2>/dev/null)
$TB update "$c4" --status blocked >/dev/null
eq "digest: no owner and no team → the agent that made the parent" "$(tadry tax-1 "$p2 の依頼 $c4")" "1"
eq "done guard: a human may finish the parent" "$(rc $TB done "$p2" -d /tmp/x.md -m s)" "0"
$TB digest >/dev/null 2>&1
eq "digest: not sent twice" "$($TB digest --dry-run | grep -c 'の依頼\|の受付\|担当になりました')" "0"

unset HERDR_PANE_ID TB_DB TB_CONFIG FAKE_AGENTS
eval "$_ta_saved"
