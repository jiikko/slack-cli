package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// notListCommands は一覧を取らないコマンド（TestListCommandsHandleTruncation の対象外）と、その理由。
var notListCommands = map[string]string{
	"cmdSearch": "1 回で 1 ページだけを取り、続きは -page で選ばせる（取得の打ち切りが無い）",
	"cmdFile":   "ファイルを 1 つ落とす（一覧ではない）",
	"cmdWhoami": "接続の確認だけ",
	"cmdConfig": "設定ファイルの表示・編集（Slack から一覧を取らない）",
	"cmdSetup":  "対話式の初期設定（Slack から一覧を取らない）",
}

// dispatchedCommands は main の振り分け（switch cmd）から、コマンド名（case の最初の文字列）→ 呼ぶ関数を読む。
// 関数を呼ばない case（help）は関数名を空にする。
func dispatchedCommands(t *testing.T) map[string]string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), "main.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, d := range f.Decls {
		fd, ok := d.(*ast.FuncDecl)
		if !ok || fd.Name.Name != "main" {
			continue
		}
		ast.Inspect(fd, func(n ast.Node) bool {
			sw, ok := n.(*ast.SwitchStmt)
			if !ok {
				return true
			}
			if tag, ok := sw.Tag.(*ast.Ident); !ok || tag.Name != "cmd" {
				return true
			}
			for _, s := range sw.Body.List {
				cc := s.(*ast.CaseClause)
				if len(cc.List) == 0 {
					continue // default
				}
				lit, ok := cc.List[0].(*ast.BasicLit)
				if !ok {
					t.Fatalf("case の最初が文字列ではない: %T", cc.List[0])
				}
				name, err := strconv.Unquote(lit.Value)
				if err != nil {
					t.Fatal(err)
				}
				fn := ""
				for _, st := range cc.Body {
					ast.Inspect(st, func(n ast.Node) bool {
						if call, ok := n.(*ast.CallExpr); ok {
							if id, ok := call.Fun.(*ast.Ident); ok && strings.HasPrefix(id.Name, "cmd") && fn == "" {
								fn = id.Name
							}
						}
						return true
					})
				}
				out[name] = fn
			}
			return false
		})
	}
	return out
}

// openSessionCallers はパッケージの（テストでない）ファイルで openSession を呼ぶ関数を、ファイル → 関数名で返す。
func openSessionCallers(t *testing.T) map[string][]string {
	t.Helper()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]string{}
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
			if !ok || fd.Body == nil || fd.Name.Name == "openSession" {
				continue
			}
			calls := false
			ast.Inspect(fd.Body, func(n ast.Node) bool {
				if call, ok := n.(*ast.CallExpr); ok {
					if id, ok := call.Fun.(*ast.Ident); ok && id.Name == "openSession" {
						calls = true
					}
				}
				return true
			})
			if calls {
				out[file] = append(out[file], fd.Name.Name)
			}
		}
	}
	return out
}

// 🚨 コマンドを足したら、全コマンドに掛けている検査の一覧にも入れること。
// 一覧は手で書いたもので、入れ忘れたコマンドは検査されないまま緑になる（ls の関数を別に持っていた間の scheduled-messages、
// root の help の検査から漏れていた file、接続の前の検査から漏れていた file がそうだった）。
// このテストは main の振り分けと openSession の呼び出しから対象を数え、一覧と両方向に突き合わせる。
func TestCommandListsCoverDispatch(t *testing.T) {
	dispatch := dispatchedCommands(t)
	// 読み取りの canary: 振り分けの読み方が壊れて 0 件になると、下の突き合わせが全部素通りする。
	if dispatch["search"] != "cmdSearch" || dispatch["help"] != "" {
		t.Fatalf("main の振り分けを読めていない: %v", dispatch)
	}

	// root の help の一覧 ↔ 振り分けのコマンド名。
	for name := range dispatch {
		if !slices.Contains(topUsageSubcommands, name) {
			t.Errorf("サブコマンド %q が root の help の検査の一覧（topUsageSubcommands）に無い", name)
		}
	}
	for _, name := range topUsageSubcommands {
		if _, ok := dispatch[name]; !ok {
			t.Errorf("topUsageSubcommands の %q が main の振り分けに無い", name)
		}
	}

	// 打ち切りの検査の一覧 ↔ 振り分けの関数。どのコマンドも、一覧を取るか（listCommands）取らないか（notListCommands）のどちらかに入れる。
	fns := map[string]bool{}
	for _, fn := range dispatch {
		if fn == "" {
			continue
		}
		fns[fn] = true
		_, list := listCommands[fn]
		_, notList := notListCommands[fn]
		switch {
		case list && notList:
			t.Errorf("%s が listCommands と notListCommands の両方にある", fn)
		case !list && !notList:
			t.Errorf("%s が listCommands（打ち切りの検査）にも notListCommands（対象外）にも無い", fn)
		}
	}
	for fn := range listCommands {
		if !fns[fn] {
			t.Errorf("listCommands の %s が main の振り分けに無い", fn)
		}
	}
	for fn := range notListCommands {
		if !fns[fn] {
			t.Errorf("notListCommands の %s が main の振り分けに無い", fn)
		}
	}

	// 接続の前の検査の一覧 ↔ openSession を呼ぶ関数。
	callers := openSessionCallers(t)
	if !slices.Contains(callers["search.go"], "cmdSearch") {
		t.Fatalf("openSession の呼び出しを読めていない: %v", callers)
	}
	for file, got := range callers {
		for _, fn := range got {
			if !slices.Contains(sessionCommands[file], fn) {
				t.Errorf("%s の %s は openSession を呼ぶが、接続の前の検査の一覧（sessionCommands）に無い", file, fn)
			}
		}
	}
	for file, want := range sessionCommands {
		for _, fn := range want {
			if !slices.Contains(callers[file], fn) {
				t.Errorf("sessionCommands の %s の %s は openSession を呼んでいない", file, fn)
			}
		}
	}
}
