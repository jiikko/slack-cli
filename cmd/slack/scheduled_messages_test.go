package main

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jiikko/slack-cli/internal/config"
	"github.com/jiikko/slack-cli/internal/slack"
)

// 絞り込み: 本文に含むもの、投稿される日時の古い順。
func TestSelectScheduled(t *testing.T) {
	posts := []slack.ScheduledMessage{
		{ID: "DrC", Time: 1797300000, Text: "定例の議事録"},
		{ID: "DrA", Time: 1797200000, Text: "定例の案内"},
		{ID: "DrB", Time: 1797250000, Text: "別件"},
	}
	var ids []string
	for _, p := range selectScheduled(posts, "定例") {
		ids = append(ids, p.ID)
	}
	if !slices.Equal(ids, []string{"DrA", "DrC"}) {
		t.Errorf("-match 定例 = %v（古い順で、本文に含むものだけ）", ids)
	}
}

// 宛先はチャンネル名・DM の相手で出す。名前を取れない宛先は警告して ID で出し、予約そのものは落とさない。同じ宛先は 1 回だけ問い合わせる。
func TestLabelScheduled(t *testing.T) {
	calls := map[string]int{}
	info := func(_ context.Context, id string) (*slack.Channel, error) {
		calls[id]++
		switch id {
		case "C0NAMED":
			return &slack.Channel{ID: id, Name: "times_x"}, nil
		case "D0SELF":
			return &slack.Channel{ID: id, IsIM: true, User: "USELF"}, nil
		case "D0OTHER":
			return &slack.Channel{ID: id, IsIM: true, User: "UOTHER"}, nil
		}
		return nil, errors.New("channel_not_found")
	}
	posts := []slack.ScheduledMessage{{Channel: "C0NAMED"}, {Channel: "D0SELF"}, {Channel: "D0OTHER"}, {Channel: "C0GONE"}, {Channel: "C0NAMED"}}
	var w bytes.Buffer
	rows := labelScheduled(context.Background(), posts, info, "USELF", &w)
	var names []string
	for _, r := range rows {
		names = append(names, r.ChannelName)
	}
	if want := []string{"#times_x", "DM（自分）", "DM UOTHER", "C0GONE", "#times_x"}; !slices.Equal(names, want) {
		t.Errorf("宛先 = %v, want %v", names, want)
	}
	if !strings.Contains(w.String(), "C0GONE") {
		t.Errorf("名前を取れなかった宛先の警告が無い: %q", w.String())
	}
	if calls["C0NAMED"] != 1 {
		t.Errorf("同じ宛先を %d 回問い合わせた", calls["C0NAMED"])
	}
}

// 日時は端末の時間帯に依らず日本時間で出すこと。
// TZ の環境変数ではなく time.Local を差し替える（先に別のテストが time.Local を読むと、TZ を変えても効かないことがある）。
func TestScheduledDatetimeIsJST(t *testing.T) {
	orig := time.Local
	time.Local = time.FixedZone("PST", -8*3600)
	t.Cleanup(func() { time.Local = orig })
	rows := []scheduledRow{{ScheduledMessage: slack.ScheduledMessage{Time: 1797292800, Text: "test"}, ChannelName: "DM（自分）"}}
	cols, err := parseCols(scheduledColumns, scheduledDefaultColumns)
	if err != nil {
		t.Fatal(err)
	}
	if got := scheduledColumns.Render(rows, cols, false); !strings.Contains(got, "2026-12-15 (火) 09:00") {
		t.Errorf("Render = %q", got)
	}
}

// 引数は取らない。以前の打ち方（ls）や余分な語は、Slack に問い合わせる前に使い方の誤りで止める。
func TestScheduledMessagesRejectsArgs(t *testing.T) {
	isolateConfig(t)
	for _, args := range [][]string{{"ls"}, {"list"}, {"-match", "定例", "x"}} {
		err := cmdScheduledMessages(args)
		var ue *config.UsageError
		if !errors.As(err, &ue) || !strings.Contains(err.Error(), "余分な引数") {
			t.Errorf("%q: 余分な引数で止まらなかった: %v", args, err)
		}
	}
}
