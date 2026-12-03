# 取り込み元: GitHub のレビュー依頼(github-review)

このファイルは例。写してリポジトリの外に置き、`project` などを自分の値に直す。取り込み役(collector)は、このファイルに書かれたことだけをする。

- 元の名前(ラベル `from-<名前>` と `--ref <名前>=URL` に使う): `gh`
- 入れる project: `review`(チームを使うなら、その project かラベル `from-gh` を `intake` の条件にしたチームが受け取る)

## 集め方

自分宛てのレビュー依頼で、開いているもの:

```sh
tb gh search prs --review-requested=@me --state=open --json url,title,repository,author,updatedAt,isDraft --limit 50
```

## 除くもの

- draft(`isDraft` が true)
- 作者が bot(`author.login` が `[bot]` で終わる。例: dependabot・renovate)。入れたいなら、この行を消す
- すでに同じ URL のチケットがあるもの(役割の文面のとおり)

## チケットにするとき

- 題: `レビュー依頼: <repository.nameWithOwner>#<番号> <title>`
- 説明: 作者・依頼された日時(`updatedAt`)・PR の題を 2〜3 行。本文は写さない
- 種別 `task`、優先度は付けない(受け取った側が決める)
