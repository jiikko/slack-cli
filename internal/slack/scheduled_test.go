package slack

import (
	"context"
	"encoding/json"
	"net/url"
	"slices"
	"strings"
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

// 読めない blocks と、読めて本文が空の blocks を分ける（どちらも Text は空。issue 009）。
// 空の方は 2026-12-15 に ubiregi で実測した形（デスクトップアプリが下書きを空で上書きした予約）。
func TestScheduledMessagesSeparatesUnreadableFromEmpty(t *testing.T) {
	c, _ := draftsSession(t, `{"ok":true,"has_more":false,"drafts":[
 {"id":"DrEMPTY","date_scheduled":1797292800,"blocks":[{"type":"rich_text","block_id":"+tQYB","elements":[]}],"destinations":[{"channel_id":"D0SELF"}]},
 {"id":"DrBROKEN","date_scheduled":1797292900,"blocks":{"type":"rich_text"},"destinations":[{"channel_id":"D0SELF"},{"channel_id":"C0TWO"}]},
 {"id":"DrNOBLOCKS","date_scheduled":1797293000,"destinations":[{"channel_id":"D0SELF"}]}
]}`)
	got, err := c.ScheduledMessages(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []ScheduledMessage{
		{ID: "DrEMPTY", Channel: "D0SELF", Time: 1797292800},
		{ID: "DrBROKEN", Channel: "D0SELF", Time: 1797292900, BlocksUnreadable: true},
		{ID: "DrBROKEN", Channel: "C0TWO", Time: 1797292900, BlocksUnreadable: true},
		{ID: "DrNOBLOCKS", Channel: "D0SELF", Time: 1797293000},
	}
	if !slices.Equal(got, want) {
		t.Errorf("ScheduledMessages =\n %+v\nwant\n %+v", got, want)
	}
}

// -json の blocks_unreadable は読めなかった予約にだけ出す（読めた予約の -json の形を変えない）。
func TestScheduledMessageJSONBlocksUnreadable(t *testing.T) {
	for _, tc := range []struct {
		in   ScheduledMessage
		want bool
	}{
		{ScheduledMessage{ID: "DrOK", Text: "本文"}, false},
		{ScheduledMessage{ID: "DrEMPTY"}, false},
		{ScheduledMessage{ID: "DrBROKEN", BlocksUnreadable: true}, true},
	} {
		out, err := json.Marshal(tc.in)
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(string(out), "blocks_unreadable"); got != tc.want {
			t.Errorf("%s: blocks_unreadable の有無が違う (want %v): %s", tc.in.ID, tc.want, out)
		}
	}
}
