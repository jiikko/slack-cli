# 009 (bug): blocks を読めないとき、renderBlocks が警告を出さずに空の本文にする

起票日: 2026-12-15

## 概要

`internal/slack/blocks.go` の `renderBlocks` は、`blocks` を `[]block` として読めないとき（`json.Unmarshal` の失敗）に `""` を返し、警告も出さない。
`blocks` は外側の応答を読んだ時点で妥当な JSON なので、失敗するのは形が想定と違うとき（配列でない・`type` が文字列でない など）。
読めなかったことと「本文が空」を区別できないので、Slack 側の形が変わって読めなくなっても、空の本文が出るだけで気づけない。

## 詳細

呼び出し元は 2 つ（2026-12-15 に `git grep -n 'renderBlocks('` で数えた。テストを除く）。

| 呼び出し元 | 読めないときに出るもの |
|---|---|
| `internal/slack/types.go`:`Message.UnmarshalJSON`（bot の発言だけ） | `BlocksText` が空になり、`FullText` が `text` に戻る。`text` は通知用の要約しか入っていないことがある（同じファイルのコメントの 2026-11-24 の実測）ので、本文の大半が欠けたまま出る |
| `internal/slack/scheduled.go`:`ScheduledMessages`（予約投稿） | 下書きには `text` の欄が無い（2026-12-14 実測）ので、戻る先が無い。本文が空の予約として出る |

- 読めた blocks の中に知らない種類があっても、`renderBlock` の `default` が `[<type>]` を出すので、こちらは見える。黙るのは `blocks` の形が想定と違うときだけ
- 添付だけの予約など、`blocks` が空・無い場合に `""` を返すのは正しい。直すのは「あるのに読めない」場合だけ
- 再現の実例は持っていない（今の Slack の応答で読めなかったことは観測していない）

## 対応方針

- 読めなかったことを呼び出し元へ伝える。ただし `Message.UnmarshalJSON` は error を返せない（返すと bot の発言 1 件のために history / search の一覧全体の解析が落ちる。
  `84b4319 fix(slack): history の channel が文字列のメッセージで解析が落ちるのを直す` で避けた形）。
  また UnmarshalJSON には警告を書く先（io.Writer）が無い。なので `renderBlocks` は読めなかった印を返し、`Message` / `ScheduledMessage` に印を持たせて cmd が警告する形にする
  - 印の欄は `-json` の形を変えないよう `json:"-"` か `omitempty` にする（README の `-json` の出力の節）
  - `internal/slack` は stderr に直接は書かないが、注入した io.Writer に知らせる前例はある（`ChannelCache` の `notify`・`RetryBudget` の `notify`）。
    `ScheduledMessages` の側はこの形で知らせてもよい
- 1 件ごとに警告すると、一覧の全件が読めないときに溢れるので、件数をまとめて 1 行で出す（`~/.claude/rules/warn-log-on-unexpected-behavior.md`）
- テスト: 読めない blocks を返す fake で、警告が出ること・本文の扱い（history は `text` に戻る、予約投稿は空）を固める。実装から警告をわざと消して、テストが落ちることを確かめる

## 関連ファイル

- `internal/slack/blocks.go`（`renderBlocks`）
- `internal/slack/types.go`（`Message.UnmarshalJSON`・`FullText`）
- `internal/slack/scheduled.go`（`ScheduledMessages`）

## 本物の Slack で見つけた事実（2026-12-15、ubiregi。親のセッションが調べた）

- 自分との DM の予約投稿 Dr0CSQF17Y2G は、予約した直後は scheduled-messages で本文「test」と出た。2 分後には本文が空で出た
- drafts.list の生の応答では、この予約の blocks は `[{"type":"rich_text","block_id":"+tQYB","elements":[]}]` の 1 つだけだった
- `last_updated_client` は "Slack SSB Mac (Atom)"（デスクトップアプリ）で、`date_created` の 82 秒後（`last_updated_ts`）に書き換わっていた。
  デスクトップアプリの空の入力欄が下書きを上書きしたと見ているが、推測で確かめていない
- つまり「blocks を読めない」ではなく「blocks は読めて、本文が本当に空」の例。直す前の表示は、どちらも空白の列で見分けられなかった
- 本文が空のこの予約（`date_scheduled` 1797299700 = 10:55:00）は、10:56:04 の時点でも scheduled-messages に出ていた。自分との DM の history の直近 3 件に 10:55 の投稿は無かった。
  本文が空の予約は送られず、時刻を過ぎても送信済みにならずに残る

## 進捗

- [x] 読めなかった / 本文が空 / 本文がある、の 3 つを分ける
  - `renderBlocks` が `(text, ok)` を返す。ok が false なのは `[]block` として読めないときだけ（blocks が無い・`null`・`[]` は読めたもの）
  - `Message.BlocksUnreadable`（bot の発言だけ）・`ScheduledMessage.BlocksUnreadable`。`-json` では `blocks_unreadable: true` を読めなかったときだけ出す（`omitempty`）
- [x] 警告: cmd の `warnUnreadableMessages`（history・thread・search）と `warnUnreadableBlocks`（scheduled-messages）が、読めなかった件数を stderr に 1 行で出す
  （`cmd/slack/unreadable.go`）。`Message.UnmarshalJSON` は書く先を持たないので、印を持たせて cmd が数える形にした
- [x] 予約投稿の表の本文の列: 本文が空なら「（本文なし）」、読めなかったら「（本文を読めない）」。読めなかった予約は `-match` でも落とさない（照合できないため）
- [x] テスト: `internal/slack` の `TestBotMessageWithoutUsableBlocks`・`TestHumanMessageBlocksNeverUnreadable`・`TestMessageJSONBlocksUnreadable`・
  `TestScheduledMessagesSeparatesUnreadableFromEmpty`（実測の空の blocks を入れた）・`TestScheduledMessageJSONBlocksUnreadable`、
  cmd の `TestScheduledTextColumnSeparatesStates`・`TestWarnUnreadableBlocks`・`TestWarnUnreadableMessages`・`TestSelectScheduledKeepsUnreadable`・
  `TestBlocksFetchersWarnUnreadable`（本文を取る関数を構文木から数え、取った一覧を os.Stderr への警告に通しているかを見る）
- [x] 変異（`scripts/mutation_check.py`、この時点で 100 件中 100 件が赤）: 読めなくても読めたことにする / blocks の無い本文を読めなかったことにする / bot の発言で印を捨てる /
  宛先ごとの行で印を落とす / -json の omitempty を外す（発言・予約）/ 人の発言の blocks も読む / 本文が空・読めない予約に印を出さない / 0 件でも警告する /
  thread・search・scheduled で警告を外す / search の警告を -json のときだけ出す / 警告を stdout に出す / 取った一覧と別のものを警告に通す / 発言の警告で印を見ない / -match で読めなかった予約を落とす
- [x] 本物で確認（2026-12-15、読み取りだけ）: Dr0CSQF17Y2G が「（本文なし）」と出た。警告は出ず、`-json` に `blocks_unreadable` は付かなかった。
  読めない blocks は本物では作れないので、テストだけで確かめている。レビューの指摘を直した後に読み直したときは、Dr0CSQF17Y2G は一覧に出なくなっていた
  （消されたか、Slack が片付けたかは確かめていない）
- 敵対レビュー（2 本: ①壊す ②素通りと退行。読み取りのみ）で採って直したもの: `-match` で読めなかった予約が消える / 警告の件数の単位と文言が出力の形と合わない /
  警告の出し先と引数を検査していない / 発言の側の判定・予約の `-json` の形・人の発言の扱いにテストが無い / 変異の形が実際の退行と違う
- 敵対レビュー 2 周目（直した差分に。1 本）: P1 なし。採って直したもの: 警告の呼び出しが if・closure の中でも検査を通る
  （`TestBlocksFetchersWarnUnreadable` を関数の最上位の文に限った）/ history・thread の警告を外す変異が無い（thread の分を足した）
- 記録だけにしたもの（直していない）:
  - ブロックの 1 つでも欄の型が違うと、配列全体が読めない扱いになり、ほかのブロックの本文も捨てて text に戻る。実際の入力は観測していない（推測）。
    警告が出るので、前より気づける。ブロックごとに読む形にするのは、実際に起きてから
  - `TestBlocksFetchersWarnUnreadable` は `sess.Client.<メソッド>` の形の呼び出しだけを数える。Client を変数に取り出す・helper に切り出すと数えない（テストのコメントに書いた）
  - 同じテストは、取った一覧を別の名前で絞り込んでから警告する形・同じ名前に入れ直す形を見分けない（テストのコメントに書いた）
  - 予約投稿の警告の件数は宛先ごとの行で数える（宛先が 2 つの予約 1 件は「2 件」）。文言は「一覧のうち N 件」
  - 警告の文は出力の形で変えない（`-c` に本文の列が無いときも、表の扱いと `-json` の扱いを両方書いた同じ文を出す）
  - 本文がちょうど「（本文なし）」の予約は、TSV では空の予約と見分けられない（`-json` なら `text` で分かる）
  - `-match X -json | jq length` のように数えると、読めなかった予約も数に入る（読めなかった予約は落とさないため）
  - `-json` の出力を Message として読み戻すと、人の発言に付けた `blocks_unreadable` が残る。Slack の応答には無い欄なので実害は無い
- [x] 時刻を過ぎても送られていない予約（上の事実の最後）: stderr に件数だけを出す（ユーザー決定 2026-12-15。選択肢は「件数だけ警告」「日時の列に印」
  「選べる状態の列」「出さない」の 4 つ）。表と `-json` の形は変えない。`warnScheduled`（`cmd/slack/scheduled_messages.go`）が、読めなかった件数の警告と合わせて出す。
  予約の ID で数える（宛先が 2 つでも 1 件）。今の時刻は引数で受け、cmd は `time.Now()` を渡す（`TestBlocksFetchersWarnUnreadable` が配線を見る）。
  `TestWarnScheduled` は決まった時刻を渡す（ちょうど今の予約は数えない）。変異: 一覧を警告に通さない / 今の時刻を渡さない / 読めなかった件数を出さない /
  ちょうど今を数える / 宛先ごとの行で数える / 警告しない（変異は全体で 105 件中 105 件が赤）。本物では予約が 0 件で、この警告は出せていない（テストだけで確かめた）
  - 敵対レビュー（1 本）: P1 なし。採った指摘: `-match` で絞っても件数は全部で数える（help・README に書いた）。記録だけにしたもの:
    予約の時刻から送信済み（`is_sent`）になるまでに間があれば、その間に打つと送られる予約も数える（間の長さは測っていない。未確認のリスク。
    文言はユーザーの選んだもので、測っていない猶予の秒数は足さない）/ ID の無い予約が複数あると 1 件に数える（drafts.list が ID を欠く応答は観測していない）/
    配線は構文木で `time.Now()` を渡すことまでを見ていて、本物の経路で警告が出ることは通していない
