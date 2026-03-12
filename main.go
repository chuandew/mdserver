package main

import (
	"embed"
	"encoding/json"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net/http"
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

var rootDir string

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
	tree, err := buildTree(rootDir, "")
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-cache")
	json.NewEncoder(w).Encode(tree.Children)
}

func fileHandler(w http.ResponseWriter, r *http.Request) {
	relPath := r.URL.Query().Get("path")
	if relPath == "" {
		http.Error(w, "missing path", http.StatusBadRequest)
		return
	}

	// Security: prevent path traversal
	absPath := filepath.Clean(filepath.Join(rootDir, relPath))
	absRoot := filepath.Clean(rootDir)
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

func indexHandler(w http.ResponseWriter, r *http.Request) {
	// Serve the SPA for all non-API paths so that direct .md URLs
	// like /3fs/ch03/3.1/ibsocket.md work via JS routing.
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write(indexHTML)
}

func main() {
	dir := flag.String("dir", "..", "root directory to serve")
	port := flag.Int("port", 8090, "HTTP port")
	flag.String("bind", "0.0.0.0", "bind address")
	flag.Parse()

	abs, err := filepath.Abs(*dir)
	if err != nil {
		log.Fatalf("invalid dir: %v", err)
	}
	rootDir = abs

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
	log.Printf("Serving %s on http://%s", rootDir, addr)
	log.Fatal(http.ListenAndServe(addr, nil))
}
