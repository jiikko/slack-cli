package slack

import (
	"context"
	"net/url"
	"slices"
	"testing"
)

// draftsSession は drafts.list に body を返す偽の Slack をつないだ接続。
func draftsSession(t *testing.T, body string) (*Client, *recordingTransport) {
	t.Helper()
	rt := &recordingTransport{handle: func(method string, _ url.Values) (int, string) {
		if method != "drafts.list" {
			return 200, `{"ok":false,"error":"unknown_method"}`
		}
		return 200, body
	}}
	c, err := New("alpha", tokenForAlpha, sentinelCookie, withTransport(rt))
	if err != nil {
		t.Fatal(err)
	}
	return c, rt
}

const richTextTest = `[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"text","text":"本文"}]}]}]`

// 予約投稿は、予約日時があり送信済みでも削除済みでもない下書きだけ。宛先ごとに 1 件にし、本文は blocks から作る。
func TestScheduledMessagesPicksScheduledDrafts(t *testing.T) {
	c, rt := draftsSession(t, `{"ok":true,"has_more":false,"drafts":[
 {"id":"DrSCHED","date_scheduled":1797292800,"is_sent":false,"is_deleted":false,"blocks":`+richTextTest+`,
  "destinations":[{"channel_id":"D0SELF","user_ids":["USELF"]},{"channel_id":"C0TWO","thread_ts":"1797000000.000100"}]},
 {"id":"DrDRAFT","date_scheduled":0,"is_sent":false,"is_deleted":false,"destinations":[{"channel_id":"C0A"}]},
 {"id":"DrSENT","date_scheduled":1797292800,"is_sent":true,"is_deleted":false,"destinations":[{"channel_id":"C0A"}]},
 {"id":"DrDELETED","date_scheduled":1797292800,"is_sent":false,"is_deleted":true,"destinations":[{"channel_id":"C0A"}]},
 {"id":"DrNODEST","date_scheduled":1797292900,"is_sent":false,"is_deleted":false,"destinations":[]}
]}`)
	got, err := c.ScheduledMessages(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []ScheduledMessage{
		{ID: "DrSCHED", Channel: "D0SELF", Time: 1797292800, Text: "本文"},
		{ID: "DrSCHED", Channel: "C0TWO", ThreadTs: "1797000000.000100", Time: 1797292800, Text: "本文"},
		{ID: "DrNODEST", Time: 1797292900},
	}
	if !slices.Equal(got, want) {
		t.Errorf("ScheduledMessages =\n %+v\nwant\n %+v", got, want)
	}
	if len(rt.forms) != 1 || rt.forms[0].Get("limit") != "100" {
		t.Errorf("drafts.list に limit=100 を渡していない: %v", rt.forms)
	}
}

// 続き（has_more）が残ったら、取れた分と一緒に打ち切りを返す（予約が欠けた一覧を完了に見せない）。
func TestScheduledMessagesReportsHasMore(t *testing.T) {
	c, _ := draftsSession(t, `{"ok":true,"has_more":true,"drafts":[
 {"id":"DrSCHED","date_scheduled":1797292800,"destinations":[{"channel_id":"C0A"}]}]}`)
	got, err := c.ScheduledMessages(context.Background())
	if !IsTruncated(err) {
		t.Errorf("err = %v（打ち切りであるべき）", err)
	}
	if len(got) != 1 {
		t.Errorf("取れた分を返していない: %v", got)
	}
}
