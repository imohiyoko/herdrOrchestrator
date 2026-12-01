# ADR 0010: 使われていない agent を眠らせ、用があるときに起こす

- 状態: Accepted(2026-11-27。人が「protect と always-on を分ける」「`sleep_after` は既定で off」「指揮役は always-on」を選んだ。2026-12-01 に「指揮役は always-on」を「眠らせない agent は agent ごとに指定する」に変えた)
- 日付: 2026-11-27
- 関係するもの: ADR 0001(環境で強制する)、ADR 0003(チケットのイベントと規則)、ADR 0007(主体と 1 つの policy)、ADR 0008(アプリケーション API。agent.stop / agent.revive は段 1 で `internal/app/agent` に移った)

## 要旨

- **困りごと**: 1 日に 2〜3 回しか声がかからない agent(保護している指揮役・相談役を含む)も、ずっと pane を持って動いている。動作中の数は `max_running_agents` を食い、メモリも使う。一方、止めると今は「誰かが `tb agent-revive` するまで届かない」ので、止められない。
- **決定(案)**:
  1. 停止とは別に **眠り(sleep)** を足す。眠りは「pane を閉じるが、会話(session)・役割・親子・作業ディレクトリ・置き場所を台帳に残し、用があれば仕組みが起こしてよい」状態。台帳の `state` に `sleeping` を足し、`stopped`(人や判定役が止めた)と分ける。
  2. **起こすのは 1 か所**: 眠っている agent への届け物(`tb send` / 返信 / nudge / 承認の結果 / scheduler のプロンプト)は、どれも「届ける直前」に同じ関数 `agent.Wake` を通す。起こしたあと、届け物を **最初の指示** として渡す(届け方の規則 delivery で hold / block になるものは起こさない)。
  3. **眠らせるのも 1 か所**: scheduler の job(`agent-sleep`)が、条件(下記)を満たす agent を眠らせる。agent の判断や `--force` では眠らせない。
  4. **protect の意味を分ける**: protect は「消さない・会話を捨てない(`--fresh` にしない)・人以外が止めない」にする。眠りは会話を捨てないので protect とぶつからない。眠らせたくない agent は新しい設定 `always-on` に書く。
  5. 起こすのは **会話の再開(resume)だけ**。再開できなければ新しい会話にはせず、人に知らせて届け物を outbox に残す。
- **段階**: 段 A(台帳と Wake / Sleep の操作)→ 段 B(送信・nudge・scheduler を Wake に通す)→ 段 C(job と Web UI)。ADR 0008 の段 1(agent)の後に、`internal/app/agent` の操作として足す。

## 状況(Context)

人の発言(2026-11-27): 待機している agent(削除保護しているものを含めて)を一度殺して、必要になったら叩き起こす運用をしてよいのでは。1 日に 2〜3 回しか叩かれないものは、いったん殺しておいて必要になったら起こす。

## 分析(main 71da126、2026-11-27)

### 1. 止める・戻すの部品はもう揃っている

- `agents.ClosePane` は pane を閉じて台帳を `stopped` にするが、`session_id`・`cwd`・`model`・`role`・`spawned_by` は消さない。
- `agent.revive`(`internal/app/agent/revive.go`、`life.go`)は台帳から kind・cwd・model・session を読み、`--resume <session>` で同じ会話に戻し、`--prompt` を最初の指示として送る(`FirstPrompt`)。cwd が無ければ止まる。
- `agent.restart` は「停止 + 同じ会話での復活」を安全条件つきで行う。

つまり **眠り = stop、起こす = revive(resume + 最初の指示)** で、新しく書く中身は少ない。足りないのは「誰が、いつ、どの権限で」だけ。

### 2. 今、止まっている agent に届けようとすると

| 経路 | 今の動き(止まっている宛先) |
|---|---|
| `tb send` → `message.Deliver` → `transport.Send` | `herdr agent get` が `agent_not_found` → 未送信で outbox に残る。`tb flush` まで届かない |
| nudge(`reminder/nudge.go`) | 「herdr にいない」で skip |
| scheduler のプロンプト job(`sched/tick.go` の `agentState`) | `TARGET が一意に解決できない` で失敗 |
| チケットの割り当て・claim | 担当名が入るだけ。知らせは nudge 任せ |
| 承認の結果 | 依頼者への送信(上と同じく outbox に残る) |

どの経路も最後は「宛先が herdr にいない」で止まる。**ここに 1 つの関数を挟めば全部の経路で起こせる**。scheduler のプロンプト job は、状態を `herdr agent list` で直接見てから `tb system-send` を呼ぶ(outbox を作らない)。状態を見る前に Wake を通すように直す。

### 3. 眠らせるとぶつかるもの

- **agent-shed の orphan**: 「親が running でない子」を止める候補にする。親が眠っただけで子が候補になってしまう。`sleeping` を `running` と同じに数える必要がある(多対多の親の設計でも同じ。親が眠っている・起きている途中(`waking`)であることは「親がいない」ではない)。
- **protect**: 今は「--force でも止めない」。眠りを protect が止めると、いちばん眠らせたい指揮役・相談役が眠れない。
- **killable の stale 判定**: `killable_session` と `session_id` を比べる。resume で session_id が変わる kind では、起こすたびに判定が無効になる(claude の `--resume` が同じ ID を保つかは要確認)。
- **max_running_agents**: 起こすと 1 つ増える。上限なら起こせない。

### 4. 起こすコスト(推測を含む)

- **時間**: プロセスの起動・MCP の接続・会話の読み込みで、数秒〜数十秒(要計測)。届け物はその分遅れる。1 日 2〜3 回の相手なら問題にならない。
- **トークン**: 長く待っていた agent は、プロンプトキャッシュの期限(既定で数分)をとうに過ぎている。動かしたままでも次の 1 回目は会話全体を読み直すので、**眠らせても増えない**(推測。同じ会話を resume したときの読み直しが、動いたままの 1 回目と同じ量かは要確認)。
- **失うもの**: pane の置き場所(tab・並び)、MCP の一時的な状態、画面のスクロール。置き場所は `agent_activity` の `tab_id` / `workspace_id` と、PR #285 の置き場所の指定で戻せる。

## 決定(案)

### 1. 台帳

- `agents.state` に `sleeping` と `waking` を足す(`running` / `sleeping` / `waking` / `stopped`)。`sleeping` の意味は「pane は無いが、仕組みが起こしてよい」。`waking` は「起こしている途中で、まだ届けられない」。
- `agent_ops.op` に `sleep` / `wake` を足す。誰が・何の届け物で起こしたか(`args` に outbox の ID など)を残す。
- 眠らせるときに置き場所(tab・workspace)を `agents` に残す。これは戻す先の手がかりで、起こすときにその workspace がまだあるかを確かめ、無ければ新しく作る。眠っている agent のために workspace を残しておく(消さない印を付ける)ことはしない(空の workspace が画面に残るため)。
- **pane の ID は眠りをまたいで持ち越さない**。herdr は閉じた pane の ID を別の pane に使い回しうるので、眠らせるときに `agents.pane_id` を空にする。`agent_activity` を `pane_id` で突き合わせている所(`agents/life.go` の stale 判定、Web UI の agents・notify)は、`session_id` での一致を先に見て、`pane_id` での一致は `running` の agent に限る。起こしたら `pane_id` を新しい値で書く(今の revive と同じ)。agent を指すときの鍵は名前のままで、送り先・呼び出し元の確かめは pane をその場で herdr から引き直す(今のまま)。
- agent ごとの **借用(lease)** を 1 行で持つ(表 `agent_leases`: 名前・持ち主・期限)。届け物・眠り・起こすの 3 つは、状態の確認から外への操作(送信、pane を閉じる、起動)が終わるまでを、この借用の中で行う。取るのは条件つきの INSERT / UPDATE(空いているか、期限が切れているときだけ)。

### 1a. 借用の決まり

- 借用を持つ操作の ctx の期限(ADR 0008 で herdr の呼び出しまで通した期限)は、借用の期限より短くする。期限を過ぎた持ち主は、herdr を呼ぶ前に止まる。
- herdr の子プロセスを期限で止めても、herdr の側で処理が続いている恐れがある(pane を閉じたかどうか分からない、など)。**結果が分からないまま借用が切れたときは、自動で引き継がない**。台帳の状態を `stopped` にし、`agent_ops` に「結果不明」を残して人に知らせる。届け物は outbox に残す。
- 借用を取れなかった届け物は outbox に queued で残す(`tb flush` で再送)。取れなかった眠りは、その回は取りやめる。

### 2. 眠らせる条件(job `agent-sleep`、既定は 5 分ごと)

全部満たすものだけ(借用を取ったあと、pane を閉じる直前に 1〜6 をすべてもう一度確かめる。判定のときから 1 つでも変わっていたら閉じず、次の周期で判定し直す。チケットの割り当てや承認の依頼は借用を使わずに書かれるので、確かめ直しは閉じる直前の 1 回にまとめる):

1. herdr の状態が `idle` か `done`。
2. 最後のプロンプト(`agent_activity.last_prompt_at` と `last_stop_at` の新しいほう)から `sleep_after` 分(設定 limits)たっている。既定は `0` で、`0` のあいだは誰も眠らせない(job も何もしない)。使いたい人だけが値を書く(目安は 120)。
3. 担当の `active` / `review` / `blocked` のチケットが無い。承認待ちの依頼(agent_ops・approvals の pending)を出していない。
4. `always-on` に当たらない。
5. kind が resume に対応している(`KindRequire(kind, "resume")`)。会話の session が台帳にある。閉じる直前の確かめ直しでは、session ID を herdr(`agent get` の `agent_session`)から取り直して台帳に書く。`/new` や `/clear` で会話が変わったあと、同期より先に眠らせても、古い会話を resume しないようにするため。
6. 自分の子(`spawned_by`)が動いていない(子からの報告を受ける親は起きておく)。

### 3. 起こす(`agent.Wake`)

- 呼ぶ場所: `transport.Send` の手前(`message.Deliver`・nudge・承認の結果・`tb flush` が通る)と、scheduler のプロンプト job。scheduler は `herdr agent list` で状態を見て、idle / done でなければ飛ばすので、**状態を見る前に** Wake を呼ぶ(宛先が sleeping なら、権限と delivery の判定を通してから起こし、起きたあとで状態を見る)。
- 起こすのは `state='sleeping'` の agent だけ。`stopped` は今までどおり起こさない(人や判定役が止めたものを勝手に戻さない)。
- 順番: delivery の判定(block / hold なら起こさない)→ 借用を取る → **枠の確保**(下)→ 台帳を `sleeping → waking` → `revive`(resume のみ)→ 届け物を最初の指示として送る → 台帳を `running`、outbox を sent にする → 借用を返す。
- **枠の確保**: `max_running_agents` の検査と、台帳を `waking` にする UPDATE を、1 つのトランザクション(SQLite の `BEGIN IMMEDIATE`。DB 全体で直列になる)で行う。`running` と `waking` を数えて上限なら確保せず、届け物を outbox に残す。別の agent への同時の Wake でも上限を越えない。**ふつうの起動(`agent.revive`・`agent.new`・`agent.spawn`)も、実際に起動する直前に同じ枠の確保を通す**ようにする(今は申請のときに数えるだけで、`ReviveContext` は数えずに running にしている)。これで、どの経路から起動しても上限を越えない。
- 同じ agent に同時に 2 つ届いたら、借用を取れたほうだけが起こす。もう一方と、`waking` の宛先への届け物は、送らずに outbox に queued で残す。起動に成功したら flush が古い順に届ける。
- 上限・借用を取れないときの扱いは経路ごとに今の決まりに合わせる:

| 経路 | 届かなかったとき |
|---|---|
| `tb send` / 返信 / 承認の結果 | outbox に queued で残し、`tb flush` で再送 |
| nudge | 今のまま取り下げる(`denied`)。古い催促を後から届けない |
| scheduler のプロンプト job | その回を飛ばす(`skipped_state`)。次の回に任せる |

### 4. 権限

- `agent:sleep:<名前>` と `agent:wake:<名前>` を操作名に足す(ADR 0007 の policy)。既定は、仕組み(scheduler の主体)と人に allow、agent からは deny。
- 起こすのは「届け物を送ってよい相手」に対してだけ起きる。送信の権限(`send:<種類>:<宛先>`)を通った届け物だけが起こせるので、起こすこと自体に別の承認は求めない。
- 眠りは revive の承認待ち(opGate)を通らない。人が承認して始めた agent を仕組みが一時的に寝かせて戻すだけで、新しい agent を作らないため。

### 5. protect と always-on

| 設定 | 意味 | 眠り |
|---|---|---|
| protect(変更) | 消さない・`--fresh` で会話を捨てない・人以外は stop しない | してよい |
| always-on(新規) | ずっと起きている(眠らせない) | しない |

~~指揮役(設定 projects の宛先になっている agent)は、always-on に書かなくても常に always-on とみなす(眠らせない)。~~ → 変更(2026-12-01): 固定の役割から決めない。眠らせない agent は、agent ごとに always-on で指定する(指定のしかたは段 C で決める)。既定の always-on は空。移行: 設定 `always-on` がまだ無いあいだは、今の protect の agent も always-on とみなす(何も変えなければ今の動きのまま)。 → 変更(2026-12-01、段 C): 常に起きている agent はいない前提にする(人の決定)。用があれば届け物がアプリから起こす。always-on は agent ごとに設定 `always-on`(形は protect と同じ)で書く任意の印で、既定は空。protect を always-on とみなす移行はしない(眠らせる job は `sleep_after` を人が 0 より大きくしたときだけ動くので、何も変えなければ今の動きのまま)。

### 6. 起こせなかったとき

- cwd が無い・session が見つからない・起動に失敗: 新しい会話にはしない。`state` を `stopped` にし(`waking` から戻す)、届け物は outbox に残し、人に知らせる(notify)。
- 上限: outbox に残すだけ(失敗にしない)。

### 7. 見せ方

- `tb agents` と Web UI で `sleeping` / `waking` を別に見せる(最後に起きた時刻、起こされた回数)。
- `tb agent-sleep <名前>` / `tb agent-wake <名前>`(人が手で)。名前は `tb agent <サブコマンド>` の決まりに合わせて実装時に決める。

## 段階

- 段 A: 台帳(`sleeping` / `waking`、op の追加、借用の表)、`agent.sleep` / `agent.wake` の操作(中身は Stop / Revive を呼ぶ)、agent-shed の orphan で `sleeping` と `waking` を親が居ると数える。
- 段 B: `message.Deliver`・nudge・scheduler を Wake に通す。2 重起動の防止。
- 段 C: job `agent-sleep`、`always-on` の設定と移行、Web UI。

各段で、眠りを使わない(job を入れない)なら今の動きが変わらないことを条件にする。

## 他の作業との関係

- **agent セット(ADR 0008 の上の入口)**: セットの起動で「起動するが最初は眠らせておく」を選べると、ワンコマンドで全員を立てても常駐は必要なものだけになる。セットは `agent.new` のあとに `agent.sleep` を呼ぶだけでよい。
- **多対多の親**: 「親が居るか」の判定は `running`・`sleeping`・`waking` のどれかで行う。子の報告が眠っている親に届くと、親が起きる。

## 追記(2026-12-01): herdr の復元・台帳の状態・起こす速さ

実機で、herdr のサーバーを再起動したときに多数の agent が一斉に起動し、メモリの空きが大きく減り、CPU が張り付き、常駐の監視ソフトまで重くなった。原因は tb の外にあり、この ADR の本文(2026-11-27)では扱っていなかった。

### 起きたこと

- herdr は、サーバーを再起動すると保存した `session.json` の pane を復元する。agent の pane には、公式の連携が報告した session があれば `claude --resume <id>` で会話ごと起動する(native agent session restore。既定で有効)。台帳の running だった agent が、ほぼ全部、数分のうちに起動した。
- 復元は 1 体ずつ間隔(`startup_per_agent_delay_ms`、既定 100 ms)を空けるだけで、数は絞れない。tb からは止められない。
- `[session] resume_agents_on_restore = false` にすると、レイアウトだけが戻り、各 pane は保存した作業ディレクトリのシェルになる。claude は起動しない。この設定で再起動して、claude の `--resume` のプロセスが 0 のままで、`herdr agent list` が空になり、台帳の running が 0 になることを確かめた。

つまり herdr の復元は、この ADR が作る「眠り」と同じ目的(使わない agent を動かさない)を、別の層で、全員に対して逆向きにやっていた。

### 決定(案)

1. **herdr の設定は、眠りを使うときだけ前提にする**: `sleep_after` が 0 で `agent-sleep` のジョブも無いあいだ(眠りを使わない)は、herdr の復元の設定に触れない。今の動き(再起動で台帳の running だった agent が復元される)を変えないという段の条件を守るため。眠りを使うとき(`sleep_after` が 0 より大きい、または `agent-sleep` のジョブがある)は `resume_agents_on_restore = false` を前提とし、`setup/check.sh` が `config.toml` を読んで、眠りを使うのに `true` か未設定なら警告する。tb は herdr の設定を書き換えない。眠りを使わなくても一斉復元を避けたい人は、同じ設定を自分で入れる(README に推奨として書く)。`false` のあいだ agent を起こすのは tb の `agent.Wake` だけにする。herdr の `startup_per_agent_delay_ms` は、`false` のあいだ効かないので扱わない。
2. **herdr の再起動で消えた agent は、既定では `stopped` のままにする。`sleeping` への自動の切り替えは、pane 単位の根拠があるときだけ、設定で選ぶ(段 A の同期で)**: 今の同期(`agents.syncRows`)は、台帳で running なのに herdr の一覧にいないものを `stopped` にする。`stopped` は「人や判定役が意図して止めた」を表すので、再起動で消えただけの agent をここに入れると、届け物があっても起きない。一方、`sleeping` にして届け物で起こすには、その pane が再起動の直前まで存在したことを確かめる必要がある。
   - **workspace の残存は根拠にしない**: 共有の workspace に別の pane が残っていると、人が agent の pane を閉じたあとでも workspace は残る。tb は、herdr の画面で人が閉じた pane を、その場では知らない。起動時刻が新しいことと workspace の残存だけでは、意図して閉じた agent を `sleeping` にしてしまう。
   - **既定は `stopped`**: 設定 `restart_marks_sleeping`(limits。既定 off)が off のあいだは、再起動で消えた agent も今までどおり `stopped` にする。眠りを使わないあいだは off 固定で、今の動きを変えない。
   - **on のとき**: 次の両方を確かめられた agent だけを `sleeping` にする。(a) herdr サーバーの起動時刻が、前回の同期の時刻より新しい。(b) 台帳の session_id(その agent の会話の ID)が、再起動の直前に herdr が保存していたレイアウトの agent 参照に含まれる(`session-snapshots/` のうち、起動時刻より前で最新のもの)。agent の参照は pane ごとに持たれるので、共有の workspace でも pane 単位で見分けられる。どちらかを確かめられなければ `stopped` にする。
   - **on でも残る隙間**: herdr のスナップショットが増えるのは最大で 15 分に 1 回なので、人が pane を閉じてから 15 分以内に再起動すると、スナップショットにはまだ pane が残っていて、`sleeping` と判定される。このときの害は、意図して閉じた agent に届け物が来ると起きること。許容できる人だけが on にする。許容できなければ off のままにして、`sleeping` にするのは人が `tb agent sleep` で行うものに限る。
   - **隙間に入る場合と、入らない場合**: tb 経由の停止(`tb agent stop`)と眠り(`tb agent sleep`)は台帳に直接書かれるので、この隙間に入らない。入るのは、herdr の画面や CLI で直接 pane を閉じた場合だけ。意図して止めるときは `tb agent stop` を使う、と運用に書く。害の上限は、その agent に、policy を通った届け物が来て、枠の確保(`max_running_agents`、空きメモリ、起こす速さ)も通ったときに、1 体起きること。起きた agent は idle のまま届け物を受けるだけで、人が `tb agent stop` で止め直せる。この隙間は消せない(tb は herdr の画面での pane 閉じを、その場では知らない)ので、on にする判断の材料として残す。
   - 眠りを使わないあいだ(`sleep_after` が 0 で、`agent-sleep` のジョブが無い)も、この同期は動かさない。今の動きが変わらないという段の条件を守る。
3. **起こす前にメモリを見る**: `agent.Wake` の枠の確保で、`max_running_agents` に加えて、空きメモリ率の下限(limits の `min_free_memory_pct`。agent を増やす経路ですでに実装済み)を検査する。足りなければ、上限のときと同じ経路別の扱い(3 の表)にして、失敗にしない。`min_free_memory_pct` は、空き率を読めないときは通す。読めない環境では件数の上限だけが効く。
4. **起こす速さに上限を置く**: limits に `wake_max_concurrent`(同時に `waking` にできる数。既定 2)と `wake_min_interval_sec`(直前の Wake の開始から次の開始までの最小の間隔。既定 5)を足す。超えたときの扱いは、`agent.Wake` の「上限・借用を取れないときの扱い」の表と同じ経路別にする。`tb send` / 返信 / 承認の結果は outbox に queued で残し、flush が古い順に起こす。nudge は取り下げる(`denied`)。scheduler のプロンプトはその回を飛ばす(`skipped_state`)。古い催促や予定済みプロンプトを、遅れて届けない。1 体の起動(MCP の接続と会話の読み込みを含む)の負荷が、常駐の監視ソフトの検査と重なって跳ねるのを、時間で均すため。数は多数の agent に対して一度に Wake が重なった場合の守りで、通常の 1 日 2〜3 回の起動には影響しない。
5. **tb は自分から全員を起こさない**: `agent.Wake` を呼ぶのは、届け物(`tb send`・返信・nudge・承認の結果・scheduler のプロンプト)があるときだけにする。「sleeping を全部起こす」操作は作らない。agent セットの起動(`agentset up`)は、今までどおり `max_running_agents` と枠の確保を通る。

### 段階への反映

- 段 A: 決定 2 の同期の判定を足す(`restart_marks_sleeping` は既定 off なので、入れても今の動きは変わらない)。`setup/check.sh` の検査(決定 1。眠りを使うときだけ警告する)も段 A で入れる。決定 2 の `restart_marks_sleeping` が on のときの判定(既定 off)も、段 A で入れる。
- 段 B: 決定 3 と 4(メモリの検査、同時数と間隔)を `agent.Wake` の枠の確保に入れる。
- 段 C は変わらない。

## 段 A で入れたもの(2026-12-01)

- 台帳: `agents.state` に `sleeping` / `waking`(スキーマ 032)。眠らせたときの置き場所(`sleep_workspace_id` / `sleep_tab_id`)、`slept_at` / `woke_at` / `wake_count`。`agent_ops.op` に `sleep` / `wake`。借用の表 `agent_leases`(`internal/agents/lease.go`。期限は `TB_AGENT_LEASE_SEC`、既定 300 秒。操作の ctx は借用の期限の 8 割。ただし借用の期限より少なくとも 1 秒短くし(例: 2 秒なら 1 秒)、それができない 1 秒以下では半分)。借用を DB に書けないときは、ほかの持ち主がいるのとは分けて失敗にする。
- 操作: `agent.sleep` / `agent.wake`(`internal/app/agent/sleep.go`)と `tb agent sleep <名前>` / `tb agent wake <名前> [--prompt P]`。権限は `agent:sleep:<名前>` / `agent:wake:<名前>`(既定の表は deny。人と `system:*` は通る。承認待ちには積まない)。
  - 眠らせるのは、動いていて idle / done で、kind が resume に対応し、session が分かる agent だけ。session は herdr から取り直して台帳に書く。protect は眠りを止めない。
  - 起こすのは `sleeping` だけ。借用 → 枠の確保(`max_running_agents` を `running` と `waking` で数え、`min_free_memory_pct` も見る。`BEGIN IMMEDIATE` の中で `sleeping → waking`)→ `--resume` で起動 → 最初の指示 → `running`。session・cwd が無い、起動に失敗したら新しい会話にはせず `stopped` にして人に知らせる(起動したが pane が人の操作を待っているときは、pane が残るので `running` にして人に知らせる)。上限なら `sleeping` のまま(終了コード 4)。止めてよいかの判定(killable とその理由・判定者・時刻・session)は付け直さない(`Register` / `ReviveAt` に `KillKeep` を渡す。起こしたあとの台帳の書き込みに失敗しても判定は失われない)。枠を数える前に同期し、起こす側が落ちて残った `waking` が実は動いていれば数えに入れる。
  - herdr を期限で止めて pane を閉じたか分からないときは、台帳を `stopped` にして人に知らせる(1a)。
- `pane_id` を眠りで空にし、`Killable` の stale 判定で `pane_id` の一致を見るのは `running` の agent だけにした。
- 同期(`agents.syncRows`)と `Register` は `waking` を `running` にしない。同期は借用を取らないので、一覧を読む前の時刻より後に眠った `sleeping` の行は、その一覧では変えない(閉じる前に読んだ古い一覧で `running` に戻さない)。
- 起こす側が途中で落ちて `waking` のまま残り、借用も切れた行は、同期が片付ける(一覧にいれば `running`、いなければ `stopped`。自動では起こし直さない)。枠の確保は、借用が切れていても `waking` を数える(落ちた側の agent が動いていることがあるため。片付けるのは同期で、起こす前に同期する)。`running` でない `sleeping` / `waking` は一覧にいなくても `stopped` にしない(今までどおり `running` だけを見る)。
- orphan(`tb agent shed`)は、親が `running` / `sleeping` / `waking` のどれかなら居るものとして数える。`tb agent list` は `sleeping` / `waking` も出す。動作中の数(上限の判定)は `waking` も数える。
- 段 A に入れなかったもの:
  - 起こす先の置き場所: 今は `agent.revive` と同じく専用の workspace に起こす(残した workspace / tab に戻すのは、herdr で既存の workspace に足す口を確かめてから)。
  - 追記の決定 1(`setup/check.sh` の `resume_agents_on_restore` の警告): 「眠りを使う」の判定に使う `sleep_after` と `agent-sleep` の job は段 C で入るので、段 C で一緒に入れる。
  - 追記の決定 2(`restart_marks_sleeping`): 「確認できていないこと」(herdr サーバーの起動時刻、`session-snapshots/` から pane ごとに session を引けるか)を実機で確かめるまで入れない。既定 off なので、入れないあいだも動きは今のまま。
  - ふつうの起動(`agent.revive`・`agent.new`・`agent.spawn`)を起動の直前に同じ枠の確保に通すこと: 段 B で `agent.Wake` を届け物の経路に通すときに一緒に入れる。

## 段 B で入れたもの(2026-12-01)

- 起こす場所は 1 か所: `transport.Send`(届け物がすべて最後に通る送信)の先頭で、kind が届け物(`send` / `approval` / `scheduler`)のときに `transport.Waker` を呼ぶ(中身は `internal/app/agent/wakehook.go`。`internal/app/agent` が入れる)。`send` は `tb send`・返信・`tb flush`・nudge(`message.Deliver` を通る)、`approval` は承認の結果、`scheduler` は scheduler のプロンプト(`tb system-send`)。ほかの kind(slash・compact・最初の指示・role・digest・alert など)は起こさない(今までどおり、いなければ届かない)。
  - 権限(`send:<種類>:<宛先>`)と delivery(block / hold)は、各経路が `transport.Send` を呼ぶ前に済ませているので、起こすのはそれを通った届け物だけ(決定 4)。起こすこと自体に別の承認は求めない。
  - 宛先が `sleeping`: 借用を取って起こし(`WakeContext`。主体は `system:wake`、`agent_ops` に op=wake を残す)、入力待ちになったら同じ届け物をふつうの送信で渡す(これが起きて最初の指示になる。文面・記録・確かめ方は動いている宛先への送信と同じで、`[from: tb / agent …]` を重ねず、最初の指示の 4000 字で切らない)。上限・起こす速さ・ほかの操作の途中なら送らない(`Busy`)。起こせない(会話に戻れない・起動の失敗)なら、段 A と同じく stopped にして人に知らせ、送らない(`Failed`)。起きたが入力待ちにならないときは `Busy`(動いているので送り直しで届く)。
  - 宛先が `waking`: 送らない(`Busy`)。2 重起動はしない(起こすのは借用を取れた 1 つだけ)。
  - 宛先が `running`: 届け物の借用(`deliver`。期限は `TB_AGENT_DELIVER_LEASE_SEC`(既定 30 秒)と、送り終えるまで(herdr の呼び出し 2 回。`HERDR_CALL_TIMEOUT_SEC` の 2 倍と少し)の長いほう。起こしたあとは入力待ちを待つ時間(`TB_SPAWN_READY_SEC`)も足す)を取ってから送る。待つのが長引いて借用が切れても、送る直前にもう一度取るので、閉じた pane には送らない(眠らせている途中なら `Busy`、眠り終えていれば起こし直す)。届け物どうしは借用を分け合い(今の同時送信の動きを変えない)、眠らせる・起こす操作が持っていれば送らない(`Busy`)。届け物の借用は返さず期限まで残す: 送った直後は herdr の状態がまだ idle のことがあるので、そのあいだ眠らせない。
  - `Busy` のときの扱いは経路の今の決まりのまま(3 の表): `tb send` / 返信は outbox に queued で残り `tb flush` で再送(flush が起こす)、nudge は取り下げ(`denied`)、scheduler はその回を飛ばす(`skipped_state`)。
- `tb send` は、herdr にいなくても台帳で `sleeping` / `waking` の宛先を受け付ける(`message.Dormant`)。`stopped` は今までどおり断る。
- nudge は、herdr にいない担当でも台帳で `sleeping` なら休んでいるものとして催促する(休んだ時間は `agent_activity` の会話で見る)。`waking` は飛ばす。
- scheduler のプロンプト型は、宛先が herdr の一覧にいなくても台帳で `sleeping` なら失敗にせず、`tb system-send` に回す(そこで起こす)。`waking` は状態 `waking` として `skipped_state`。
- 起こす速さの上限(追記の決定 4): limits に `wake_max_concurrent`(既定 2)と `wake_min_interval_sec`(既定 5)を足し、枠の確保(`ReserveWake`。`BEGIN IMMEDIATE` の中)で見る。間隔は台帳の `agents.wake_started_at`(スキーマ 033。確保のときに書く)の最新から測る。手で起こす(`tb agent wake`)も同じ。
- 段 B に入れなかったもの:
  - ふつうの起動(`agent.revive`・`agent.new`・`agent.spawn`)を起動の直前に同じ枠の確保に通すこと: まだ台帳に行の無い起動(new・spawn)の予約のしかたを決める必要があるので、別の PR にする。→ 下の「ふつうの起動の枠の確保」で入れた。
  - 承認の結果を outbox に残すこと: 今の承認の結果は outbox を通らずに送るので、起こせなかったときは今までどおり届かなかったことを残すだけ(送り直しは無い)。
  - 眠らせる job(`agent-sleep`)・always-on の指定・Web UI: 段 C。

## ふつうの起動の枠の確保(2026-12-01)

- 台帳への登録(`agent.Register`)が起動枠の確保を兼ねる。起動(`transport.SpawnAt`)の直前に呼び、動作中の数(`running` と `waking`。自分の行は除く)と空きメモリ(`min_free_memory_pct`)を、行を `running` にする書き込みと同じトランザクション(`BEGIN IMMEDIATE`)で確かめる。足りなければ台帳を何も変えずに終了コード 4。
  - 台帳にまだ行の無い起動(`agent.new`・`agent.spawn`・承認後の作成)は、この INSERT がそのまま予約になる(予約のための別の行や表は作らない)。起動に失敗したら今までどおり行を消す(new)か `stopped` にする(revive)ので、枠は戻る。
  - `ReserveWake` で確保済みの `waking` の行(起こす途中)は数え直さない。
  - 申請のとき・承認のときの `RefuseRunning` の検査はそのまま残す(早めに断るため)。確保はその後の最後の検査で、同時に起動しても上限を越えない。
  - 起こす速さの上限(`wake_max_concurrent`・`wake_min_interval_sec`)は、ふつうの起動には掛けない(人や agent セットが続けて作るのを止めないため。届け物で起こす経路だけに効く)。チームの上限(`team:<名前>` の `max_running_agents`)は今までどおり申請のときに見るだけ。
- アラートの解析役(`analyst-A<n>`)は、起動してから台帳に載せていたのを、載せて(確保して)から起動するように変えた。確保できなければ起動せず `queued` に戻す。

## 検討した代替案

- **ずっと動かしたまま(今のまま)**: 何も壊れないが、上限とメモリを食う。待ちの多い役割が増えるほど効く。
- **stop を流用し、止まっている agent はすべて自動で起こす**: 人や判定役が意図して止めたものまで戻ってしまう。`sleeping` を分ける。
- **起こすときに新しい会話で立て直す**: 役割の文書は読み直せるが、それまでの会話(何を頼まれ、何を返したか)を失う。protect の意味に反する。
- **agent が自分で眠る(`tb agent-sleep` を自分の pane から)**: 自分を止める操作は pane の中からはできない(ADR 0005 の状況と同じ)。仕組み側の job にする。

## 結果(Consequences)

- 良い: 待ちの多い agent が上限とメモリを使わない。保護している agent も会話を保ったまま眠れる。届け物の経路が 1 か所にまとまる。
- 悪い: 起きるまでの数秒〜数十秒、届け物が遅れる。起動の失敗という新しい失敗の形が増える(人に知らせる)。

## 人が決めること

1. ~~protect の意味を「消さない・会話を捨てない」に変え、眠らせない指定は always-on に分けてよいか~~ → 決定(2026-11-27): 分ける。
2. ~~`sleep_after` の既定~~ → 決定(2026-11-27): 既定は `0`(off)。眠らせたい人だけが値を書く。
3. ~~指揮役(設定 projects の宛先)を既定で always-on にするか~~ → 決定(2026-11-27): する。指揮役は書かなくても眠らせない。→ 変更(2026-12-01): 固定の役割(指揮役など)は #379 / #380 で外したので、役割から always-on を決めない。眠らせない agent は agent ごとに指定する(人が選んだ)。

4. herdr の再起動で消えた agent を自動で `sleeping` にするか(上の決定 2 の `restart_marks_sleeping`)。既定は off(`stopped` のまま。届け物があっても勝手には起きない)。on にすると、人が閉じてから 15 分以内の再起動で、意図して閉じた agent まで起こしうる。
5. `wake_max_concurrent`(既定 2)と `wake_min_interval_sec`(既定 5)の値。

## 確認できていないこと・推測

- claude の `--resume` が同じ session ID を保つか(killable の stale 判定と、台帳の session の更新に効く)。
- 起きるまでの時間(MCP の接続を含む)。借用の期限はこれより長くする必要がある。
- herdr が子プロセスを止められたあとも pane close / agent start を続けるか(続けるなら「結果不明」は人に回す、という今の決まりで足りる)。
- resume したときの会話の読み直しの量が、動いたままの 1 回目と同じか。
- codex / gemini の resume の対応(`KindSupports`)。対応していない kind は眠らせない。
- herdr サーバーの起動時刻の取り方。`herdr status server` は版と互換性しか出さない(起動時刻は出ない)。候補は、サーバーのプロセスの起動時刻(`ps`)、ソケットファイルの更新時刻、サーバーのログの `persist.restore` の行。どれが安定して使えるかを段 A の前に確かめる。
- 決定 2 の (b) の前提。`session-snapshots/` の中身から、agent の会話の ID(`agent_session` の値)を pane ごとに引けるか。人が pane を閉じたとき `session.json` から消えるか(ドキュメントは「通常の pane 閉じは `session.json` を更新する」と書くが、スナップショットは最大 15 分に 1 回)。確かめられなければ、`restart_marks_sleeping` は入れず、`stopped` のままにする。
- `resume_agents_on_restore = false` で復元されたシェルの pane に、あとから agent を起こしたときの pane の扱い(新しい pane を作るか、復元されたシェルを再利用するか)。
- 復元されたシェルだけの pane が、`tb agent-new` などで作る pane と並んで画面に残る。空の pane の片付けは、この ADR の範囲に入れるか。

## 段 C で入れたもの(2026-12-01)

前提(人の決定): 常に起きている agent はいない。用があれば届け物(段 B)がアプリから起こす。眠らせない印(always-on)は任意で、既定は空。

- limits に `sleep_after`(分。既定 0、0〜10080)。0 のあいだは誰も眠らせない(今の動きを変えない)。
- 設定 `always-on`(`tb config edit always-on`。`TB_ALWAYS_ON` / `always-on.conf`)。形と検査は protect と同じ(`<名前の glob>` / `role:<役割の glob>` [= 理由]、上から最初に一致した行)。眠らせる job だけが見る。人が `tb agent sleep <名前>` で眠らせるのは止めない。
- `tb agent sleep --idle [--dry-run|--apply]`(操作 `agent.sleep.idle`。既定は --dry-run)。決定 2 の 1〜6 で判定し、1 行 1 agent で `sleep` / `would-sleep` / `keep <名前>: <理由>` を出す。
  - 最後のやりとりは、会話の `agent_activity.last_prompt_at` / `last_stop_at` と、台帳の `woke_at` / `created_at` の新しいほう(起きた直後・作られた直後はプロンプトが無くても眠らせない)。
  - 担当のチケットは active / review / blocked の分類。承認待ちの依頼は `requests` の依頼者がその agent で、元の表(outbox / agent_ops)か cmd の状態が pending のもの。子は `spawned_by` と `agent_parents` の両方を見て、`running` / `waking` なら起きておく。
  - 借用を取ったあと pane を閉じる直前に、herdr から取り直した状態と会話で 1〜6 をもう一度確かめる(`sleepWith` の確かめ直し)。変わっていれば閉じず `keep`(次の周期で判定し直す)。
  - 門は `tb agent sleep` と同じ(人と仕組みは通る。agent は policy の `agent:sleep *` が allow のときだけ)。眠らせた agent ごとに `agent_ops` に op=sleep(args `{"idle":1}`)を残す。tb の台帳に無い(人が herdr で直接立てた)agent は触らない。
- job の例 `scheduler/jobs/agent-sleep.conf.example`(5 分ごとに `tb agent sleep --idle --apply`。ENABLED=0)。
- 追記の決定 1: `setup/check.sh` が、眠りを使う(`sleep_after` が 0 より大きいか、DB に job `agent-sleep` があって ENABLED=0 でない)ときだけ、herdr の `config.toml`(`$HERDR_CONFIG_TOML`、無ければ `${XDG_CONFIG_HOME:-~/.config}/herdr/config.toml`)の `[session] resume_agents_on_restore` が `false` でなければ warn を出す。tb は herdr の設定を書き換えない。
- 段 C に入れなかったもの: Web UI(`sleeping` / `waking` を別に見せる、最後に起きた時刻・起こされた回数、always-on の表示)は別の PR にする。
- Web UI(同日、別の PR): agent 一覧に「眠っている agent」の節(`sleeping` / `waking`、眠った時刻、最後に起きた時刻、起こされた回数、会話、always-on の印)と「起こす」ボタン、動いている agent に「眠らせる」ボタン。どちらも人として `agent.sleep` / `agent.wake` を呼ぶ(ほかのセッションは `tb agent sleep` / `wake`)。
