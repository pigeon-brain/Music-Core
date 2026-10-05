// Synthetic parity probe only. This is not the production metadata extractor.
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"

	"go.senan.xyz/taglib"
)

type item struct {
	Name string `json:"filename"`
	SHA  string `json:"sha256"`
}
type result struct {
	Name       string              `json:"filename"`
	Before     string              `json:"before_sha256"`
	After      string              `json:"after_sha256"`
	Tags       map[string][]string `json:"tags"`
	Raw        map[string][]string `json:"raw"`
	Properties taglib.Properties   `json:"properties"`
	Error      string              `json:"error,omitempty"`
}

func digest(f *os.File) (string, error) {
	if _, err := f.Seek(0, 0); err != nil {
		return "", err
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
func read(dir string, it item) (r result) {
	r.Name = it.Name
	if !filepath.IsLocal(it.Name) || it.Name == "." || it.Name == ".." {
		r.Error = "invalid synthetic filename"
		return
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		r.Error = "synthetic root open failed"
		return
	}
	defer root.Close()
	f, err := root.Open(filepath.FromSlash(it.Name))
	if err != nil {
		r.Error = "synthetic open failed"
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		r.Error = "synthetic regular file required"
		return
	}
	r.Before, err = digest(f)
	if err != nil || r.Before != it.SHA {
		r.Error = "synthetic input SHA mismatch"
		return
	}
	defer func() {
		r.After, _ = digest(f)
		if recover() != nil {
			r.Error = "taglib panic"
		}
	}()
	if _, err = f.Seek(0, 0); err != nil {
		r.Error = "synthetic seek failed"
		return
	}
	file, err := taglib.OpenStream(f, taglib.WithFilename(it.Name))
	if err != nil {
		r.Error = "taglib open failed"
		return
	}
	defer file.Close()
	all := file.AllTags()
	r.Tags, r.Raw = all.Tags, all.Raw
	r.Properties = file.Properties()
	return
}
func main() {
	directory := flag.String("directory", "", "owned synthetic corpus directory")
	manifest := flag.String("manifest", "", "synthetic manifest")
	flag.Parse()
	abs, err := filepath.Abs(*directory)
	if err != nil || !strings.HasPrefix(filepath.Base(abs), "local-metadata-corpus") {
		fmt.Fprintln(os.Stderr, "owned synthetic corpus required")
		os.Exit(2)
	}
	raw, err := os.ReadFile(*manifest)
	if err != nil {
		fmt.Fprintln(os.Stderr, "synthetic manifest missing")
		os.Exit(2)
	}
	var cases []item
	if json.Unmarshal(raw, &cases) != nil {
		fmt.Fprintln(os.Stderr, "synthetic manifest invalid")
		os.Exit(2)
	}
	debug.SetPanicOnFault(true)
	values := make([]result, 0, len(cases))
	for _, it := range cases {
		if it.Name == "" {
			continue
		}
		values = append(values, read(abs, it))
	}
	if json.NewEncoder(os.Stdout).Encode(values) != nil {
		os.Exit(1)
	}
}
