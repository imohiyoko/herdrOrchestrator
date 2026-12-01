# shellcheck shell=bash
# run.sh から番号順に source される(前のファイルが作った状態は使わない)
# --- tb policy import(古い approvals / grants を policy の行に変換する)と tb allow / ask の書き方
_pi_saved=("${TB_POLICY-}")
export TB_DB=$TMP/pimport.db TB_POLICY=$TMP/pimport-policy.conf TB_APPROVALS=$TMP/pimport-appr.conf TB_GRANTS=$TMP/pimport-grants.conf
: >"$TB_POLICY"
# 古い approvals の * はコマンドの中の操作だけに当たっていた。cmd: や approve:・agent:flag を許す行にしない
printf 'send:task:w1 = ask\n* = allow\n' >"$TB_APPROVALS"
printf 'lead send:task ~child\n' >"$TB_GRANTS"
out=$(env -u HERDR_PANE_ID $TB policy import 2>&1)
eq "import: dry run writes nothing" "$(wc -c <"$TB_POLICY" | tr -d ' ')" "0"
eq "import: the ask before the allow is kept" "$(grep -c '^  @default send:task w1 = ask' <<<"$out")" "1"
eq "import: '* = allow' becomes the inner op families, not '* * *'" \
  "$(grep -c '^  @default \* \* = allow' <<<"$out") $(grep -c '^  @default agent:read \* = allow' <<<"$out") $(grep -c '^  @default recipe:\* \* = allow' <<<"$out") $(grep -cE '^  @default (cmd|approve|agent:flag)' <<<"$out")" "0 1 1 0"
eq "import: grants become allow rows" "$(grep -c '^  @agent:lead send:task ~child = allow' <<<"$out")" "1"
eq "import: a grant with its own subject overrides a * ask row, so it is not flagged (ADR 0009)" "$(grep -c 'grants 1 行目 lead send:task ~child は' <<<"$out")" "0"
eq "import: an approvals cmd: row is skipped" "$(printf 'cmd:ticket:list = allow\n' >"$TB_APPROVALS"; env -u HERDR_PANE_ID $TB policy import | grep -c 'cmd: の行は前から効いていない')" "1"
eq "import: role:change is not given to a role name (a human writes who gets it)" "$(printf 'role:change = allow\n' >"$TB_APPROVALS"; env -u HERDR_PANE_ID $TB policy import 2>&1 | grep -c 'role:change は誰に許すかを決めて policy に直接書く') $(env -u HERDR_PANE_ID $TB policy import 2>&1 | grep -c '@hr')" "1 0"
eq "import: not from an agent pane" "$(FAKE_AGENTS='[{"pane_id":"wX:p1","name":"x1","agent_session":{"value":"sx"}}]' HERDR_PANE_ID=wX:p1 rc $TB policy import)" "1"
printf '* = allow\n' >"$TB_APPROVALS"
out=$(env -u HERDR_PANE_ID $TB policy import --apply 2>&1)
eq "import --apply: rows are written to policy" "$(grep -c '^@default send:task \* = allow' "$TB_POLICY") $(grep -c '^@default \* \*' "$TB_POLICY")" "1 0"
eq "import --apply: an env file is left in place" "$(grep -c 'TB_APPROVALS\|環境変数で指定したファイルなので消しません' <<<"$out") $([[ -f $TB_APPROVALS ]] && echo kept)" "2 kept"
eq "import --apply: the written policy is valid" "$(env -u HERDR_PANE_ID $TB config set policy <"$TB_POLICY" >/dev/null 2>&1; echo $?)" "0"
unset TB_APPROVALS TB_GRANTS
# policy に残っている前の主体の行(* / agent 名)は、approvals / grants が無くても変える(ADR 0010)
printf '# note\n* send:task * = ask\nw1 agent:read ~child = allow  # keep\n@lead agent:stop * = allow\n' >"$TB_POLICY"
eq "import: a legacy subject row makes agents fail closed until converted" "$(FAKE_AGENTS='[{"pane_id":"wX:p1","name":"x1","agent_session":{"value":"sx"}},{"pane_id":"wX:p2","name":"x2","agent_session":{"value":"sy"}}]' HERDR_PANE_ID=wX:p1 $TB send x2 --kind task --text x 2>&1 | grep -c 'tb policy import')" "1"
eq "import: legacy subjects, dry run" "$(env -u HERDR_PANE_ID $TB policy import | grep -c '前の主体の行を 2 行変えます') $(grep -c '^\* send' "$TB_POLICY")" "1 1"
eq "import --apply: legacy subjects become @default / @agent:<name>" "$(env -u HERDR_PANE_ID $TB policy import --apply >/dev/null; cat "$TB_POLICY")" "$(printf '# note\n@default send:task * = ask\n@agent:w1 agent:read ~child = allow  # keep\n@lead agent:stop * = allow')"
: >"$TB_POLICY"
eq "import: nothing to convert" "$(env -u HERDR_PANE_ID $TB policy import)" "古い権限の設定(approvals / grants)も、前の主体の policy の行もありません。変換するものはありません"

# tb allow / ask も同じ: 広い glob はコマンドの中の操作の族に分けて書く
: >"$TB_POLICY"
eq "allow '*': inner op families only" "$(env -u HERDR_PANE_ID $TB allow '*' | wc -l | tr -d ' ') $(grep -c '^@default \* \*' "$TB_POLICY") $(grep -cE '^@default (cmd|approve|agent:flag)' "$TB_POLICY")" "17 0 0"
eq "allow '*' again: rows are replaced, not added" "$(env -u HERDR_PANE_ID $TB ask '*' >/dev/null; grep -c '= ask' "$TB_POLICY") $(grep -c '= allow' "$TB_POLICY")" "17 0"
eq "allow: a cmd: pattern is refused" "$(env -u HERDR_PANE_ID $TB allow 'cmd:ticket:list' 2>&1 >/dev/null | grep -c 'コマンドの中の操作に当たりません'; env -u HERDR_PANE_ID $TB allow 'approve:send:task' >/dev/null 2>&1; echo $?)" "$(printf '1\n1')"
eq "allow: a narrow pattern is one row" "$(: >"$TB_POLICY"; env -u HERDR_PANE_ID $TB allow 'agent:stop:w1')" "@default agent:stop w1 = allow"

export TB_POLICY=${_pi_saved[0]}; [[ -n $TB_POLICY ]] || unset TB_POLICY
unset _pi_saved
