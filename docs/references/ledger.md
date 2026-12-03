# ledger との対応

[HikaruEgashira/ledger](https://github.com/HikaruEgashira/ledger)(2026-12-03 時点の main)から何を取り入れ、何を取り入れなかったかの記録。
ledger は「1 人の代わりに常駐して流れてくる仕事を片付ける agent」、herdrOrchestrator は「複数の agent を指揮官・チケット・承認でまとめる部品」で、根本の設計は違う。
取り入れるのは、どちらにも効く「1 件の仕事の進め方」と「人に何をいつ渡すか」の決まりを先にする。

ledger の進め方の文言の一部は [pstack](https://github.com/cursor/plugins/tree/main/pstack)(MIT, (c) 2026 Lauren Tan)由来で、ここでもその考え方を日本語に翻案して使っている。

## 取り入れたもの

| ledger | herdrOrchestrator | 変えたところ |
|---|---|---|
| `respond-tasks` の Progress todos(最初の todo を `目標:` で始める) | `roles/_common.md`「仕事の進め方」の 1 つめ | TaskCreate ではなく、最初の `tb comment --kind progress` に書く |
| `respond-tasks` の Done condition(自分の報告は証拠でない、読み戻す、measured / inferred / guess のラベル) | 同 2 つめ | `tb done` の前の確認に置き換えた |
| `policy.md` の「Any unknown is a closed gate」 | 同 3 つめ | |
| `respond-authored-prs` の ci_failed、Alerts の手順 3(原因の究明) | 同 4 つめ | AWS など個別の手順は外した |
| `human-decisions.md` の「取り消せる作業では人を待たない」「推奨を採用」 | 同 5 つめ | `tb approval check` の `ask` を、取り消せない操作と並ぶ「必ず聞く」条件にした(承認の規則は人が決めるので、そちらが優先) |
| `human-decisions.md` の Dispatch(閉じた問い、2〜4 案、`（推奨）`)と `policy.md` の human-only の理由 | 同 6 つめ | 理由コードは列挙せず文章にした。問いは `tb comment --kind question` で出す |
| `human-decisions.md` の Carrying out an answer | 同 7 つめ | |

## まだ取り入れていない候補

コードの変更が要るもの(ボール、選択式の問い、判断の蓄積、SHA 固定、doctor)は、別に ADR と PR で検討する。取り込み役は既存の仕組みの組み合わせで、利用例を足すだけで済む見込み。

- **外からチケットを作る役を、ペインと運用の形で決める**(人の提案、2026-12-03): 仕組み(チームの受付 `intake`、`tb team ask`、scheduler のプロンプト型 job、grants)はもうあるので、足りないのは置き場所と運用の決まり。ledger の「業務ツールごとに `SOURCE.md`(集め方 / 返し方)を置き、同期は読むだけで台帳に入れ、判断は後段の worker がする」形を、利用例(`setup/examples/`)として書くのが近い。
  - **置き場所**: 取り込み元ごとに 1 ペインの受付役(例 `intake-gh`、`intake-slack`)を、指揮官とは別のワークスペースに置く。見張り役と同じく軽いモデル(haiku)。preset に 1 行足すだけ。
  - **起こし方**: `scheduler/jobs/watch.conf.example` と同じプロンプト型の job で N 分おきに見回らせ、`SKIP_IF="working blocked"`。常駐させず、ADR 0010 の眠らせる仕組みに任せる。
  - **やってよいこと**: 外は読むだけ。見つけた依頼は `tb team ask <チーム>` で受付に入れる(チームの決定と割り振りは `intake` と lead)。元の URL を本文とラベルに入れ、入れる前に同じ URL のチケットが無いかを `tb list` で見る(重複を作らない)。外への返事はしない。要るなら下書き役に回す。
  - **権限**: grants は受付へのチケット作成と読み取りだけ。`send:task` やエージェントの操作は渡さない。受け取った外の文面はデータとして扱う(`_common.md` のとおり)。
  - **取り込み元の定義**: `setup/examples/intake/<元>.md` に「何を集めるか・何を除くか・どのチームに入れるか」を書き、受付役の役割の文面から参照する。
  - 入れるもの: 受付役の役割の例(`setup/examples/roles/intake.md`)、preset の行、job の例、取り込み元の例(GitHub のレビュー依頼など 1 つ)。コードの変更は要らない見込み。
- **ボール(誰の番か)をチケットに持たせる**: ledger は各項目を「自分の番 / 相手の番(期限つき)/ 人の判断待ち / 完了」で管理し、相手の番には `--follow-up` の期限を必ず付けて、期限が来たら queue がもう一度起こす。tb のチケットの状態と期限(`--due`、ADR 0003 のイベントと規則)に「相手待ちの再確認の期限」を足せば近いことができる。
- **人への問いを選択式にして Web UI で答える**: ledger の decide 画面は問いと 2〜4 案をボタンで出し、答えをその件の指示として worker に戻す。`dispatch` は推奨案の印か「推奨できない理由」が無いと拒む。tb の `question` を構造化(案・推奨)し、Web UI に回答の画面を足す形が考えられる。
- **人の答えを蓄積して次の判断に使う**: ledger は人の過去の答えを一般化して `logs/decision-memory.md` に貯め、同じ種類の問いは人に聞かずにその規則で決める(どの規則を使ったかを書く)。
- **判断を SHA に結びつける**: レビューの判断を base / head の SHA に固定し、head・CI・スレッドが変わったら判断を無効にする。PR を扱う役割(gate など)の決まりに入れられる。
- **完了を「マージ」ではなく「リリースして監視を通った」にする**: ledger の delivery lifecycle。herdr の範囲を超えるので、使う側の役割の文面で決める話。
- **doctor の原因一覧**: ledger の `skills/doctor/references/causes.md` のように、止まったときのよくある原因と直し方を一覧にしておく。`setup/check.sh` の出力から引けるようにすると良い。

## 取り入れなかったもの

- 業務ツール(Slack・Jira)を MCP でつなぐ `skills/sources/<name>/SOURCE.md`: herdr は外のツールとの同期を持たない。
- launchd での常駐と同期(herdr にはすでに scheduler がある)、Bun / TypeScript の実装そのもの。
- 1 人の名前で外へ返信する規則(`for` 付き task、keyword で拾った task の扱い): herdr の agent は人の名前で外に出ない前提。
