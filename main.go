package main

import (
	"bufio"
	"context"
	"embed"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

//go:embed index.html
var indexHTML []byte

//go:embed static
var staticFiles embed.FS

type FileNode struct {
	Name       string      `json:"name"`
	Path       string      `json:"path"`
	IsDir      bool        `json:"isDir"`
	HasSidebar bool        `json:"hasSidebar,omitempty"`
	Sidebar    string      `json:"sidebar,omitempty"`
	Entry      string      `json:"entry,omitempty"`
	Title      string      `json:"title,omitempty"`
	Children   []*FileNode `json:"children,omitempty"`
}

// stringSlice implements flag.Value for repeatable -dir flags.
type stringSlice []string

func (s *stringSlice) String() string { return strings.Join(*s, ", ") }
func (s *stringSlice) Set(v string) error {
	*s = append(*s, v)
	return nil
}

// rootDirs maps display name → absolute path (ordered by insertion via rootDirOrder).
var rootDirs map[string]string
var rootDirOrder []string // preserves order for deterministic output
var multiDir bool         // true when more than one -dir was given

func buildTree(absDir, relBase string) (*FileNode, error) {
	entries, err := os.ReadDir(absDir)
	if err != nil {
		return nil, err
	}

	name := filepath.Base(absDir)
	if relBase != "" {
		name = filepath.Base(relBase)
	}
	node := &FileNode{Name: name, Path: relBase, IsDir: true}

	var dirs, files []*FileNode
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		childRel := filepath.ToSlash(filepath.Join(relBase, name))

		if entry.IsDir() {
			child, err := buildTree(filepath.Join(absDir, name), childRel)
			if err != nil {
				continue
			}
			if child != nil && (len(child.Children) > 0 || child.HasSidebar) {
				dirs = append(dirs, child)
			}
		} else if strings.HasSuffix(strings.ToLower(name), ".md") {
			if strings.EqualFold(name, "_sidebar.md") {
				node.HasSidebar = true
				node.Sidebar = childRel
				continue
			}
			files = append(files, &FileNode{
				Name: name,
				Path: childRel,
			})
		}
	}

	// ReadDir already sorts by name within each group.
	node.Children = append(dirs, files...)
	if !node.HasSidebar {
		return node, nil
	}
	node.Title = node.Name
	for _, preferred := range []string{"readme.md", "introduction.md", "index.md"} {
		for _, f := range files {
			if !strings.EqualFold(f.Name, preferred) {
				continue
			}
			node.Entry = f.Path
			if title := extractFirstH1(filepath.Join(absDir, f.Name)); title != "" {
				node.Title = title
			}
			return node, nil
		}
	}
	return node, nil
}

const headingBytes = 4096

func extractFirstH1(absFile string) string {
	info, err := os.Lstat(absFile)
	if err != nil || !info.Mode().IsRegular() {
		return ""
	}
	f, err := os.Open(absFile)
	if err != nil {
		return ""
	}
	defer f.Close()
	prefix, _ := io.ReadAll(io.LimitReader(f, headingBytes))
	return firstH1(string(prefix))
}

func firstH1(prefix string) string {
	var fence string
	for line := range strings.SplitSeq(strings.TrimPrefix(prefix, "\uFEFF"), "\n") {
		if strings.HasPrefix(line, "    ") || strings.HasPrefix(line, "\t") {
			continue
		}
		line = strings.TrimSpace(line)
		if fence != "" {
			if strings.HasPrefix(line, fence) && strings.Trim(line, fence[:1]) == "" {
				fence = ""
			}
			continue
		}
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			fence = strings.TrimSuffix(line, strings.TrimLeft(line, line[:1]))
			continue
		}
		if strings.HasPrefix(line, "# ") || strings.HasPrefix(line, "#\t") {
			return strings.ToValidUTF8(strings.TrimSpace(line[2:]), "")
		}
	}
	return ""
}

func treeHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-cache")

	if !multiDir {
		// Single dir: compatible with original behavior — return children directly.
		absPath := rootDirs[rootDirOrder[0]]
		tree, err := buildTree(absPath, "")
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if tree.HasSidebar {
			w.Header().Set("X-Root-Sidebar", tree.Sidebar)
			w.Header().Set("X-Root-Entry", tree.Entry)
			w.Header().Set("X-Root-Title", url.QueryEscape(tree.Title))
		}
		if tree.Children == nil {
			tree.Children = []*FileNode{}
		}
		json.NewEncoder(w).Encode(tree.Children)
		return
	}

	// Multiple dirs: each dir becomes a top-level folder node.
	w.Header().Set("X-Multi-Dir", "1")
	roots := make([]*FileNode, 0, len(rootDirOrder))
	for _, name := range rootDirOrder {
		absPath := rootDirs[name]
		tree, err := buildTree(absPath, name)
		if err != nil {
			log.Printf("warning: skipping %s: %v", absPath, err)
			continue
		}
		roots = append(roots, tree)
	}
	json.NewEncoder(w).Encode(roots)
}

// resolveScopedPath keeps the public root name separate from the disk path.
func resolveScopedPath(reqPath string) (absRoot, absPath string, status int, err error) {
	name, rel := rootDirOrder[0], reqPath
	if multiDir {
		name, rel, _ = strings.Cut(reqPath, "/")
		if _, ok := rootDirs[name]; !ok {
			return "", "", http.StatusNotFound, fmt.Errorf("unknown root: %s", name)
		}
	}
	absRoot = filepath.Clean(rootDirs[name])
	absPath = filepath.Join(absRoot, rel)
	inside := func(root, path string) bool {
		return path == root || strings.HasPrefix(path, root+string(os.PathSeparator)) || root == string(os.PathSeparator)
	}
	if !inside(absRoot, absPath) {
		return "", "", http.StatusForbidden, fmt.Errorf("forbidden")
	}
	// Reject existing links that redirect outside this root. Callers handle missing paths.
	if target, e := filepath.EvalSymlinks(absPath); e == nil {
		root, e := filepath.EvalSymlinks(absRoot)
		if e != nil || !inside(root, target) {
			return "", "", http.StatusForbidden, fmt.Errorf("forbidden")
		}
	}
	return absRoot, absPath, http.StatusOK, nil
}

func fileHandler(w http.ResponseWriter, r *http.Request) {
	relPath := r.URL.Query().Get("path")
	if relPath == "" {
		http.Error(w, "missing path", http.StatusBadRequest)
		return
	}

	_, absPath, status, err := resolveScopedPath(relPath)
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}
	if !strings.HasSuffix(strings.ToLower(absPath), ".md") {
		http.Error(w, "only .md files are allowed", http.StatusForbidden)
		return
	}

	content, err := os.ReadFile(absPath)
	if err != nil {
		http.Error(w, "file not found", http.StatusNotFound)
		return
	}

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Write(content)
}

// assetHandler tries to serve a static asset (images, pdf) from a root dir.
// Returns true if the response has been written.
func assetHandler(w http.ResponseWriter, r *http.Request) bool {
	urlPath := strings.TrimPrefix(r.URL.Path, "/")
	if urlPath == "" {
		return false
	}
	decoded, err := url.PathUnescape(urlPath)
	if err != nil {
		decoded = urlPath
	}

	ext := strings.ToLower(filepath.Ext(decoded))
	allowed := map[string]bool{
		".png": true, ".jpg": true, ".jpeg": true, ".gif": true,
		".svg": true, ".webp": true, ".bmp": true, ".ico": true,
		".pdf": true,
	}
	if !allowed[ext] {
		return false
	}

	_, absPath, _, err := resolveScopedPath(decoded)
	if err != nil {
		return false
	}
	info, err := os.Stat(absPath)
	if err != nil || info.IsDir() {
		return false
	}

	w.Header().Set("Cache-Control", "no-cache")
	http.ServeFile(w, r, absPath)
	return true
}

type SearchMatch struct {
	Line    int    `json:"line"`
	Snippet string `json:"snippet"`
}

type SearchResult struct {
	Path    string        `json:"path"`
	Title   string        `json:"title"`
	Matches []SearchMatch `json:"matches"`
}

const maxSearchSize = 4 << 20

func snippet(line string, offset int) string {
	// offset is a rune index in the original line, before whitespace folding.
	const width = 114 // reserve space for both ellipses
	runes := []rune(line)
	start := min(max(offset-40, 0), max(len(runes)-width, 0))
	end := min(start+width, len(runes))
	text := strings.Join(strings.Fields(string(runes[start:end])), " ")
	if start > 0 {
		text = "..." + text
	}
	if end < len(runes) {
		text += "..."
	}
	return text
}

func searchFile(ctx context.Context, abs, path, query string) (SearchResult, bool) {
	f, err := os.Open(abs)
	if err != nil {
		return SearchResult{}, false
	}
	defer f.Close()
	reader := bufio.NewReaderSize(io.LimitReader(f, maxSearchSize+1), headingBytes)
	prefix, _ := reader.Peek(headingBytes)
	result := SearchResult{Path: path, Title: firstH1(string(prefix)), Matches: []SearchMatch{}}
	if result.Title == "" {
		result.Title = filepath.Base(path)
	}
	primary := strings.Contains(strings.ToLower(path), query) || strings.Contains(strings.ToLower(result.Title), query)
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(nil, maxSearchSize+1)
	for line := 1; scanner.Scan(); line++ {
		if ctx.Err() != nil {
			return SearchResult{}, false
		}
		text := scanner.Text()
		lower := strings.ToLower(text)
		if pos := strings.Index(lower, query); pos >= 0 {
			result.Matches = append(result.Matches, SearchMatch{line, snippet(text, utf8.RuneCountInString(lower[:pos]))})
			if len(result.Matches) == 3 {
				break
			}
		}
	}
	return result, primary
}

// Walk only visible Markdown files. WalkDir does not follow links below dir.
func walkMarkdown(ctx context.Context, dir, prefix string, visit func(abs, public string)) error {
	// Allow a configured root to itself be a symlink.
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return err
	}
	return filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil || path == dir {
			return nil
		}
		name := d.Name()
		if strings.HasPrefix(name, ".") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || !strings.EqualFold(filepath.Ext(name), ".md") || strings.EqualFold(name, "_sidebar.md") {
			return nil
		}
		info, err := d.Info()
		if err != nil || info.Size() > maxSearchSize {
			return nil
		}
		sub, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		visit(path, filepath.ToSlash(filepath.Join(prefix, sub)))
		return nil
	})
}

func searchHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-cache")
	params := r.URL.Query()
	query := strings.ToLower(strings.TrimSpace(params.Get("q")))
	if query == "" {
		json.NewEncoder(w).Encode([]SearchResult{})
		return
	}
	limit, err := strconv.Atoi(params.Get("limit"))
	if err != nil {
		limit = 50
	}
	limit = min(max(limit, 1), 100)

	type searchScope struct{ dir, prefix string }
	var scopes []searchScope
	if scope := params.Get("scope"); scope != "" {
		root, dir, status, err := resolveScopedPath(scope)
		if err != nil {
			http.Error(w, err.Error(), status)
			return
		}
		info, err := os.Stat(dir)
		if err != nil || !info.IsDir() {
			http.Error(w, "directory not found", http.StatusNotFound)
			return
		}
		rel, err := filepath.Rel(root, dir)
		if err != nil || (rel != "." && strings.Contains("/"+filepath.ToSlash(rel), "/.")) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if multiDir {
			name, _, _ := strings.Cut(scope, "/")
			rel = filepath.Join(name, rel)
		}
		scopes = append(scopes, searchScope{dir, rel})
	} else {
		for _, name := range rootDirOrder {
			prefix := ""
			if multiDir {
				prefix = name
			}
			scopes = append(scopes, searchScope{rootDirs[name], prefix})
		}
	}

	ctx := r.Context()
	primary := []SearchResult{}
	var body []SearchResult
	for _, scope := range scopes {
		err := walkMarkdown(ctx, scope.dir, scope.prefix, func(abs, public string) {
			result, top := searchFile(ctx, abs, public, query)
			if top {
				primary = append(primary, result)
			} else if len(result.Matches) > 0 {
				body = append(body, result)
			}
		})
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			log.Printf("search: skipping %s: %v", scope.dir, err)
		}
	}

	for _, group := range [][]SearchResult{primary, body} {
		sort.SliceStable(group, func(i, j int) bool { return group[i].Path < group[j].Path })
	}
	results := append(primary, body...)
	json.NewEncoder(w).Encode(results[:min(len(results), limit)])
}

func indexHandler(w http.ResponseWriter, r *http.Request) {
	if assetHandler(w, r) {
		return
	}
	// Serve the SPA for all non-API paths so that direct .md URLs
	// like /3fs/ch03/3.1/ibsocket.md work via JS routing.
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	w.Write(indexHTML)
}

func main() {
	var dirs stringSlice
	flag.Var(&dirs, "dir", "root directory to serve, optionally as name=path (can be specified multiple times)")
	port := flag.Int("port", 8090, "HTTP port")
	flag.String("bind", "0.0.0.0", "bind address")
	flag.Parse()

	if len(dirs) == 0 {
		dirs = []string{".."}
	}
	multiDir = len(dirs) > 1

	// Build rootDirs map with unique display names.
	rootDirs = make(map[string]string, len(dirs))
	nameCount := make(map[string]int)
	for _, d := range dirs {
		var alias string
		if idx := strings.IndexByte(d, '='); idx > 0 {
			alias = strings.TrimSpace(d[:idx])
			d = d[idx+1:]
		}
		abs, err := filepath.Abs(d)
		if err != nil {
			log.Fatalf("invalid dir %q: %v", d, err)
		}
		name := alias
		if name == "" {
			name = filepath.Base(abs)
		}
		nameCount[name]++
		if nameCount[name] > 1 {
			name = fmt.Sprintf("%s-%d", name, nameCount[name])
		}
		rootDirs[name] = abs
		rootDirOrder = append(rootDirOrder, name)
	}

	staticFS, err := fs.Sub(staticFiles, "static")
	if err != nil {
		log.Fatalf("static fs: %v", err)
	}
	http.Handle("/static/", http.StripPrefix("/static/", http.FileServer(http.FS(staticFS))))
	http.HandleFunc("/api/tree", treeHandler)
	http.HandleFunc("/api/file", fileHandler)
	http.HandleFunc("/api/search", searchHandler)
	http.HandleFunc("/", indexHandler)

	bind := flag.Lookup("bind").Value.String()
	addr := fmt.Sprintf("%s:%d", bind, *port)
	for _, name := range rootDirOrder {
		log.Printf("Serving %s as [%s]", rootDirs[name], name)
	}
	log.Printf("Listening on http://%s", addr)
	log.Fatal(http.ListenAndServe(addr, nil))
}
