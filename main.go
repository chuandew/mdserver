package main

import (
	"embed"
	"encoding/json"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

//go:embed index.html
var indexHTML []byte

//go:embed static
var staticFiles embed.FS

type FileNode struct {
	Name     string      `json:"name"`
	Path     string      `json:"path"`
	IsDir    bool        `json:"isDir"`
	Children []*FileNode `json:"children,omitempty"`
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

	node := &FileNode{
		Name:  filepath.Base(absDir),
		Path:  relBase,
		IsDir: true,
	}

	var dirs, files []*FileNode
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		childRel := relBase + "/" + name
		if relBase == "" {
			childRel = name
		}
		childAbs := filepath.Join(absDir, name)

		if entry.IsDir() {
			child, err := buildTree(childAbs, childRel)
			if err != nil {
				continue
			}
			if child != nil && len(child.Children) > 0 {
				dirs = append(dirs, child)
			}
		} else if strings.HasSuffix(strings.ToLower(name), ".md") {
			files = append(files, &FileNode{
				Name: name,
				Path: childRel,
			})
		}
	}

	sort.Slice(dirs, func(i, j int) bool { return dirs[i].Name < dirs[j].Name })
	sort.Slice(files, func(i, j int) bool { return files[i].Name < files[j].Name })

	node.Children = append(dirs, files...)
	return node, nil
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
		json.NewEncoder(w).Encode(tree.Children)
		return
	}

	// Multiple dirs: each dir becomes a top-level folder node.
	var roots []*FileNode
	for _, name := range rootDirOrder {
		absPath := rootDirs[name]
		tree, err := buildTree(absPath, name)
		if err != nil {
			log.Printf("warning: skipping %s: %v", absPath, err)
			continue
		}
		tree.Name = name
		tree.Path = name
		roots = append(roots, tree)
	}
	json.NewEncoder(w).Encode(roots)
}

func fileHandler(w http.ResponseWriter, r *http.Request) {
	relPath := r.URL.Query().Get("path")
	if relPath == "" {
		http.Error(w, "missing path", http.StatusBadRequest)
		return
	}

	// Resolve which root dir this path belongs to.
	var rootPath string
	if multiDir {
		// First path segment is the display name of the root dir.
		seg := strings.SplitN(relPath, "/", 2)
		rp, ok := rootDirs[seg[0]]
		if !ok {
			http.Error(w, "unknown root: "+seg[0], http.StatusNotFound)
			return
		}
		rootPath = rp
		if len(seg) > 1 {
			relPath = seg[1]
		} else {
			relPath = ""
		}
	} else {
		rootPath = rootDirs[rootDirOrder[0]]
	}

	// Security: prevent path traversal
	absPath := filepath.Clean(filepath.Join(rootPath, relPath))
	absRoot := filepath.Clean(rootPath)
	if !strings.HasPrefix(absPath, absRoot+string(os.PathSeparator)) && absPath != absRoot {
		http.Error(w, "forbidden", http.StatusForbidden)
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

	var rootPath, relPath string
	if multiDir {
		seg := strings.SplitN(decoded, "/", 2)
		rp, ok := rootDirs[seg[0]]
		if !ok {
			return false
		}
		rootPath = rp
		if len(seg) > 1 {
			relPath = seg[1]
		}
	} else {
		rootPath = rootDirs[rootDirOrder[0]]
		relPath = decoded
	}

	absPath := filepath.Clean(filepath.Join(rootPath, relPath))
	absRoot := filepath.Clean(rootPath)
	if !strings.HasPrefix(absPath, absRoot+string(os.PathSeparator)) && absPath != absRoot {
		return false
	}
	info, err := os.Stat(absPath)
	if err != nil || info.IsDir() {
		return false
	}

	http.ServeFile(w, r, absPath)
	return true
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
	http.HandleFunc("/", indexHandler)

	bind := flag.Lookup("bind").Value.String()
	addr := fmt.Sprintf("%s:%d", bind, *port)
	for _, name := range rootDirOrder {
		log.Printf("Serving %s as [%s]", rootDirs[name], name)
	}
	log.Printf("Listening on http://%s", addr)
	log.Fatal(http.ListenAndServe(addr, nil))
}
