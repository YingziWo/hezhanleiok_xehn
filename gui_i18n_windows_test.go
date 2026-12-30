//go:build windows

package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"unicode"
)

func i18nMapKeys(t *testing.T, f *ast.File, name string) map[string]bool {
	t.Helper()
	for _, d := range f.Decls {
		gen, ok := d.(*ast.GenDecl)
		if !ok {
			continue
		}
		for _, s := range gen.Specs {
			vs, ok := s.(*ast.ValueSpec)
			if !ok || len(vs.Values) == 0 || vs.Names[0].Name != name {
				continue
			}
			m := map[string]bool{}
			for _, e := range vs.Values[0].(*ast.CompositeLit).Elts {
				kv := e.(*ast.KeyValueExpr)
				key, err := strconv.Unquote(kv.Key.(*ast.BasicLit).Value)
				if err != nil {
					t.Fatal(err)
				}
				m[key] = true
			}
			return m
		}
	}
	t.Fatalf("找不到翻译表 %s", name)
	return nil
}

func hasHanText(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}

// TestEnglishTranslationsCoverAllLiteralUIKeys 静态审计所有 gui*.go 中传给
// tr/trf 的字面中文键，确保英文模式不再因缺映射回退成中文。
func TestEnglishTranslationsCoverAllLiteralUIKeys(t *testing.T) {
	files, err := filepath.Glob("gui*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	var i18nFile *ast.File
	for _, p := range files {
		if strings.HasSuffix(p, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, p, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		if p == "gui_i18n_windows.go" {
			i18nFile = f
		}
	}
	if i18nFile == nil {
		t.Fatal("未找到 gui_i18n_windows.go")
	}
	stringsTbl := i18nMapKeys(t, i18nFile, "enStrings")
	formatsTbl := i18nMapKeys(t, i18nFile, "enFormats")
	for _, p := range files {
		if strings.HasSuffix(p, "_test.go") || p == "gui_i18n_windows.go" {
			continue
		}
		f, err := parser.ParseFile(fset, p, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			ce, ok := n.(*ast.CallExpr)
			if !ok || len(ce.Args) == 0 {
				return true
			}
			id, ok := ce.Fun.(*ast.Ident)
			if !ok || (id.Name != "tr" && id.Name != "trf") {
				return true
			}
			lit, ok := ce.Args[0].(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			key, err := strconv.Unquote(lit.Value)
			if err != nil || !hasHanText(key) {
				return true
			}
			if id.Name == "tr" && !stringsTbl[key] {
				t.Errorf("%s: tr 缺少英文映射：%q", p, key)
			}
			if id.Name == "trf" && !formatsTbl[key] {
				t.Errorf("%s: trf 缺少英文映射：%q", p, key)
			}
			return true
		})
	}
}

// TestLanguageSwitchUsesEnglishAndBackToChinese 覆盖截图中残留中文的键，并
// 确认切回中文后 tr/trf 原样返回中文键，不破坏中文界面。
func TestLanguageSwitchUsesEnglishAndBackToChinese(t *testing.T) {
	old := uiLang
	defer func() { uiLang = old }()

	uiLang = langEN
	checks := map[string]string{
		"切换连接模式 · 管理节点与分组": "Switch connection mode · Manage nodes & groups",
		"连接模式":       "Connection mode",
		"当前节点":       "Current node",
		"自动选择（推荐）":   "Automatic (recommended)",
		"国家 / 地区":    "Country / region",
		"点击右侧按钮检查更新": "Click the button on the right to check for updates",
	}
	for key, want := range checks {
		if got := tr(key); got != want {
			t.Errorf("英文 tr(%q)=%q，期望 %q", key, got, want)
		}
	}
	if got := trf("WARP 端点 %d", 0); got != "0 WARP endpoints" {
		t.Errorf("英文 WARP 计数=%q", got)
	}
	if got := trf("其它设备填 %s:%d（HTTP 与 SOCKS5 同端口）", "192.168.1.2", 7890); got != "Other devices: 192.168.1.2:7890 (HTTP and SOCKS5 share this port)" {
		t.Errorf("英文局域网提示=%q", got)
	}
	for page, want := range map[string]string{
		pageHome:     "Overview · Status · Node",
		pageNodes:    "Switch connection mode · Manage nodes & groups",
		pageSettings: "Capture · Routing · Exit & startup",
		pageAbout:    "Open-source license · Core engine hash verification",
		pageLogs:     "Runtime log · Sessions · Diagnostics",
	} {
		u := &natUI{m: &natModel{page: page}}
		if got := tr(u.pageSubtitle()); got != want {
			t.Errorf("英文 %s 页面副标题=%q，期望 %q", page, got, want)
		}
	}

	uiLang = langZH
	if got := tr("连接模式"); got != "连接模式" {
		t.Errorf("切回中文后 tr=%q", got)
	}
	if got := trf("WARP 端点 %d", 0); got != "WARP 端点 0" {
		t.Errorf("切回中文后 trf=%q", got)
	}
}
