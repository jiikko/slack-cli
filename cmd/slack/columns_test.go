package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/jiikko/slack-cli/internal/output"
	"github.com/jiikko/slack-cli/internal/slack"
)

// TSV の reactions 列は ":name:x数" を並べ、リアクションの無い発言は空にする。数は users の人数ではなく count を出す。
// 指定しないときの列には入れない。
func TestReactionsColumn(t *testing.T) {
	var msgs []slack.Message
	in := `[
	  {"user":"U1","ts":"1.0","text":"a","reactions":[{"name":"smiling_face_with_tear","users":["U2"],"count":1},{"name":"eyes","users":["U2","U3"],"count":5}]},
	  {"user":"U1","ts":"2.0","text":"b"}
	]`
	if err := json.Unmarshal([]byte(in), &msgs); err != nil {
		t.Fatal(err)
	}
	cols, err := parseCols(messageColumns, "ts,reactions")
	if err != nil {
		t.Fatal(err)
	}
	got := messageColumns.Render(msgs, cols, false)
	want := "1.0\t:smiling_face_with_tear:x1 :eyes:x5\n2.0\t\n"
	if got != want {
		t.Errorf("Render = %q, want %q", got, want)
	}
	if strings.Contains(messageColumns.Defaults(), "reactions") {
		t.Errorf("指定しないときの列に reactions が入った: %s", messageColumns.Defaults())
	}
}

// search で reactions 列を指定したら、空の列を出さずに使い方エラー (rc=2) にする (search.messages はリアクションを返さない)。
func TestSearchRejectsReactionsColumn(t *testing.T) {
	err := cmdSearch([]string{"-c", "ts,reactions", "キーワード"})
	if err == nil {
		t.Fatal("search の reactions 列をエラーにしていない")
	}
	if got := exitCodeFor(err); got != 2 {
		t.Errorf("終了コード %d（使い方エラー=2 であるべき）: %v", got, err)
	}
	if !strings.Contains(err.Error(), "search ではリアクションを取れない") {
		t.Errorf("リアクションを断る案内になっていない: %v", err)
	}
}

// search でカラム名を誤ったときの「指定可能」に、search で断る reactions を出さない。-c を省いたときの列は search でも通る。
func TestSearchColumnsOmitReactions(t *testing.T) {
	err := cmdSearch([]string{"-c", "ts,nosuch", "キーワード"})
	if err == nil || exitCodeFor(err) != 2 {
		t.Fatalf("不明なカラムを使い方エラーにしていない: %v", err)
	}
	if !strings.Contains(err.Error(), "不明なカラム") || !strings.Contains(err.Error(), "permalink") {
		t.Errorf("指定可能なカラムを案内していない: %v", err)
	}
	if strings.Contains(err.Error(), "reactions") {
		t.Errorf("search の指定可能に reactions が出た: %v", err)
	}
	if _, err := searchColumns.Parse(""); err != nil {
		t.Errorf("-c を省いたときの列を search で解析できない: %v", err)
	}
	if _, err := messageColumns.Parse("reactions"); err != nil {
		t.Errorf("history / thread で reactions を選べなくなった: %v", err)
	}
}

// TSV の text 列は、bot の発言なら blocks の本文を出す（text の要約ではなく）。
func TestTextColumnShowsBotBlocks(t *testing.T) {
	var msgs []slack.Message
	in := `[
	  {"bot_id":"B1","ts":"1.0","text":"要約","blocks":[{"type":"header","text":{"type":"plain_text","text":"見出し"}},{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"text","text":"本文の続き"}]}]}]},
	  {"user":"U1","ts":"2.0","text":"人の発言","blocks":[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"text","text":"違う中身"}]}]}]}
	]`
	if err := json.Unmarshal([]byte(in), &msgs); err != nil {
		t.Fatal(err)
	}
	cols, err := parseCols(messageColumns, "text")
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Split(strings.TrimRight(messageColumns.Render(msgs, cols, false), "\n"), "\n")
	want := []string{"## 見出し 本文の続き", "人の発言"}
	if len(got) != len(want) {
		t.Fatalf("行数が違う: %q", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("%d 行目 = %q, want %q", i, got[i], want[i])
		}
	}
}

// TSV の files 列は "名前 (ID)" を ", " でつなぎ、名前が無ければ title を使う。添付の無い発言は空にする。
// 指定しないときの列には入れない。search でも選べる（search.messages の応答にも files がある）。
func TestFilesColumn(t *testing.T) {
	var msgs []slack.Message
	in := `[
	  {"user":"U1","ts":"1.0","text":"a","files":[{"id":"F1","name":"資料.pptx","title":"資料"},{"id":"F2","title":"画像"}]},
	  {"user":"U1","ts":"2.0","text":"b"}
	]`
	if err := json.Unmarshal([]byte(in), &msgs); err != nil {
		t.Fatal(err)
	}
	for _, r := range []*output.Registry[slack.Message]{messageColumns, searchColumns} {
		cols, err := parseCols(r, "ts,files")
		if err != nil {
			t.Fatal(err)
		}
		got := r.Render(msgs, cols, false)
		want := "1.0\t資料.pptx (F1), 画像 (F2)\n2.0\t\n"
		if got != want {
			t.Errorf("Render = %q, want %q", got, want)
		}
	}
	if strings.Contains(messageColumns.Defaults(), "files") {
		t.Errorf("指定しないときの列に files が入った: %s", messageColumns.Defaults())
	}
}
