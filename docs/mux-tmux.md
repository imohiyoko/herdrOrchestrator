# herdr の代わりに tmux を使う

herdrOrchestrator の部品(tb・Web UI・scheduler・herdr-up.sh)は herdr を `HERDR_BIN` の CLI として呼ぶ。
`lib/mux/herdr-tmux`(中身は `herdrctl mux tmux`)は、部品が使う herdr のコマンドだけを同じ引数・同じ JSON の形で受けて、tmux の操作に置き換える互換層。
`HERDR_BIN` をこれに向ければ、部品を変えずに tmux の上で動く。

## 使い方

```bash
export HERDR_BIN=$PWD/lib/mux/herdr-tmux   # tb・Web UI・scheduler もこれを見る(launchd のジョブにも渡す)
export TB_HERDRCTL=/path/to/herdrctl       # PATH に herdrctl があれば不要
./herdr-up.sh example                       # HERDR_MUX=tmux でも同じ(HERDR_BIN を lib/mux/herdr-tmux にして動く)
lib/mux/herdr-tmux attach                   # 作った agent を見る(tmux -L herdr-<セッション名> attach と同じ)
```

`--session` を省くと、セッション名は tb と同じ順で決まる(`HERDR_SOCKET_PATH` から読める名前 > `HERDR_SESSION` > `HERDR_SESSION_FILE` で指定したファイル > `default`。
checkout の `herdr-session` ファイルは自動では読まない)。`herdr-up.sh` はプリセットの `# session:` や
`herdr-session` ファイルの名前を自分の中だけで使うので、別のシェルから入るときは名前を渡す:

```bash
lib/mux/herdr-tmux --session team attach    # プリセットか herdr-session の名前が team のとき
```

必要なもの: tmux 3.0 以上(`respawn-pane -e` を使う)。

## 対応

| herdr | tmux |
| --- | --- |
| セッション(別 server) | tmux のサーバ。socket は `-L herdr-<セッション名>`(`HERDR_TMUX_SOCKET` で `-S <パス>` に変える) |
| workspace | session(ラベルは `@herdr_label`、名前はラベルから作る) |
| tab | window |
| pane(`w1:p2` の形) | pane(`%3` の形) |
| agent | `@herdr_agent`(名前)・`@herdr_kind`・`@herdr_session`(会話の ID)を付けた pane |

対応するコマンド: `workspace list|create|close`、`pane list|split|close|process-info`、`agent list|get|start|rename|read|prompt|send-keys`、`server`(何もしない)、`attach`。

- `agent start` は pane を `respawn-pane` で agent に置き換え、`HERDR_PANE_ID`(その pane)・`HERDR_SESSION`・`HERDR_MUX=tmux`・`HERDR_BIN` を入れる。agent が終わると pane はシェルに戻り、agent の一覧から消える
- 起動するコマンドは `--kind` の名前(既定 `claude`)。`HERDR_TMUX_CMD_<KIND>`(例 `HERDR_TMUX_CMD_CLAUDE=/opt/bin/claude`)で変える
- Claude で `--resume` / `--session-id` が無ければ、新しい ID を `--session-id` で渡して `agent_session` として覚える(`tb agent-revive` の再開に使う)
- `agent prompt` は bracketed paste で貼り付けてから Enter を送る(複数行でも途中で送られない。間は `HERDR_TMUX_PASTE_DELAY_MS`、既定 150)

## herdr と違うところ

- **agent の状態は画面の文字から推し量る。** herdr は agent の状態を自分で見分けるが、tmux は知らない。今見えている画面の末尾 40 行に
  `esc to interrupt` があれば working、確認のメニュー(`❯ 1. Yes`)か `Do you want to proceed?` などの許可の文があれば blocked、それ以外は idle とする(Claude Code の表示)。
  ほかの agent や表示の変化には `HERDR_TMUX_WORKING_RE` / `HERDR_TMUX_BLOCKED_RE` / `HERDR_TMUX_READY_RE`(Go の正規表現)で合わせる
- `pane process-info` の `foreground_processes` は空(tmux から pid が取れない)。`tb herdr close` は ps で見るシェルの子孫で、pane で何か動いているかを確かめる
- 呼び出し元の確かめ(ADR 0007)は herdr と同じ: `HERDR_PANE_ID` の pane の最初のプロセスが祖先にいるか。`HERDR_PANE_ID` を消して人のふりをしても、
  tmux のサーバの中なら agent の pane を探して付け直す。tmux のプロセスをこう扱うのは、`HERDR_BIN` が `herdr-tmux` か `HERDR_MUX=tmux` のときだけ
  (人がふだん使う tmux の中を agent の中と取り違えないため)
- Windows では動かない(tmux が無い)
