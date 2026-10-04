package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestExportSQL(t *testing.T) {
	path := os.Getenv("GO_PROBE_SQL_DIR")
	if path == "" {
		return
	}
	for _, sort := range []string{"title", "rating", "play_count"} {
		q, _ := parseQuery(map[string][]string{"sort": {sort}, "limit": {"50"}})
		if err := os.WriteFile(filepath.Join(path, sort+".sql"), []byte(q.statement()), 0600); err != nil {
			t.Fatal(err)
		}
	}
}
