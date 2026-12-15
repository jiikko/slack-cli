package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"sort"
	"time"

	"github.com/jiikko/slack-cli/internal/config"
	"github.com/jiikko/slack-cli/internal/output"
	"github.com/jiikko/slack-cli/internal/slack"
)

// 🚨 scheduled-messages は読み取りだけ。予約の登録・取り消しは Slack の画面で行う（この CLI は書き込まない）。

const scheduledHelp = `slack scheduled-messages - 自分の予約投稿（Slack の「予約済み」）を一覧する（drafts.list）

使い方:
  slack scheduled-messages [オプション]

  読み取りだけ（予約の登録・取り消しはしない。Slack の画面で行う）。日時は日本時間で出す。
  その時刻に自分の名前で投稿される予約を、投稿される日時の古い順に出す。宛先が複数ある予約は宛先ごとに 1 行。
  リマインダー（Slackbot が知らせるもの）は出さない。下書き・送信済み・取り消したものも出さない。
  drafts.list は Slack の公開ドキュメントに無いメソッドで、Slack 側の変更で読めなくなることがある。

オプション:
  -match <文字列>      本文に含む（大文字小文字を区別しない）ものだけ
  -c, -columns <list>  表示カラム。指定しないとき: ` + scheduledDefaultColumns + `
                       ほかに id（予約の ID）・thread（スレッドへの返信なら親の ts）を選べる
  -no-header           ヘッダ行を出さない
  -json                JSON で出力（time は UNIX 時刻、channel_name は宛先の表示名）

例:
  slack scheduled-messages
  slack scheduled-messages -match 定例 -c datetime,channel,thread,text
` + commonOptionsHelp + commonTailHelp

const scheduledDefaultColumns = "datetime,channel,text"

// scheduledRow は 1 行。宛先の表示名（#name / DM の相手）を足したもの。
type scheduledRow struct {
	slack.ScheduledMessage
	ChannelName string `json:"channel_name"`
}

var scheduledColumns = output.NewRegistry[scheduledRow](
	scheduledDefaultColumns,
	[]string{"id", "datetime", "channel", "thread", "text"},
	map[string]output.Column[scheduledRow]{
		"id":       {Header: "id", Value: func(r scheduledRow) string { return r.ID }},
		"datetime": {Header: "日時", Value: func(r scheduledRow) string { return formatJST(time.Unix(r.Time, 0)) }},
		"channel":  {Header: "宛先", Value: func(r scheduledRow) string { return r.ChannelName }},
		"thread":   {Header: "スレッド", Value: func(r scheduledRow) string { return r.ThreadTs }},
		"text":     {Header: "本文", Value: func(r scheduledRow) string { return r.Text }},
	},
)

func cmdScheduledMessages(args []string) error {
	var cfg config.Config
	var noHeader bool
	var match, columnsSpec string

	fs := newFlagSet("scheduled-messages")
	registerCommon(fs, &cfg)
	fs.StringVar(&match, "match", "", "本文に含む文字列")
	fs.StringVar(&columnsSpec, "columns", scheduledColumns.Defaults(), "表示カラム。指定可能: "+scheduledColumns.Available())
	fs.StringVar(&columnsSpec, "c", scheduledColumns.Defaults(), "-columns の別名")
	fs.BoolVar(&noHeader, "no-header", false, "ヘッダ行を出力しない")
	if done, err := parseArgs(fs, scheduledHelp, args); err != nil || done {
		return err
	}
	if fs.NArg() > 0 {
		return &config.UsageError{Msg: fmt.Sprintf("エラー: 余分な引数 %q（このコマンドは引数を取らない）。\n詳細:   slack scheduled-messages --help", fs.Args())}
	}
	cols, err := parseCols(scheduledColumns, columnsSpec)
	if err != nil {
		return err
	}

	sess, err := openSession(cfg)
	if err != nil {
		return err
	}
	ctx := context.Background()
	posts, err := sess.Client.ScheduledMessages(ctx)
	after, err := splitListErr(err)
	if err != nil {
		return err
	}
	self := ""
	if sess.Auth != nil {
		self = sess.Auth.UserID
	}
	rows := labelScheduled(ctx, selectScheduled(posts, match), sess.Client.ChannelInfo, self, os.Stderr)
	return finishList(cfg.JSON, rows, func() string { return scheduledColumns.Render(rows, cols, !noHeader) }, after)
}

// selectScheduled は本文の部分一致で絞り、投稿される日時の古い順に並べる。
func selectScheduled(posts []slack.ScheduledMessage, match string) []slack.ScheduledMessage {
	var out []slack.ScheduledMessage
	for _, p := range posts {
		if containsFold(p.Text, match) {
			out = append(out, p)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Time != out[j].Time {
			return out[i].Time < out[j].Time
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// labelScheduled は宛先に表示名を付ける（チャンネルは #name、DM は相手。自分との DM は「DM（自分）」）。
// 名前を取れなかった宛先は警告を出して ID のまま出す（予約そのものは落とさない）。同じ宛先は 1 回だけ問い合わせる。
func labelScheduled(ctx context.Context, posts []slack.ScheduledMessage, info func(context.Context, string) (*slack.Channel, error), self string, w io.Writer) []scheduledRow {
	names := map[string]string{}
	rows := make([]scheduledRow, 0, len(posts))
	for _, p := range posts {
		name, ok := names[p.Channel]
		if !ok {
			name = channelLabel(ctx, p.Channel, info, self, w)
			names[p.Channel] = name
		}
		rows = append(rows, scheduledRow{ScheduledMessage: p, ChannelName: name})
	}
	return rows
}

func channelLabel(ctx context.Context, id string, info func(context.Context, string) (*slack.Channel, error), self string, w io.Writer) string {
	if id == "" {
		fmt.Fprintln(w, "警告: 宛先の無い予約投稿があります（宛先を空で出します）")
		return ""
	}
	ch, err := info(ctx, id)
	if err != nil {
		fmt.Fprintf(w, "警告: 宛先 %s の名前を取れませんでした（ID で出します）: %v\n", id, err)
		return id
	}
	switch {
	case ch.Name != "":
		return "#" + ch.Name
	case ch.IsIM && self != "" && ch.User == self:
		return "DM（自分）"
	case ch.IsIM && ch.User != "":
		return "DM " + ch.User
	}
	return id
}
