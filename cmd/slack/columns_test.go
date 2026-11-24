package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/jiikko/slack-cli/internal/slack"
)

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
