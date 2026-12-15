# slack-cli

Chrome にログイン済みの Slack セッションを流用して、**設定した 1 つのワークスペースだけ**を
コマンドラインから読むための CLI。API トークンを自分で発行・管理する必要はない。

[esa-cli](https://github.com/jiikko/esa-cli) と同じ操作感（TSV / `-json` / `config` / `setup`）。

> **このツールは読み取り専用です。** メッセージの投稿・編集・削除、リアクション、
> ファイルアップロード、チャンネル作成など、副作用のある操作は一切実装していません。

```console
$ slack channels -name dev
→ workspace: acme (Acme Inc / alice)
id          name          private  members  topic
C0123456789 #dev          false    42       開発の雑談
C0123456790 #dev-release  false    18       リリース連絡

$ slack search -in dev -n 5 'デプロイ 失敗'
$ slack history '#dev' -n 100
$ slack thread '#dev' 1725000000.123456
$ slack users -name tanaka
$ slack whoami
```

## インストール

```sh
# Homebrew
brew install jiikko/tap/chrome-slack-cli

# go install
go install github.com/jiikko/slack-cli/cmd/slack@latest

# 手動ビルド（cgo 不要）
CGO_ENABLED=0 go build -o slack ./cmd/slack
```

macOS 専用。Chrome（Google Chrome）専用。

> **formula 名が `chrome-slack-cli` なのは意図的です。** `slack-cli` は Homebrew 公式 cask
> （Slack 社の [Slack CLI](https://docs.slack.dev/tools/slack-cli/)）と衝突するため、別名にしてあります。
> インストールされるコマンド名は `slack` です。
>
> formula の正本は [jiikko/homebrew-tap](https://github.com/jiikko/homebrew-tap) の
> `Formula/chrome-slack-cli.rb` **のみ**です（このリポジトリには写しを置きません。
> 2 箇所に同じものがあると、片方だけ直したときに静かにずれるため）。

## セットアップ

```sh
slack setup          # 対話式（ワークスペースとプロファイルを選んで保存）
# または
slack config init    # 自動検出して保存（候補が 1 つなら確認なしで確定）
slack config         # 現在の設定と、その出所を表示
```

初回は macOS の Keychain 許可ダイアログが出る。**「常に許可」**を選ぶと以後は出ない。
ターミナルに「フルディスクアクセス」が必要な場合がある
（システム設定 → プライバシーとセキュリティ → フルディスクアクセス）。

### 設定ファイル

共通の設定は `$XDG_CONFIG_HOME/slack-cli/config.yml`（未設定なら `~/.config/slack-cli/config.yml`）。

```yaml
workspace: acme       # 必須。https://<workspace>.slack.com の <workspace>
profile: auto         # Chrome プロファイル名。auto で自動検出
default_count: 20     # 検索・取得の既定件数
```

**カレントディレクトリに `.slack-cli.yml` があれば読み込まれ、書いてあるキーが config.yml より優先される。**
ディレクトリごとに別のワークスペースを読みたいときに使う。

```yaml
# ./.slack-cli.yml — このディレクトリでだけ other を読む（profile / default_count は config.yml の値のまま）
workspace: other
```

- 見るのはカレントディレクトリだけ（親ディレクトリはさかのぼらない）
- キーごとに上書きする。書いていないキーは config.yml の値になる。書式は config.yml と同じ
- `slack config set -local <key> <値>` で書ける（指定したキーだけを書く。ファイルを書き直すので手で書いたコメントは消える）。
  `slack config path -local` でパスを出す
- workspace / profile がローカル設定で決まったときは stderr に 1 行（`ローカル設定 … を使用: workspace=…`）出る。
  stdout（`-json` を含む）には出さない。default_count だけのときは出ない
- シンボリックリンク・自分以外が所有・グループか他人が書き込めるファイル、およびグループか他人が書き込める
  ディレクトリ（`/tmp` 直下など）に置かれたものは無視する（警告を出す）
- 自分のファイルなのに読めない・YAML として壊れているときは、help 以外のコマンドは止まる
  （ローカル設定を捨てて config.yml の値で動くことはしない）
- `slack setup` / `slack config init` は config.yml に保存する（`-local` は無い）。ローカル設定の値は初期値に使わない
  （cd した先の `.slack-cli.yml` の値が config.yml に書き写されないように）

優先順位は **コマンドラインフラグ > 環境変数 > `.slack-cli.yml` > config.yml > 既定値**。
環境変数は `SLACK_CLI_WORKSPACE` / `SLACK_CLI_CHROME_PROFILE` / `SLACK_CLI_TOKEN`。
`slack config` で、各値がどのファイル（またはどの環境変数）から来たかを確認できる。

> `workspace` は `team` という別名でも読める。保存時は `workspace` に正規化される。
> **資格情報（cookie / トークン）は config.yml / `.slack-cli.yml` に保存しない**（保存するキーも用意していない）。

## コマンド

| コマンド | 内容 | Slack API |
|---|---|---|
| `slack search <クエリ>` | メッセージ検索 | `search.messages` |
| `slack channels` | チャンネル一覧 | `conversations.list` |
| `slack history <channel>` | チャンネルのメッセージ | `conversations.history` |
| `slack thread <channel> <ts>` | スレッドの返信 | `conversations.replies` |
| `slack file <ファイルID>` | 添付ファイルを落とす | `files.info`（+ `files.slack.com` から取得） |
| `slack users` | ユーザー一覧 | `users.list` |
| `slack scheduled-messages` | 自分の予約投稿（「予約済み」）の一覧（読み取りだけ） | `drafts.list`（+ 宛先ごとに `conversations.info`） |
| `slack whoami` | 接続中のユーザー/ワークスペース | `auth.test` |
| `slack config` / `slack setup` | 設定 | （通信なし / 確認の 1 回のみ） |

`slack --help` は概要とサブコマンドの一覧だけ。オプション・共通フラグ（`-workspace` / `-profile` / `-token` / `-json`）・終了コード・
安全のための制約の詳細は `slack <コマンド> --help` に出る。

出力は既定で TSV。`-c` / `-columns` で列を選び、`-no-header` でヘッダを抑制できるので、
`awk -F'\t'` や `cut` にそのまま流せる。`-json` は機械可読な JSON。

```sh
slack search -no-header -c permalink 'キーワード' | head -20
slack channels -json | jq -r '.[] | select(.is_private) | .name'
```

bot の発言は、本文を blocks（見出し・箇条書きなどの部品）に入れ、API の `text` には通知用の要約しか入れないことがある。
そのため bot の発言（`bot_id` があるもの）は blocks を平文に組み立て、TSV の `text` 列にはそちらを出す。
`-json` では API の `text` をそのまま残し、組み立てた本文を `blocks_text` に入れる（人の発言には付かない）。
画面に出る本文を読むなら `.blocks_text // .text`。
blocks の形が想定と違って読めなかった発言は、`text` で出し、stderr に件数の警告を出す（`-json` では `blocks_unreadable: true` が付く）。

```sh
slack thread -json C0123456789 1725000000.123456 | jq -r '.[] | .blocks_text // .text'
```

リアクションは `history` と `thread` で取れる。TSV では `-c` に `reactions` を足すと `:絵文字の名前:x数` が並ぶ
（指定しないときの列には入らない）。`-json` では `reactions` に、絵文字の名前（`name`）・数（`count`）・押した人のユーザー ID
（`users`）が入る（リアクションの無い発言には欄が無い）。人数は `count` を読む（`users` の長さと一致するとは限らない）。
`search` は Slack の検索 API がリアクションを返さないので、`search -c reactions` は使い方の誤り（終了コード 2）になる。

```sh
slack thread -c ts,user,reactions,text C0123456789 1725000000.123456
slack thread -json C0123456789 1725000000.123456 | jq -c '.[] | select(.reactions) | {ts, reactions}'
```

添付ファイルは `history` / `thread` / `search` で取れる。TSV では `-c` に `files` を足すと `名前 (ファイルID)` が並ぶ
（指定しないときの列には入らない）。`-json` では `files` に、ID・名前・種類・大きさ・`mode`・URL などが入る（添付の無い発言には欄が無い）。
ファイルそのものは `slack file <ファイルID>` で落とす。

- `-o` を付けないと、カレントディレクトリに `ファイルID.拡張子` の名前で書く。Slack で付いた名前は他の人が付けたもので、
  そのままは使わない（`CLAUDE.md` のような、別の道具が読みに来る名前にもできるため）。元の名前は stderr に出る
- `-o <パス>` で書き出す先を、`-o <ディレクトリ>` でその中に書くことを、`-o -` で stdout に書くことを指定する（stdout が端末なら止める）
- 既にあるファイルは上書きしない。一時ファイルに書き、大きさが `files.info` の `size` と一致したときだけ名前を付ける
  （ハードリンクで付けるので、FAT・exFAT などハードリンクを作れない場所には書けない）。書いたファイルの権限は 0600
- 落とせるのは Slack に置かれたファイル（`mode` が `hosted`）だけ

```sh
slack thread -c ts,user,files C0123456789 1725000000.123456
slack file F0123456789
slack file -o - F0123456789 | file -
```

`slack scheduled-messages` は、Slack の「予約済み」に出る予約投稿（その時刻に自分の名前で投稿されるメッセージ）を、
投稿される日時の古い順に日本時間で一覧する。宛先はチャンネル名か DM の相手で出す。登録と取り消しはしない（Slack の画面で行う）。

- 公開の `chat.scheduledMessages.list` は、この CLI の認証（Chrome のログインのトークン）では断られる（`not_allowed_token_type`）。
  そこで、ブラウザの Slack と同じ `drafts.list` から予約日時のあるものを選ぶ
- `drafts.list` は公開ドキュメントに無いメソッドで、Slack 側の変更で読めなくなることがある
- リマインダー（Slackbot が知らせるもの）は出ない
- 本文の列は、本文が空の予約を「（本文なし）」、blocks を読めなかった予約を「（本文を読めない）」と出す（読めなかったときは stderr にも件数の警告を出す）。
  `-json` では `text` を空のまま、読めなかった予約にだけ `blocks_unreadable: true` を付ける。読めなかった予約は `-match` でも落とさない
- 時刻を過ぎても送られていない予約があれば、その数を stderr に出す（表と `-json` の形は変えない。`-match` に関わらず、取れた予約の全部で数える）。本文が空の予約は送られず、時刻を過ぎても残ることがある

```sh
slack scheduled-messages
slack scheduled-messages -match 定例 -c datetime,channel,thread,text
```

検索クエリは Slack の検索構文をそのまま透過する（`in:` / `from:` / `before:` / `after:` / `has:` など）。
`-in` / `-from` は `in:#channel` / `from:@user` を付けるショートカット。

終了コードは `0` 成功 / `1` 実行時エラー（認証切れ・ネットワーク等）/ `2` 使い方の誤り。

**チャンネル一覧は 1 時間キャッシュする。** 大きなワークスペースでは `conversations.list` の全件取得が重く
（約 3500 チャンネルで約 18 リクエスト）、続けて取ると Slack のレート制限に当たるため。

- `slack channels`（全件）の結果を `-types`・ユーザーごとに保存し、1 時間以内の 2 回目はそれを返す（stderr に「何分前に取得したか」が出る）
- `slack history '#name'` / `slack thread '#name' …` は、キャッシュに名前があればその ID を `conversations.info` で確かめてから使う
  （改名・名前の再利用で別のチャンネルを読まないように。合わなければ今どおり API で探す）
- `-refresh` でキャッシュを使わずに取り直す。途中で失敗した・打ち切られた・`-n` で止めた取得は保存しない
- `num_members` / トピック / `is_member` は最大 1 時間古いことがある
- 置き場所は `$XDG_CONFIG_HOME/slack-cli/cache/`（未設定なら `~/.config/slack-cli/cache/`。ファイル 0600）

レート制限（429）に当たったときは、Slack が返す `Retry-After`（秒）だけ待って続きを取る（1 回 60 秒・1 リクエスト 3 回・合計 180 秒まで。
待つときは stderr に 1 行出る）。上限を超えたら取れた分を出して終了コード 1 で終わる。

## 仕組み（認証）

Slack の内部 API を叩くには 2 つの資格情報が要る。どちらも Chrome から自動で取り出す。

| 資格情報 | 形式 | 取得元 |
|---|---|---|
| セッションクッキー | `d=xoxd-…` | Chrome の暗号化 Cookie DB を Keychain 経由で復号 |
| API トークン | `xoxc-…` | Chrome の Local Storage (leveldb) |

- Cookie の復号・一時コピーの後始末・プロファイルの列挙は、esa-cli / newrelic-nrql-cli と共有する
  [`github.com/jiikko/dotfiles/src/chromecookie`](https://github.com/jiikko/dotfiles/tree/master/src/chromecookie) が持つ。
  **直すときはあちらを直し**、`go get github.com/jiikko/dotfiles/src/chromecookie@master` で取り込み直す（tag は打たない）。
- Cookie の復号は PBKDF2-HMAC-SHA1（salt=`saltysalt` / 1003 回 / 16 バイト）→ AES-128-CBC（IV = 空白 16 バイト）。
  Chrome の `meta.version >= 24` では復号結果の先頭 32 バイトが `SHA256(host_key)` であることを照合してから落とす
  （一致しなければ復号失敗。鍵違いのゴミを cookie として使わない）。
- トークンが leveldb の圧縮ブロックに入っていて取り出せないことがある。その場合は
  **Chrome を完全に終了（cmd+Q）してから**再実行するか、`-token xoxc-…` で明示指定する。

## 安全のための制約

このツールは「任意のワークスペースを自分のアカウントで読む」用途を想定しているため、
事故を**構造で**防ぐようにしてある。

1. **ワークスペース限定** — 接続先ホストは `config` の `workspace` から組み立てた
   `https://<workspace>.slack.com` に固定。抽出したトークンは `auth.test` の結果が
   その workspace と一致したものだけを採用し、一致しなければ停止する。
   `-token` で明示指定したトークンも同じ検証を通る（フラグ 1 つで無効化できない）。
   リダイレクトは一切追わない。
   **例外はファイルの取得（`slack file`）だけ**で、`https://files.slack.com` に `d` cookie を送る（ワークスペースのホストで
   ファイルを頼むと files.slack.com へリダイレクトされるため）。送るのは cookie だけでトークンは送らない。URL は利用者から受け取らず、
   `files.info` が返した `url_private_download` のうち、パスが `/files-pri/<auth.test の team_id>-<指定したファイル ID>/` で始まるものだけを使う
   （`d` cookie はブラウザでサインインしている全ワークスペースで共有されるので、ワークスペースの限定はこのチーム ID の照合が担う）。
   cookie は files.slack.com 宛てで選び直す（ブラウザが files.slack.com に送る cookie と同じものを送る）。
   Slack Connect で他の組織が共有したファイルは、URL のチーム ID が違うはずなので落とせない（未確認）。
   「設定した workspace」にはローカル設定（`.slack-cli.yml`）も含まれる。clone した repo などに置かれた
   `.slack-cli.yml` で、読む対象のワークスペースや使う Chrome プロファイルは変わりうる（接続先が
   `*.slack.com` の外へ出ることはない）。通知は stderr の 1 行だけで、ディレクトリを信頼するかの確認は無い。
2. **読み取り専用 allowlist** — 呼べるメソッドは型で閉じてあり、allowlist 外は
   **呼び出しコードがコンパイルできない**。加えて送信直前にも名前を突き合わせる。
3. **資格情報を残さない** — cookie / トークンの生値は表示も保存もしない（表示はマスクのみ）。
   Chrome のデータは作業領域（`~/Library/Caches/slack-cli/extract`、0700）へコピーしてから読むが、
   そのコピーは ①`defer` ②シグナル（Ctrl-C / Ctrl-\ 等）③次回起動時の掃除、の 3 経路で必ず削除する。
   削除はいずれも「検証済みの作業領域を開いたディレクトリ fd」経由で行い、パス文字列を
   `os.RemoveAll` に渡さない（途中がシンボリックリンクに差し替えられていた場合にリンク先を消すため）。
   `$TMPDIR` は使わない（呼び出し側が場所を動かせるうえ、未設定時の `/tmp` は誰でも書ける）。
   作業領域（とその親）がシンボリックリンク・他人の所有・group / other に権限がある状態なら使わずに止める。
   ディスクに残すのは、設定ファイル・自動検出したプロファイル名・チャンネル一覧のキャッシュ（プライベートチャンネルの名前と
   トピックを含む。`~/.config/slack-cli/cache/`、0600）だけで、cookie / トークンは入れない。
   `slack file` は落としている間、書き出す先と同じディレクトリに一時ファイル（`.slack-file-<ID>-*.part`）を置き、
   失敗したら消す。Ctrl-C などのシグナルで止めたときは残るので、手で消す（シグナルの後片付けは Chrome の一時コピーだけを対象にする）。
4. **TSV の無害化** — メッセージ本文のタブ・改行は空白に潰し、制御文字（ESC 等）は落とす。

いずれもテストで固定してあり、それぞれの防御を外す変異を当てて赤くなることを確認している。

### 運用上の注意

- `d` cookie は**なりすましログインが可能な資格情報**。ファイル・ログ・シェル履歴に残さないこと。
- 組織のワークスペースで使う場合は、その組織のポリシーと Slack の利用規約に反しない範囲で使うこと
  （自分のアカウントで読める範囲の自動化が前提）。
- `-token` で渡す場合、シェル履歴とプロセス一覧に載る。`SLACK_CLI_TOKEN` 環境変数の方が安全。

## 開発

```sh
go test ./...                              # 単体テスト
go vet ./...
CGO_ENABLED=0 go build -o slack ./cmd/slack

python3 scripts/mutation_check.py          # 安全装置の変異検証（テストが実際に効いているか）
python3 scripts/mutation_check.py --list   # 当てる変異の一覧
```

`scripts/mutation_check.py` は、安全装置（ワークスペース限定 / allowlist / 無害化 / Local Storage の読み取り）を
壊す変異を 1 つずつ当てて、対応するテストが赤くなることを確かめる。後始末（3 経路の削除）と Cookie の復号の変異は
chromecookie 側の `mutation_check.py` にある。
**安全装置かそのテストを触ったら必ず走らせること**（green は「正しい」ではなく
「その書き方では壊せなかった」でしかないため）。作業ツリーは触らず、コピーに対して変異を当てる。

構成:

```
cmd/slack/              サブコマンド分岐・フラグ・出力
internal/auth/          d cookie の選択 / xoxc 抽出 / ワークスペース検出（Cookie 復号と後始末は chromecookie に委譲）
internal/slack/         HTTP クライアント（allowlist・ワークスペース限定）/ API ラッパ / 接続解決
internal/config/        config.yml / .slack-cli.yml の読み書きと優先順位解決
internal/output/        TSV / JSON 整形
```

## リリース

0. `git fetch --tags` して `git tag --sort=-v:refname | head -3` で最新の版を確かめてから次の版を決める（別の作業が先に出していることがある）
1. `main` の CI が緑であることを確かめてから tag を打つ（`git tag -a vX.Y.Z -m "..." && git push origin vX.Y.Z`）
2. `curl -sL https://github.com/jiikko/slack-cli/archive/refs/tags/vX.Y.Z.tar.gz | shasum -a 256` の値で、
   [jiikko/homebrew-tap](https://github.com/jiikko/homebrew-tap) の `Formula/chrome-slack-cli.rb` の `url` と `sha256` を更新して push する
3. **手元で入れ直して疎通を確かめる**（tag・tap・ソースからのビルドのどれかが壊れていても、ここまで来ないと分からない）

```sh
brew update
brew uninstall jiikko/tap/chrome-slack-cli
brew install jiikko/tap/chrome-slack-cli
readlink -f "$(command -v slack)"   # 新しい版の Cellar を指しているか
slack whoami                        # 認証（Keychain → d cookie / xoxc）とワークスペースの確認
slack channels | wc -l               # API を実際に叩く読み取り
ls ~/Library/Caches/slack-cli/extract   # 空であること（Cookie DB の一時コピーが残っていない）
```

## ライセンス

MIT
