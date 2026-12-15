package main

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jiikko/slack-cli/internal/slack"
)

// 予約投稿の本文の列: 読めなかったもの・本文が空のもの・本文があるものを見分けられる（issue 009）。
func TestScheduledTextColumnSeparatesStates(t *testing.T) {
	rows := []scheduledRow{
		{ScheduledMessage: slack.ScheduledMessage{ID: "DrTEXT", Text: "定例の案内"}},
		{ScheduledMessage: slack.ScheduledMessage{ID: "DrEMPTY"}},
		{ScheduledMessage: slack.ScheduledMessage{ID: "DrBROKEN", BlocksUnreadable: true}},
	}
	cols, err := parseCols(scheduledColumns, "id,text")
	if err != nil {
		t.Fatal(err)
	}
	got := scheduledColumns.Render(rows, cols, false)
	want := "DrTEXT\t定例の案内\nDrEMPTY\t（本文なし）\nDrBROKEN\t（本文を読めない）\n"
	if got != want {
		t.Errorf("本文の列が違う\n got: %q\nwant: %q", got, want)
	}
}

// 読めなかった件数をまとめて 1 行で出し、読めたときは何も出さない。
func TestWarnUnreadableBlocks(t *testing.T) {
	isBroken := func(p slack.ScheduledMessage) bool { return p.BlocksUnreadable }
	var buf bytes.Buffer
	warnUnreadableBlocks(&buf, []slack.ScheduledMessage{{BlocksUnreadable: true}, {}, {BlocksUnreadable: true}}, isBroken, "出し方")
	if got := buf.String(); strings.Count(got, "\n") != 1 || !strings.Contains(got, "警告: 一覧のうち 2 件の本文（blocks）を読めませんでした") || !strings.Contains(got, "出し方") {
		t.Errorf("警告が違う: %q", got)
	}
	buf.Reset()
	warnUnreadableBlocks(&buf, []slack.ScheduledMessage{{}, {Text: "本文"}}, isBroken, "出し方")
	if buf.Len() != 0 {
		t.Errorf("読めたのに警告を出した: %q", buf.String())
	}
}

// warnHelpers は取った一覧を警告に通す関数（第 1 引数が出し先、第 2 引数が一覧）。
var warnHelpers = map[string]bool{"warnUnreadableMessages": true, "warnUnreadableBlocks": true, "warnScheduled": true}

// isTimeNow は time.Now() の呼び出しか。
func isTimeNow(e ast.Expr) bool {
	c, ok := e.(*ast.CallExpr)
	if !ok {
		return false
	}
	sel, ok := c.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	pkg, ok := sel.X.(*ast.Ident)
	return ok && pkg.Name == "time" && sel.Sel.Name == "Now"
}

// blocksFetchers は本文（blocks から組み立てるもの）を返す Client のメソッド。
var blocksFetchers = map[string]bool{"History": true, "Replies": true, "Search": true, "ScheduledMessages": true}

// 🚨 本文を取るコマンドは、取った一覧を stderr への警告に通すこと（警告を通らないと、Slack の応答の形が変わっても空の本文や
// text の要約が出るだけで気づけない。stdout に出すと -json の出力が壊れる。issue 009）。
// 対象は、上のメソッドを呼ぶ関数をパッケージ全体から数えて決める。sess.Client.<メソッド> の形で呼ぶものだけを数える
// （Client を変数に取り出す・helper に切り出す形は数えない。そう書き換えるなら、この検査も直す）。
// 取った後に別の名前で絞り込んでから警告する形・同じ名前に絞り込んだ結果を入れ直す形は見分けない。
func TestBlocksFetchersWarnUnreadable(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	// rootName は x / x.y / x.y.z の先頭の名前。
	rootName := func(e ast.Expr) string {
		for {
			switch v := e.(type) {
			case *ast.Ident:
				return v.Name
			case *ast.SelectorExpr:
				e = v.X
			default:
				return ""
			}
		}
	}
	isFetch := func(e ast.Expr) string {
		call, ok := e.(*ast.CallExpr)
		if !ok {
			return ""
		}
		fn, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return ""
		}
		if inner, ok := fn.X.(*ast.SelectorExpr); ok && inner.Sel.Name == "Client" && blocksFetchers[fn.Sel.Name] {
			return fn.Sel.Name
		}
		return ""
	}
	checked := map[string]bool{}
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), file, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range f.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Body == nil {
				continue
			}
			fetches, result, warned, notStderr := "", "", false, ""
			ast.Inspect(fd.Body, func(n ast.Node) bool {
				switch v := n.(type) {
				case *ast.AssignStmt:
					// msgs, err := sess.Client.History(...) の msgs（取った一覧を入れた名前）
					if len(v.Rhs) == 1 && len(v.Lhs) > 0 {
						if m := isFetch(v.Rhs[0]); m != "" {
							fetches, result = m, rootName(v.Lhs[0])
						}
					}
				case *ast.CallExpr:
					if m := isFetch(v); m != "" && fetches == "" {
						fetches = m
					}
				}
				return true
			})
			// 警告は関数の最上位の文で呼ぶこと（if・closure の中では、出ない経路が生まれる）。
			for _, st := range fd.Body.List {
				es, ok := st.(*ast.ExprStmt)
				if !ok {
					continue
				}
				v, ok := es.X.(*ast.CallExpr)
				if !ok {
					continue
				}
				{
					id, ok := v.Fun.(*ast.Ident)
					if !ok || !warnHelpers[id.Name] || len(v.Args) < 2 {
						continue
					}
					if id.Name == "warnScheduled" && (len(v.Args) < 3 || !isTimeNow(v.Args[2])) {
						t.Errorf("%s: warnScheduled に今の時刻（time.Now()）を渡していない", fd.Name.Name)
					}
					sel, ok := v.Args[0].(*ast.SelectorExpr)
					if !ok || rootName(sel) != "os" || sel.Sel.Name != "Stderr" {
						notStderr = id.Name
					}
					if result != "" && rootName(v.Args[1]) == result {
						warned = true
					}
				}
			}
			if fetches == "" {
				continue
			}
			checked[fd.Name.Name] = true
			if notStderr != "" {
				t.Errorf("%s: %s の出し先が os.Stderr ではない（stdout に出すと -json の出力が壊れる）", fd.Name.Name, notStderr)
			}
			if !warned {
				t.Errorf("%s: %s で取った一覧（%q）を、読めなかった blocks の警告（warnUnreadableMessages / warnUnreadableBlocks / warnScheduled）に通していない", fd.Name.Name, fetches, result)
			}
		}
	}
	// 読み取りの canary: 数え方が壊れて 0 件になると、上の検査が全部素通りする。
	for _, fn := range []string{"cmdHistory", "cmdThread", "cmdSearch", "cmdScheduledMessages"} {
		if !checked[fn] {
			t.Errorf("%s を本文を取る関数として数えていない（数え方が壊れている）: %v", fn, checked)
		}
	}
}

// 発言の側: 読めなかった bot の発言だけを数える（history・thread・search が使う）。
func TestWarnUnreadableMessages(t *testing.T) {
	var buf bytes.Buffer
	warnUnreadableMessages(&buf, []slack.Message{{BlocksUnreadable: true}, {BotID: "B1"}, {}})
	if got := buf.String(); !strings.Contains(got, "警告: 一覧のうち 1 件の本文（blocks）を読めませんでした") || !strings.Contains(got, "blocks_unreadable") {
		t.Errorf("警告が違う: %q", got)
	}
	buf.Reset()
	warnUnreadableMessages(&buf, []slack.Message{{BotID: "B1"}, {}})
	if buf.Len() != 0 {
		t.Errorf("読めたのに警告を出した: %q", buf.String())
	}
}

// -match: 本文を読めなかった予約は照合できないので落とさない（警告が言う行が一覧から消えないように）。
func TestSelectScheduledKeepsUnreadable(t *testing.T) {
	posts := []slack.ScheduledMessage{
		{ID: "DrMATCH", Time: 1, Text: "定例の案内"},
		{ID: "DrOTHER", Time: 2, Text: "別件"},
		{ID: "DrEMPTY", Time: 3},
		{ID: "DrBROKEN", Time: 4, BlocksUnreadable: true},
	}
	var ids []string
	for _, p := range selectScheduled(posts, "定例") {
		ids = append(ids, p.ID)
	}
	if strings.Join(ids, ",") != "DrMATCH,DrBROKEN" {
		t.Errorf("-match 定例 = %v（当たったものと、読めなかったもの）", ids)
	}
}

// 予約投稿の警告: 時刻を過ぎた予約を ID で数えて 1 行（今の時刻は引数で渡し、壁時計に依らない）。読めなかった件数の警告も同じ関数から出す。
func TestWarnScheduled(t *testing.T) {
	now := time.Unix(1797299764, 0) // 2026-12-15 10:56:04 JST
	posts := []slack.ScheduledMessage{
		{ID: "DrPAST", Channel: "D0SELF", Time: 1797299700},
		{ID: "DrPAST", Channel: "C0TWO", Time: 1797299700}, // 宛先が 2 つでも 1 件
		{ID: "DrPAST2", Time: 1797299763, BlocksUnreadable: true},
		{ID: "DrNOW", Time: 1797299764}, // ちょうど今は、まだ過ぎていない
		{ID: "DrFUTURE", Time: 1797303600},
	}
	var buf bytes.Buffer
	warnScheduled(&buf, posts, now)
	got := buf.String()
	if !strings.Contains(got, "警告: 時刻を過ぎても送られていない予約が 2 件あります") {
		t.Errorf("時刻を過ぎた予約の警告が違う: %q", got)
	}
	if !strings.Contains(got, "警告: 一覧のうち 1 件の本文（blocks）を読めませんでした") {
		t.Errorf("読めなかった件数の警告が無い: %q", got)
	}
	if strings.Count(got, "\n") != 2 {
		t.Errorf("警告は 2 行のはず: %q", got)
	}

	buf.Reset()
	warnScheduled(&buf, posts[3:], now)
	if buf.Len() != 0 {
		t.Errorf("過ぎた予約も読めない本文も無いのに警告した: %q", buf.String())
	}
}
