package slack

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"reflect"
	"strings"
	"testing"
)

// endlessCursorHandler は「いくらでも続きがある」Slack を模す。
func endlessCursorHandler(namePrefix string, key string) func(string, url.Values) (int, string) {
	n := 0
	return func(method string, form url.Values) (int, string) {
		n++
		return 200, fmt.Sprintf(`{"ok":true,%q:[{"id":"C%09d","name":"%s%d"}],"response_metadata":{"next_cursor":"cur%d"}}`,
			key, n, namePrefix, n, n)
	}
}

// 🚨 ページングの安全上限に達したら、黙って打ち切らずに「不完全」と伝えること。
//
// 無音で切ると、実在するチャンネルに対して「見つかりませんでした」が出る
// （存在しないのではなく、列挙が足りなかっただけ）。
func TestChannelsReportsTruncation(t *testing.T) {
	rt := &recordingTransport{handle: endlessCursorHandler("ch", "channels")}
	c := newTestClient(t, rt)

	got, err := c.Channels(context.Background(), "", 0)
	if err == nil {
		t.Fatal("打ち切りを伝えていない（不完全な一覧を完全なものとして返している）")
	}
	if !IsTruncated(err) {
		t.Fatalf("打ち切りとして分類されていない: %T %v", err, err)
	}
	if len(got) != maxPages {
		t.Errorf("取得できた分は返すべき: %d 件", len(got))
	}
	if len(rt.hosts) != maxPages {
		t.Errorf("安全上限を超えて呼び続けている: %d 回", len(rt.hosts))
	}
	if !strings.Contains(err.Error(), "不完全") {
		t.Errorf("不完全だと分かる案内にすべき: %v", err)
	}
}

func TestUsersReportsTruncation(t *testing.T) {
	rt := &recordingTransport{handle: endlessCursorHandler("user", "members")}
	c := newTestClient(t, rt)

	got, err := c.Users(context.Background(), 0)
	if !IsTruncated(err) {
		t.Fatalf("打ち切りとして分類されていない: %T %v", err, err)
	}
	if len(got) != maxPages {
		t.Errorf("取得できた分は返すべき: %d 件", len(got))
	}
}

// 打ち切られた一覧で名前が見つからなかったとき、「存在しない」と断定しないこと。
func TestResolveChannelDistinguishesTruncationFromNotFound(t *testing.T) {
	rt := &recordingTransport{handle: endlessCursorHandler("ch", "channels")}
	c := newTestClient(t, rt)

	_, err := c.ResolveChannel(context.Background(), "#nosuch")
	if err == nil {
		t.Fatal("エラーになるべき")
	}
	if !strings.Contains(err.Error(), "存在しないとは限りません") {
		t.Errorf("打ち切りを踏まえた案内になっていない: %v", err)
	}

	// 打ち切られていても、取得済みの中に在れば解決できること。
	rt2 := &recordingTransport{handle: endlessCursorHandler("ch", "channels")}
	c2 := newTestClient(t, rt2)
	id, err := c2.ResolveChannel(context.Background(), "#ch3")
	if err != nil {
		t.Fatalf("取得済みの中に在るのに解決できない: %v", err)
	}
	if id == "" {
		t.Error("ID が空")
	}

	// 一覧が完全（打ち切りなし）なら、従来どおり「見つかりませんでした」。
	rt3 := &recordingTransport{handle: func(method string, form url.Values) (int, string) {
		return 200, `{"ok":true,"channels":[{"id":"C000000001","name":"general"}]}`
	}}
	c3 := newTestClient(t, rt3)
	if _, err := c3.ResolveChannel(context.Background(), "#nosuch"); err == nil {
		t.Fatal("エラーになるべき")
	} else if strings.Contains(err.Error(), "存在しないとは限りません") {
		t.Errorf("打ち切っていないのに曖昧な案内を出している: %v", err)
	}
}

// 名前解決は「見つかった時点で」打ち切ること。
//
// 🚨 全ページを集めてから探すと、大きなワークスペースでは
// `slack history '#name'` のたびに最大 maxPages 回のリクエストを投げ、429 に当たる。
func TestResolveChannelStopsAtFirstMatch(t *testing.T) {
	rt := &recordingTransport{handle: endlessCursorHandler("ch", "channels")}
	c := newTestClient(t, rt)

	// endlessCursorHandler は n ページ目に "ch<n>" を 1 件返す（続きは無限にある）。
	id, err := c.ResolveChannel(context.Background(), "#ch2")
	if err != nil {
		t.Fatal(err)
	}
	if id == "" {
		t.Fatal("ID が空")
	}
	if len(rt.hosts) != 2 {
		t.Errorf("2 ページ目で見つかるのに %d 回リクエストしている（全件取得してから探している）", len(rt.hosts))
	}
}

// ID 形式はそのまま使い、一覧取得を走らせないこと（無駄な API 呼び出しを避ける）。
func TestResolveChannelSkipsListForIDs(t *testing.T) {
	rt := &recordingTransport{}
	c := newTestClient(t, rt)
	id, err := c.ResolveChannel(context.Background(), "C0123456789")
	if err != nil || id != "C0123456789" {
		t.Fatalf("got %q, %v", id, err)
	}
	if len(rt.hosts) != 0 {
		t.Errorf("ID 指定なのに API を呼んでいる: %v", rt.methods)
	}
}

// -n 指定での早期打ち切りは「不完全」ではない（利用者が件数を指定している）。
func TestExplicitLimitIsNotTruncation(t *testing.T) {
	rt := &recordingTransport{handle: endlessCursorHandler("ch", "channels")}
	c := newTestClient(t, rt)
	got, err := c.Channels(context.Background(), "", 3)
	if err != nil {
		t.Fatalf("-n 指定は打ち切り扱いにしない: %v", err)
	}
	if len(got) != 3 {
		t.Errorf("件数: %d", len(got))
	}
}

// conversations.history は一部のメッセージで channel を文字列 (チャンネル ID) で返す。
// オブジェクト前提で受けると、その 1 件でページ全体の解析が失敗して history が落ちる (2026-10-06 実測)。
func TestHistoryAcceptsStringChannel(t *testing.T) {
	rt := &recordingTransport{handle: func(method string, form url.Values) (int, string) {
		return 200, `{"ok":true,"messages":[` +
			`{"ts":"1725000000.000300","text":"string","channel":"C0123456789"},` +
			`{"ts":"1725000000.000200","text":"object","channel":{"id":"C0123456789","name":"general"}},` +
			`{"ts":"1725000000.000100","text":"null","channel":null}]}`
	}}
	c := newTestClient(t, rt)
	msgs, err := c.History(context.Background(), "C0123456789", 10, "", "")
	if err != nil {
		t.Fatalf("channel が文字列のメッセージで解析に失敗した: %v", err)
	}
	if len(msgs) != 3 {
		t.Fatalf("件数: %d", len(msgs))
	}
	want := []MessageChannel{{ID: "C0123456789"}, {ID: "C0123456789", Name: "general"}, {}}
	for i, m := range msgs {
		if m.Channel != want[i] {
			t.Errorf("%d 件目の channel: %+v (want %+v)", i, m.Channel, want[i])
		}
	}
	// -json の出力は、入力が文字列でもオブジェクトの形にする (jq で .channel.id を読む利用を壊さない)。
	b, err := json.Marshal(msgs[0])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"channel":{"id":"C0123456789","name":""}`) {
		t.Errorf("-json の channel がオブジェクトの形でない: %s", b)
	}
}

// history の親が持つ reply_count / latest_reply を -json に残す (返信だけが新しいスレッドを見つける手がかり)。
// 返信の無い発言には欄を出さない。
func TestHistoryKeepsThreadActivity(t *testing.T) {
	rt := &recordingTransport{handle: func(method string, form url.Values) (int, string) {
		return 200, `{"ok":true,"messages":[` +
			`{"ts":"1725000000.000200","text":"plain"},` +
			`{"ts":"1725000000.000100","thread_ts":"1725000000.000100","text":"parent","reply_count":3,"latest_reply":"1725900000.000500"}]}`
	}}
	c := newTestClient(t, rt)
	msgs, err := c.History(context.Background(), "C0123456789", 10, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 2 {
		t.Fatalf("件数: %d", len(msgs))
	}
	if msgs[1].ReplyCount != 3 || msgs[1].LatestReply != "1725900000.000500" {
		t.Errorf("親のスレッドの動きが落ちた: %+v", msgs[1])
	}
	parent, err := json.Marshal(msgs[1])
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"reply_count":3`, `"latest_reply":"1725900000.000500"`} {
		if !strings.Contains(string(parent), want) {
			t.Errorf("-json に %s が無い: %s", want, parent)
		}
	}
	plain, err := json.Marshal(msgs[0])
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(plain), "reply_count") || strings.Contains(string(plain), "latest_reply") {
		t.Errorf("返信の無い発言にスレッドの欄が出た: %s", plain)
	}
}

// replies の応答のリアクション（名前・数・押した人）を -json に残し、リアクションの無い発言には欄を出さない。
// bot の発言（blocks を組み立てる枝）でも落とさない。数は users の人数ではなく count を使う。
// 応答の形は 2026-12-04 に conversations.replies で取ったものに合わせた（値は作ったもの）。
func TestRepliesKeepsReactions(t *testing.T) {
	rt := &recordingTransport{handle: func(method string, form url.Values) (int, string) {
		return 200, `{"ok":true,"messages":[` +
			`{"ts":"1725000000.000100","thread_ts":"1725000000.000100","text":"parent",` +
			`"reactions":[{"name":"arigato","users":["U0AAA"],"count":1},{"name":"+1","users":["U0AAA","U0BBB"],"count":7},{"name":"eyes","count":3}]},` +
			`{"ts":"1725000000.000200","thread_ts":"1725000000.000100","text":"reply"},` +
			`{"ts":"1725000000.000300","thread_ts":"1725000000.000100","bot_id":"B0BOT","text":"要約",` +
			`"blocks":[{"type":"header","text":{"type":"plain_text","text":"見出し"}}],"reactions":[{"name":"pray","users":["U0CCC"],"count":1}]}]}`
	}}
	c := newTestClient(t, rt)
	msgs, err := c.Replies(context.Background(), "C0123456789", "1725000000.000100", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 3 {
		t.Fatalf("件数: %d", len(msgs))
	}
	want := []Reaction{{Name: "arigato", Count: 1, Users: []string{"U0AAA"}}, {Name: "+1", Count: 7, Users: []string{"U0AAA", "U0BBB"}}, {Name: "eyes", Count: 3}}
	if !reflect.DeepEqual(msgs[0].Reactions, want) {
		t.Errorf("リアクション = %+v, want %+v", msgs[0].Reactions, want)
	}
	parent, err := json.Marshal(msgs[0])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(parent), `"reactions":[{"name":"arigato","count":1,"users":["U0AAA"]},{"name":"+1","count":7,"users":["U0AAA","U0BBB"]},{"name":"eyes","count":3}]`) {
		t.Errorf("-json のリアクションの形が違う: %s", parent)
	}
	if got := msgs[0].ReactionsText(); got != ":arigato:x1 :+1:x7 :eyes:x3" {
		t.Errorf("ReactionsText = %q", got)
	}
	if want := []Reaction{{Name: "pray", Count: 1, Users: []string{"U0CCC"}}}; !reflect.DeepEqual(msgs[2].Reactions, want) || msgs[2].BlocksText == "" {
		t.Errorf("bot の発言のリアクションか本文が落ちた: %+v", msgs[2])
	}
	reply, err := json.Marshal(msgs[1])
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(reply), "reactions") {
		t.Errorf("リアクションの無い発言に欄が出た: %s", reply)
	}
	if got := msgs[1].ReactionsText(); got != "" {
		t.Errorf("リアクションの無い発言の ReactionsText = %q", got)
	}
}

// channel が文字列・オブジェクト・null 以外の形なら、黙って空にせず誤りにする。
func TestMessageChannelRejectsOtherShapes(t *testing.T) {
	var c MessageChannel
	if err := json.Unmarshal([]byte(`123`), &c); err == nil {
		t.Errorf("数値の channel を受け入れた: %+v", c)
	}
}

// history / replies は引数のチャンネルを各メッセージへ埋めること（-json でも落とさない）。
func TestHistoryFillsChannelID(t *testing.T) {
	rt := &recordingTransport{handle: func(method string, form url.Values) (int, string) {
		return 200, `{"ok":true,"messages":[{"ts":"1725000000.000100","text":"hi"}]}`
	}}
	c := newTestClient(t, rt)
	msgs, err := c.History(context.Background(), "C0123456789", 10, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 1 || msgs[0].ChannelID != "C0123456789" {
		t.Errorf("チャンネルが埋まっていない: %+v", msgs)
	}
	// -json 出力にチャンネルが載ること（TSV だけ載って JSON で落ちるのを防ぐ）。
	b, err := json.Marshal(msgs[0])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"channel_id":"C0123456789"`) {
		t.Errorf("-json 出力にチャンネルが載っていない: %s", b)
	}

	replies, err := c.Replies(context.Background(), "C0123456789", "1725000000.000100", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(replies) != 1 || replies[0].ChannelID != "C0123456789" {
		t.Errorf("スレッド側でチャンネルが埋まっていない: %+v", replies)
	}
}

// replies と search の応答の添付ファイルを -json に残し、添付の無い発言には欄を出さない。bot の発言（blocks を組み立てる枝）でも落とさない。
// 応答の形は 2026-12-09 に conversations.replies / search.messages で取ったものに合わせた（値は作ったもの。出さない欄も混ぜてある）。
func TestMessagesKeepFiles(t *testing.T) {
	const file = `{"id":"F0AAA","name":"資料.pptx","title":"資料","mimetype":"application/vnd.openxmlformats-officedocument.presentationml.presentation",` +
		`"filetype":"pptx","pretty_type":"PowerPoint","size":40290237,"mode":"hosted","editable":false,"thumb_pdf":"https://files.slack.com/x",` +
		`"url_private":"https://files.slack.com/files-pri/T0TEAM-F0AAA/x.pptx","url_private_download":"https://files.slack.com/files-pri/T0TEAM-F0AAA/download/x.pptx",` +
		`"permalink":"https://acme.slack.com/files/U0AAA/F0AAA/x.pptx"}`
	want := File{ID: "F0AAA", Name: "資料.pptx", Title: "資料", Mimetype: "application/vnd.openxmlformats-officedocument.presentationml.presentation",
		Filetype: "pptx", PrettyType: "PowerPoint", Size: ptr(int64(40290237)), Mode: "hosted",
		URLPrivate: "https://files.slack.com/files-pri/T0TEAM-F0AAA/x.pptx", URLPrivateDownload: "https://files.slack.com/files-pri/T0TEAM-F0AAA/download/x.pptx",
		Permalink: "https://acme.slack.com/files/U0AAA/F0AAA/x.pptx"}
	rt := &recordingTransport{handle: func(method string, form url.Values) (int, string) {
		if method == "search.messages" {
			return 200, `{"ok":true,"messages":{"total":1,"matches":[{"ts":"1725000000.000100","text":"s","upload":true,"files":[` + file + `]}],"paging":{"page":1,"pages":1}}}`
		}
		return 200, `{"ok":true,"messages":[` +
			`{"ts":"1725000000.000100","text":"parent","upload":true,"files":[` + file + `,{"id":"F0GONE","mode":"tombstone"}]},` +
			`{"ts":"1725000000.000200","text":"reply"},` +
			`{"ts":"1725000000.000300","bot_id":"B0BOT","text":"要約","blocks":[{"type":"header","text":{"type":"plain_text","text":"見出し"}}],"files":[` + file + `]}]}`
	}}
	c := newTestClient(t, rt)
	msgs, err := c.Replies(context.Background(), "C0123456789", "1725000000.000100", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 3 {
		t.Fatalf("件数: %d", len(msgs))
	}
	if wantFiles := []File{want, {ID: "F0GONE", Mode: "tombstone"}}; !reflect.DeepEqual(msgs[0].Files, wantFiles) {
		t.Errorf("添付 = %+v, want %+v", msgs[0].Files, wantFiles)
	}
	if !reflect.DeepEqual(msgs[2].Files, []File{want}) || msgs[2].BlocksText == "" {
		t.Errorf("bot の発言の添付か本文が落ちた: %+v", msgs[2])
	}
	parent, err := json.Marshal(msgs[0])
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{`"url_private_download":"https://files.slack.com/files-pri/T0TEAM-F0AAA/download/x.pptx"`, `{"id":"F0GONE","mode":"tombstone"}`} {
		if !strings.Contains(string(parent), s) {
			t.Errorf("-json に %s が無い: %s", s, parent)
		}
	}
	if strings.Contains(string(parent), "thumb_pdf") || strings.Contains(string(parent), "editable") {
		t.Errorf("出さない欄が -json に出た: %s", parent)
	}
	reply, err := json.Marshal(msgs[1])
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(reply), "files") {
		t.Errorf("添付の無い発言に欄が出た: %s", reply)
	}

	res, err := c.Search(context.Background(), "q", 5, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Matches) != 1 || !reflect.DeepEqual(res.Matches[0].Files, []File{want}) {
		t.Errorf("search の添付 = %+v", res.Matches)
	}
}

func ptr[T any](v T) *T { return &v }
