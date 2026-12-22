package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

func rootsForTest(t *testing.T, names ...string) {
	t.Helper()
	dirs, order, multi := rootDirs, rootDirOrder, multiDir
	t.Cleanup(func() { rootDirs, rootDirOrder, multiDir = dirs, order, multi })
	rootDirOrder, multiDir = names, len(names) > 1
	rootDirs = map[string]string{}
	for _, name := range names {
		rootDirs[name] = t.TempDir()
	}
}

func put(t *testing.T, root, name, text string) {
	t.Helper()
	path := filepath.Join(rootDirs[root], name)
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0644); err != nil {
		t.Fatal(err)
	}
}

func request(t *testing.T, handler http.HandlerFunc, target string, status int) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	handler(rec, httptest.NewRequest(http.MethodGet, target, nil))
	if rec.Code != status {
		t.Fatalf("%s: HTTP %d, want %d: %.200s", target, rec.Code, status, rec.Body.String())
	}
	return rec
}

func TestBookTree(t *testing.T) {
	rootsForTest(t, "docs", "more")
	for name, body := range map[string]string{
		"a/_SideBar.MD": "* [首页](/ReadMe.MD)", "a/ReadMe.MD": "## sub\r\n#  中文 Book  \r\n# next",
		"a/introduction.md": "# intro", "a/index.md": "# index", "a/nested/_sidebar.md": "",
		"b/_sidebar.md": "", "b/introduction.MD": "no title", "b/index.md": "# skipped",
		"c/_sidebar.md": "", "c/INDEX.md": "# C", "d/_sidebar.md": "", "d/sub/README.md": "# nested",
		".hidden/x.md": "", "empty/a.txt": "", "z.md": "",
	} {
		put(t, "docs", name, body)
	}
	tree, err := buildTree(rootDirs["docs"], "docs")
	if err != nil {
		t.Fatal(err)
	}
	if tree.HasSidebar || len(tree.Children) != 5 {
		t.Fatalf("unexpected tree: %+v", tree)
	}
	for i, want := range []struct {
		dir, sidebar, entry, title string
		count                      int
	}{
		{"a", "docs/a/_SideBar.MD", "docs/a/ReadMe.MD", "中文 Book", 4},
		{"b", "docs/b/_sidebar.md", "docs/b/introduction.MD", "b", 2},
		{"c", "docs/c/_sidebar.md", "docs/c/INDEX.md", "C", 1},
		{"d", "docs/d/_sidebar.md", "", "d", 1},
	} {
		got := tree.Children[i]
		if !got.HasSidebar || got.Name != want.dir || got.Sidebar != want.sidebar || got.Entry != want.entry || got.Title != want.title || len(got.Children) != want.count {
			t.Errorf("got %+v, want %+v", got, want)
		}
	}
	if nested := tree.Children[0].Children[0]; !nested.HasSidebar || len(nested.Children) != 0 || nested.Path != "docs/a/nested" {
		t.Fatalf("sidebar-only book: %+v", nested)
	}
	rec := request(t, treeHandler, "/api/tree", 200)
	var nodes []*FileNode
	if err := json.Unmarshal(rec.Body.Bytes(), &nodes); err != nil || len(nodes) != 2 || nodes[0].Name != "docs" || nodes[1].Path != "more" || !reflect.DeepEqual(nodes[0].Children, tree.Children) {
		t.Fatalf("multi-root tree: %v %s", err, rec.Body)
	}
}

func TestSingleRootBook(t *testing.T) {
	rootsForTest(t, "docs")
	put(t, "docs", "_sidebar.md", "* [入口](index.md)")
	if got := request(t, treeHandler, "/api/tree", 200).Body.String(); got != "[]\n" {
		t.Fatal(got)
	}
	put(t, "docs", "index.md", "# 标题 + title")
	rec := request(t, treeHandler, "/api/tree", 200)
	h := rec.Header()
	if h.Get("X-Root-Title") != url.QueryEscape("标题 + title") || h.Get("X-Root-Sidebar") != "_sidebar.md" || h.Get("X-Root-Entry") != "index.md" || strings.Contains(rec.Body.String(), "_sidebar") {
		t.Fatalf("%v %s", h, rec.Body)
	}
	put(t, "docs", "index.md", strings.Repeat("x", 4096)+"\n# too late")
	if title := extractFirstH1(filepath.Join(rootDirs["docs"], "index.md")); title != "" {
		t.Fatal(title)
	}
}

func TestScopedHandlers(t *testing.T) {
	for _, names := range [][]string{{"docs"}, {"docs", "other"}} {
		t.Run(strings.Join(names, "+"), func(t *testing.T) {
			rootsForTest(t, names...)
			prefix := ""
			if multiDir {
				prefix = "docs/"
				request(t, fileHandler, "/api/file?path=missing/f.md", 404)
				request(t, searchHandler, "/api/search?q=x&scope=missing", 404)
			}
			put(t, "docs", "book/_sidebar.md", "* [入口](/x.md)")
			put(t, "docs", "book/image.png", "image")
			if got := request(t, fileHandler, "/api/file?path="+prefix+"book/_sidebar.md", 200).Body.String(); got != "* [入口](/x.md)" {
				t.Fatal(got)
			}
			request(t, fileHandler, "/api/file", 400)
			request(t, fileHandler, "/api/file?path="+prefix+"missing.md", 404)
			request(t, fileHandler, "/api/file?path="+prefix+"book/image.png", 403)
			request(t, fileHandler, "/api/file?path="+prefix+"%2e%2e%2fx.md", 403)
			request(t, searchHandler, "/api/search?q=x&scope="+prefix+"../other", 403)
			request(t, searchHandler, "/api/search?q=x&scope="+prefix+"book/image.png", 404)
			request(t, searchHandler, "/api/search?q=x&scope="+prefix+"missing", 404)
			rec := request(t, indexHandler, "/"+prefix+"book/image.png", 200)
			if rec.Body.String() != "image" {
				t.Fatal("asset missing")
			}
			if got := rec.Header().Get("Cache-Control"); got != "no-cache" {
				t.Fatalf("asset Cache-Control = %q, want %q", got, "no-cache")
			}
			if assetHandler(httptest.NewRecorder(), httptest.NewRequest("GET", "/"+prefix+"../image.png", nil)) {
				t.Fatal("asset escaped root")
			}
			if err := os.Symlink(t.TempDir(), filepath.Join(rootDirs["docs"], "escape")); err != nil {
				t.Fatal(err)
			}
			request(t, searchHandler, "/api/search?q=x&scope="+prefix+"escape", 403)
		})
	}
}

func search(t *testing.T, query string) []SearchResult {
	t.Helper()
	rec := request(t, searchHandler, "/api/search?"+query, 200)
	if rec.Header().Get("Content-Type") != "application/json" || rec.Header().Get("Cache-Control") != "no-cache" {
		t.Fatal(rec.Header())
	}
	var results []SearchResult
	if err := json.Unmarshal(rec.Body.Bytes(), &results); err != nil || results == nil {
		t.Fatalf("invalid results: %v %s", err, rec.Body)
	}
	return results
}

func TestSearch(t *testing.T) {
	rootsForTest(t, "z", "docs")
	for name, body := range map[string]string{
		"a.md": "needle", "book/Needle.MD": "# Other", "book/z.md": "# NEEDLE 标题",
		"book/b.md":       "# text\n" + strings.Repeat("汉", 150) + "中\t  文 needle 中文" + strings.Repeat("界", 140) + "\nneedle\nneedle\nneedle",
		"book/.hidden.md": "needle", "book/.private/x.md": "needle", "book/_SIDEBAR.md": "needle",
		"book/large.md": "needle" + strings.Repeat("x", maxSearchSize), "book/a.txt": "needle",
	} {
		put(t, "docs", name, body)
	}
	put(t, "z", "extra.md", "NEEDLE")
	results := search(t, "q=+nEeDle+")
	var paths []string
	for _, r := range results {
		paths = append(paths, r.Path)
	}
	want := []string{"docs/book/Needle.MD", "docs/book/z.md", "docs/a.md", "docs/book/b.md", "z/extra.md"}
	if !reflect.DeepEqual(paths, want) || results[0].Matches == nil || len(results[0].Matches) != 0 || results[1].Title != "NEEDLE 标题" {
		t.Fatalf("%+v", results)
	}
	matches := results[3].Matches
	if len(matches) != 3 || matches[0].Line != 2 || matches[2].Line != 4 {
		t.Fatal(matches)
	}
	snip := matches[0].Snippet
	if !strings.Contains(snip, "中 文 needle 中文") || !strings.HasPrefix(snip, "...") || !strings.HasSuffix(snip, "...") || strings.ContainsRune(snip, utf8.RuneError) || utf8.RuneCountInString(snip) > 120 {
		t.Fatal(snip)
	}
	if got := search(t, "scope=docs/book&q="+url.QueryEscape("中文")); len(got) != 1 || got[0].Path != "docs/book/b.md" {
		t.Fatal(got)
	}
	if got := search(t, "scope=docs/book&q=needle"); len(got) != 3 {
		t.Fatal(got)
	}
	if got := search(t, "scope=z&q=needle"); len(got) != 1 || got[0].Path != "z/extra.md" {
		t.Fatal(got)
	}
	request(t, searchHandler, "/api/search?q=x&scope=docs/book/.private", 403)
	for _, q := range []string{"q=++", "q=absent"} {
		if got := search(t, q); len(got) != 0 {
			t.Fatal(got)
		}
	}
}

func TestSearchLimits(t *testing.T) {
	rootsForTest(t, "single")
	for i := 0; i < 105; i++ {
		put(t, "single", fmt.Sprintf("book/%03d.md", i), "hit")
	}
	for param, want := range map[string]int{"": 50, "bad": 50, "0": 1, "-1": 1, "3": 3, "1000": 100} {
		got := search(t, "q=hit&scope=book&limit="+param)
		if len(got) != want || got[0].Path != "book/000.md" {
			t.Errorf("limit %q: got %d results", param, len(got))
		}
	}
	req := httptest.NewRequest("GET", "/api/search?q=hit", nil)
	ctx, cancel := context.WithCancel(req.Context())
	cancel()
	rec := httptest.NewRecorder()
	searchHandler(rec, req.WithContext(ctx))
	if rec.Body.Len() != 0 {
		t.Fatal("cancelled search wrote results")
	}
}

func TestSearchSingleRootLongLine(t *testing.T) {
	rootsForTest(t, "single")
	put(t, "single", "chapter.md", "~~~sh\n# example\n~~~\n# Real title\n"+strings.Repeat("a", 70000)+"尾部")
	for _, scope := range []string{"", "&scope=."} {
		got := search(t, "q="+url.QueryEscape("尾部")+scope)
		if len(got) != 1 || got[0].Path != "chapter.md" || got[0].Title != "Real title" {
			t.Fatalf("single-root search %q: %+v", scope, got)
		}
		if matches := got[0].Matches; len(matches) != 1 || matches[0].Line != 5 || !strings.HasSuffix(matches[0].Snippet, "尾部") {
			t.Fatalf("long line: %+v", matches)
		}
	}
}
