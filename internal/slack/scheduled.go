package slack

import (
	"context"
	"encoding/json"
	"net/url"
	"strconv"
)

// ScheduledMessage は予約投稿（Slack の「予約済み」に出る、その時刻に自分の名前で投稿されるメッセージ）の宛先 1 つ。
//
// 🚨 公開の chat.scheduledMessages.list は Chrome のログインのトークンでは not_allowed_token_type で断られる（2026-12-14 ubiregi で実測）。
// ブラウザの Slack と同じ drafts.list（下書き・送信済みも返す）から、予約日時があり送信済みでも削除済みでもないものを選ぶ。
// drafts.list は Slack の公開ドキュメントに無い内部のメソッドで、形が変わりうる。
type ScheduledMessage struct {
	ID       string `json:"id"`
	Channel  string `json:"channel"`
	ThreadTs string `json:"thread_ts,omitempty"`
	// Time は投稿される UNIX 時刻
	Time int64  `json:"time"`
	Text string `json:"text"`
	// BlocksUnreadable は本文の blocks を読めなかったこと（Text は空）。読めて本文が空の予約（Text が空で、この欄は false）と分ける。
	// 読めたときは omitempty で欄を出さない。
	BlocksUnreadable bool `json:"blocks_unreadable,omitempty"`
}

// draft は drafts.list の 1 件（使う欄だけ）。本文は text ではなく blocks に入っている（2026-12-14 実測）。
type draft struct {
	ID            string          `json:"id"`
	DateScheduled int64           `json:"date_scheduled"`
	IsSent        bool            `json:"is_sent"`
	IsDeleted     bool            `json:"is_deleted"`
	Blocks        json.RawMessage `json:"blocks"`
	Destinations  []struct {
		ChannelID string `json:"channel_id"`
		ThreadTs  string `json:"thread_ts"`
	} `json:"destinations"`
}

func (d draft) scheduled() bool { return d.DateScheduled > 0 && !d.IsSent && !d.IsDeleted }

// draftsLimit は drafts.list の 1 回で取る件数。指定しないと 10 件で has_more になる（2026-12-14 実測。100 は受け付けられた）。
const draftsLimit = 100

// ScheduledMessages は予約投稿を、宛先ごとに 1 件として返す。
//
// drafts.list の続きの取り方（カーソル）は分かっていない（2026-12-14 時点の応答に response_metadata が無い）。
// has_more なら取れた分を TruncatedError と一緒に返す（予約が欠けたことを一覧の完了に見せない）。
func (c *Client) ScheduledMessages(ctx context.Context) ([]ScheduledMessage, error) {
	var resp struct {
		Drafts  []draft `json:"drafts"`
		HasMore bool    `json:"has_more"`
	}
	if _, err := c.call(ctx, MethodDraftsList, url.Values{"limit": {strconv.Itoa(draftsLimit)}}, &resp); err != nil {
		return nil, err
	}
	var out []ScheduledMessage
	for _, d := range resp.Drafts {
		if !d.scheduled() {
			continue
		}
		text, ok := renderBlocks(d.Blocks)
		base := ScheduledMessage{ID: d.ID, Time: d.DateScheduled, Text: text, BlocksUnreadable: !ok}
		if len(d.Destinations) == 0 {
			// 宛先の無い予約は来ないはずだが、落とすと予約が見えなくなるので宛先を空にして出す
			out = append(out, base)
		}
		for _, dst := range d.Destinations {
			m := base
			m.Channel, m.ThreadTs = dst.ChannelID, dst.ThreadTs
			out = append(out, m)
		}
	}
	if resp.HasMore {
		return out, &TruncatedError{Method: "drafts.list", Pages: 1, Count: len(resp.Drafts),
			Hint: "drafts.list の続きの取り方が分からないため、下書き・送信済みが多いと予約投稿が欠けます。Slack の画面の「予約済み」で確かめてください。"}
	}
	return out, nil
}
