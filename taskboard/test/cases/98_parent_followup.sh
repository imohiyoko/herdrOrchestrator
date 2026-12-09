# shellcheck shell=bash
# --- 親が複数の子(ADR 0012): ~child / ~parent / ~sibling / ~descendant は親のうち誰かで当たる。
#     tb reminder parents は、子の承認待ち・質問が片付かないとき idle な親に 1 体ずつ回す
# DB はこのケースのものだけを使う
_saved_env=$(declare -p HERDR_PANE_ID TB_DB TB_POLICY_A FAKE_AGENTS 2>/dev/null)
unset HERDR_PANE_ID
export TB_DB=$TMP/pfollow.db TB_POLICY_A=$TMP/pfollow-policy.conf
: >"$TB_POLICY_A"
pf_ag() { printf '{"pane_id":"%s","name":"%s","agent_status":"%s","agent_session":{"value":"s-%s"},"cwd":"%s"}' "$2" "$1" "${3:-idle}" "$1" "$TMP"; }
pf_sql() { sqlite3 "$TB_DB" "$@"; }
pf_live() { export FAKE_AGENTS="[$(pf_ag pf-a wP:p1 "${1:-idle}"),$(pf_ag pf-b wP:p2 "${2:-idle}"),$(pf_ag pf-k wP:p3),$(pf_ag pf-k2 wP:p4),$(pf_ag pf-g wP:p5),$(pf_ag pf-x wP:p6)]"; }
pf_live
: >"$FAKE_LOG"
$TB agents >/dev/null
pf_sql "INSERT INTO agents (name, herdr_session, state, killable, created_by, created_at, updated_at) VALUES
  ('pf-a','default','running','unknown','tb','t','t'),('pf-b','default','running','unknown','tb','t','t'),('pf-k','default','running','unknown','tb','t','t'),
  ('pf-k2','default','running','unknown','tb','t','t'),('pf-g','default','running','unknown','tb','t','t'),('pf-x','default','running','unknown','tb','t','t')
  ON CONFLICT DO NOTHING;"
$TB agent parent add pf-k pf-a >/dev/null
$TB agent parent add pf-k pf-b >/dev/null
$TB agent parent add pf-k2 pf-b >/dev/null
$TB agent parent add pf-g pf-k >/dev/null

# ---- 関係: 親のうち誰かで当たる
printf '@default agent:read ~child = allow\n@default agent:stop ~parent = allow\n@default agent:peek ~sibling = allow\n@default agent:flag ~descendant = allow\n' >"$TB_POLICY_A"
pf_can() { $TB can "$1" "$2" "$3" | head -1 | cut -d' ' -f1; }
eq "~child: the first parent" "$(pf_can pf-a agent:read pf-k)" "allow"
eq "~child: the second parent too" "$(pf_can pf-b agent:read pf-k)" "allow"
eq "~child: not a parent" "$(pf_can pf-x agent:read pf-k | grep -c allow)" "0"
eq "~parent: the child toward either parent" "$(pf_can pf-k agent:stop pf-a) $(pf_can pf-k agent:stop pf-b)" "allow allow"
eq "~sibling: share one parent (pf-b)" "$(pf_can pf-k agent:peek pf-k2)" "allow"
eq "~sibling: not oneself" "$(pf_can pf-k agent:peek pf-k | grep -c allow)" "0"
eq "~descendant: through the second parent" "$(pf_can pf-b agent:flag pf-g)" "allow"
eq "~descendant: not upward" "$(pf_can pf-g agent:flag pf-b | grep -c allow)" "0"

# ---- tb reminder parents
printf '@default approve:* ~child = allow\n' >"$TB_POLICY_A"
pf_sql "INSERT INTO requests (herdr_session, source, requester, op, target, detail, status, created_at)
  VALUES ('default','cmd','pf-k','cmd:ticket:cancel','*','tb cancel T-1','pending', strftime('%Y-%m-%dT%H:%M:%SZ','now','-30 minutes'));"
QID=Q-$(pf_sql "SELECT max(id) FROM requests;")
pf_sql "INSERT INTO tasks (id, herdr_session, project, title, status, created_at, updated_at) VALUES ('T-PF1','default','pf','t','in_progress','t','t');
  INSERT INTO comments (herdr_session, task_id, kind, text, from_name, from_pane, from_session, created_at)
  VALUES ('default','T-PF1','question','どちらの方式にしますか','pf-k','wP:p3','s', strftime('%Y-%m-%dT%H:%M:%SZ','now','-30 minutes'));"
CID=C-$(pf_sql "SELECT max(id) FROM comments;")
# 最初の承認待ちの知らせは pf-a に届いた(届けた者として数える)
pf_sql "INSERT INTO messages (herdr_session, kind, ref, target, body, result, created_at) VALUES ('default','approval-pending','$QID','pf-a','x','sent','t');"

eq "parents --dry-run: the next idle parent for each item" "$($TB reminder parents --dry-run | cut -f1-4)" \
  "$(printf '%s\tpf-k\tpf-b\twould\n%s\tpf-k\tpf-a\twould' "$QID" "$CID")"
eq "parents: too new → nothing" "$($TB reminder parents --dry-run --after-min 60)" ""
eq "parents: --after-min not a number → 2" "$(rc $TB reminder parents --after-min x)" "2"
eq "parents: sending from an agent pane → denied (human only)" "$(HERDR_PANE_ID=wP:p1 rc $TB reminder parents)" "1"
eq "parents --dry-run: allowed from an agent pane" "$(HERDR_PANE_ID=wP:p1 rc $TB reminder parents --dry-run)" "0"
pf_live idle working
eq "parents: a busy parent is skipped" "$($TB reminder parents --dry-run | grep "^$QID" | cut -f4,5)" "$(printf 'skip\tまだ届けていない親が全員手が空いていない: pf-b(working)')"
pf_live
: >"$FAKE_LOG"
$TB reminder parents >/dev/null
eq "parents: sent one prompt per item" "$(grep -c '^prompt' "$FAKE_LOG") $(grep -c "^prompt pf-b.*$QID" "$FAKE_LOG") $(grep -c "^prompt pf-a.*$CID" "$FAKE_LOG")" "2 1 1"
eq "parents: second run rotates the question to pf-b, approval exhausted" "$($TB reminder parents --dry-run | cut -f1,3,4)" \
  "$(printf '%s\t-\texhausted\n%s\tpf-b\twould' "$QID" "$CID")"
# 催促(nudge)や新しい仕事(task)が子に届いても、答えとは数えない
pf_sql "INSERT INTO outbox (herdr_session, from_name, from_pane, from_session, target, kind, task_id, text, status, created_at)
  VALUES ('default','pf-a','nudge','nudge','pf-k','task','T-PF1','続けて','sent', strftime('%Y-%m-%dT%H:%M:%SZ','now')),
         ('default','pf-a','wP:p1','s','pf-k','task',NULL,'別の仕事','sent', strftime('%Y-%m-%dT%H:%M:%SZ','now'));"
eq "parents: a nudge or a new task is not an answer" "$($TB reminder parents --dry-run | grep -c "^$CID")" "1"
# 子に答え(tb send)が届いていれば、その質問は回さない
pf_sql "INSERT INTO outbox (herdr_session, from_name, from_pane, from_session, target, kind, text, status, created_at)
  VALUES ('default','pf-a','wP:p1','s','pf-k','answer','A で','sent', strftime('%Y-%m-%dT%H:%M:%SZ','now'));"
eq "parents: an answered question is not passed on" "$($TB reminder parents --dry-run | grep -c "^$CID")" "0"
# 親のいない agent の依頼は回さない
pf_sql "INSERT INTO requests (herdr_session, source, requester, op, target, detail, status, created_at)
  VALUES ('default','cmd','pf-x','cmd:ticket:cancel','*','tb cancel T-2','pending', strftime('%Y-%m-%dT%H:%M:%SZ','now','-30 minutes'));"
eq "parents: no parents → not listed" "$($TB reminder parents --dry-run | grep -c 'pf-x')" "0"
eq "parents --json" "$($TB reminder parents --dry-run --json | head -1 | jq -r '.result')" "exhausted"

unset HERDR_PANE_ID TB_DB TB_POLICY_A FAKE_AGENTS
eval "$_saved_env"
