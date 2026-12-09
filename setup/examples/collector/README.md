# setup/examples/collector — 外から仕事を拾ってチケットにする「取り込み役」のツールセット

使いたい人だけが入れる、任意の一式。tb のコードには手を入れず、すでにある部品(チケットの `--ref`、チームの受付 `intake`、scheduler のプロンプト型 job、policy)を組み合わせるだけ。
入れなければ何も起きない。考え方は [HikaruEgashira/ledger](https://github.com/HikaruEgashira/ledger) の同期(`sync-tasks` と `skills/sources/<name>/SOURCE.md`)を元にしている(`docs/references/ledger.md`)。

```
GitHub・チャット・課題管理など(外)
        │  読むだけ(N 分おき。scheduler の job が起こす)
        ▼
 取り込み役 collector-<元>(軽いモデル、1 ペイン)
        │  tb add -p <project> --ref <元の URL> -l from-<元>
        ▼
 チケット ──(チームの intake の条件でチームが決まる)──▶ lead / 指揮官が割り振る
```

## 中身

| ファイル | 中身 |
|---|---|
| `role.md` | 取り込み役の役割の文面。`tb role-write collector --shared < role.md` で DB に入れる |
| `sources/<元>.md` | 取り込み元ごとの定義(何を集め、何を除き、どの project に入れるか)。`github-review.md`(自分宛てのレビュー依頼)を同梱。元を足すときはこれを写して書く |
| `preset.conf` | ペインを並べる preset の行(既存の preset に足す) |
| `job.conf.example` | 見回りを頼む scheduler の job(`tb job set` で DB に入れる) |

## 置き場所

- 取り込み元 1 つにつき 1 ペイン。名前は `collector-<元>`(例 `collector-gh`)。`map.conf` に `collector* = collector` を足すと、名前で役割が決まる。
- 指揮官とは別のワークスペースに置く(取り込み役の出力で指揮官の画面が流れないように)。モデルは haiku で足りる。
- 常駐させない。job が N 分おきに起こし、終われば ADR 0010 の仕組みで眠ってよい。

## 入れ方(書く前に人の承認を取る。setup agent に頼めば順に聞いてくれる)

1. 役割: `bash taskboard/bin/tb role-write collector --shared < setup/examples/collector/role.md`、`map.conf` に `collector* = collector`
2. 取り込み元の定義: `sources/github-review.md` を元に、入れる project 名などを直してリポジトリの外(例 `~/.config/herdr/collector/github-review.md`)に置く。agent が書き換えられない場所にする
3. チームを使っているなら、受け取るチームの `intake` に `label:from-gh` などの条件を足す(`tb team set <チーム>`)。使っていなければ、project の担当(`projects` の宛先)に届く
4. 設定 `labels` でラベルを絞っているなら `from-gh` を足す
5. preset に `preset.conf` の行を足し、`./herdr-up.sh <preset>` でペインを作る
6. `job.conf.example` を写してパスを直し、`tb job set collector-gh < <写したファイル>` で入れる
7. 確かめる: `tb agent can collector-gh send:task <誰か>` と `tb agent can collector-gh gh:comment <owner/repo>` が allow でないこと。`tb job run collector-gh` で 1 回動かし、`tb list -l from-gh` にチケットができるのを見る

## 権限

既定の表のままで要るものは足りる(`tb add` / `tb list` / `tb show` は allow、`tb gh search` などの読み取りは allow)。締めたいときは policy に足す(役割 `@collector` の行)。

```
@collector send:task * = deny          # 仕事を agent に直接頼まない(チケットを作るまで)
@collector cmd:ticket:update * = deny  # 作ったあとのチケットは触らない
@collector gh:comment * = deny         # 外へ書かない
```

## 運用

- 取り込み役は**拾うだけ**。中身の判断・返事・割り振りはしない。判断は受け取ったチームの lead / worker がする。
- 拾った件の重複は、チケットの `refs` の URL で見分ける(`tb list -l from-<元> --json` の `refs[].url`)。同じ URL は 2 度作らない。
- 外への返事が要る件は、受け取った側が下書き役(drafter)を使う。取り込み役から外へは書かない。
- 拾いすぎ・拾い漏れは、`sources/<元>.md` の「除くもの」「集めるもの」を人が直して調整する。
- やめるときは job を止め(`tb job` で無効に)、ペインを止める。作ったチケットはそのまま残る。
