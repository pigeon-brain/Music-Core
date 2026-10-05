package main

import (
	"io"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestFolderQueryInputs(t *testing.T) {
	const id = "12345678-1234-5678-abcd-1234567890ab"
	for _, item := range []struct {
		name, query string
		valid       bool
		want        folderQuery
	}{
		{"defaults", "", true, folderQuery{Limit: 100, FolderLimit: 100}},
		{"independent pages", "offset=2&limit=3&folder_offset=4&folder_limit=5", true,
			folderQuery{Offset: 2, Limit: 3, FolderOffset: 4, FolderLimit: 5}},
		{"zero pages", "limit=0&folder_limit=0", true, folderQuery{}},
		{"last values and unknown", "limit=bad&limit=2.0&folder_limit=0&path=first&path=曲%F0%9F%8E%B5&ignored=true", true,
			folderQuery{Path: "曲🎵", Limit: 2}},
		{"integer coercion", "offset=%2B2&limit=%C2%A03_0%E3%80%80&folder_offset=2.00&folder_limit=1_0", true,
			folderQuery{Offset: 2, Limit: 30, FolderOffset: 2, FolderLimit: 10}},
		{"UUID canonical", "library_id=" + id, true, folderQuery{LibraryID: id, Limit: 100, FolderLimit: 100}},
		{"UUID uppercase", "library_id=" + strings.ToUpper(id), true, folderQuery{LibraryID: id, Limit: 100, FolderLimit: 100}},
		{"UUID compact", "library_id=" + strings.ReplaceAll(id, "-", ""), true, folderQuery{LibraryID: id, Limit: 100, FolderLimit: 100}},
		{"UUID braces", "library_id=%7B" + id + "%7D", true, folderQuery{LibraryID: id, Limit: 100, FolderLimit: 100}},
		{"UUID URN", "library_id=urn:uuid:" + id, true, folderQuery{LibraryID: id, Limit: 100, FolderLimit: 100}},
		{"negative offset", "offset=-1", false, folderQuery{}},
		{"negative folder offset", "folder_offset=-1", false, folderQuery{}},
		{"negative limit", "limit=-1", false, folderQuery{}},
		{"too many folders", "folder_limit=101", false, folderQuery{}},
		{"too many tracks", "limit=101", false, folderQuery{}},
		{"fraction", "offset=1.2", false, folderQuery{}},
		{"integer trailing period", "offset=2.", false, folderQuery{}},
		{"integer exponent string", "offset=1e2", false, folderQuery{}},
		{"integer bool string", "limit=true", false, folderQuery{}},
		{"empty integer", "limit=", false, folderQuery{}},
		{"overflow delegated", "offset=9223372036854775808", false, folderQuery{}},
		{"empty UUID", "library_id=", false, folderQuery{}},
		{"bad UUID", "library_id=not-a-uuid", false, folderQuery{}},
		{"legacy permissive UUID delegated", "library_id=uuid:" + id, false, folderQuery{}},
		{"2000 Unicode characters", "path=" + strings.Repeat("🎵", 2000), true,
			folderQuery{Path: strings.Repeat("🎵", 2000), Limit: 100, FolderLimit: 100}},
		{"2001 Unicode characters", "path=" + strings.Repeat("🎵", 2001), false, folderQuery{}},
	} {
		t.Run(item.name, func(t *testing.T) {
			values, err := url.ParseQuery(item.query)
			if err != nil {
				t.Fatal(err)
			}
			actual, err := parseFolderQuery(values)
			if (err == nil) != item.valid {
				t.Fatalf("valid %v differs: %v", item.valid, err)
			}
			if item.valid && actual != item.want {
				t.Fatalf("query differs: %#v != %#v", actual, item.want)
			}
		})
	}
}

func TestRelativeFolderPaths(t *testing.T) {
	for _, path := range []string{"", "曲🎵/%_", "folder/sub", "e\u0301", "../track", ".", "..", "/absolute",
		"folder/", "folder//child", "folder/./child", "folder/../child", `folder\child`, "C:relative", "z:/drive",
		"folder\x00child", "folder\nchild", "folder\x1fchild", "safe\x7f", "Ä:relative", " space ", "a:b"} {
		t.Run(path, func(t *testing.T) {
			valid := path == "" || path == "曲🎵/%_" || path == "folder/sub" || path == "e\u0301" ||
				path == "safe\x7f" || path == "Ä:relative" || path == " space "
			err := relativeFolder(path)
			if (err == nil) != valid {
				t.Fatalf("path validity differs: %v", err)
			}
			if !valid {
				failure, ok := err.(*coreHTTPError)
				if !ok || failure.Status != 400 {
					t.Fatalf("path must retain Python 400: %v", err)
				}
			}
		})
	}
}

func TestFolderFallbackPreservesRequest(t *testing.T) {
	for _, target := range []string{"/api/browse/folders?limit=101", "/api/browse/folders?library_id=bad",
		"/api/browse/folders?offset=1e2", "/api/browse/folders?path=%GG", "/api/browse/folders?x=bad;value"} {
		r := httptest.NewRequest("GET", target, strings.NewReader("original body"))
		r.Header.Set("Authorization", "Bearer synthetic")
		s := &server{}
		if s.serveFolders(httptest.NewRecorder(), r) {
			t.Fatalf("invalid query entered native path: %s", target)
		}
		raw, _ := io.ReadAll(r.Body)
		if r.URL.RequestURI() != target || string(raw) != "original body" || r.Header.Get("Authorization") != "Bearer synthetic" {
			t.Fatalf("fallback request changed: %s", target)
		}
	}
	for _, method := range []string{"POST", "PUT", "DELETE", "HEAD"} {
		if (&server{}).serveFolders(httptest.NewRecorder(), httptest.NewRequest(method, "/api/browse/folders", nil)) {
			t.Fatalf("unsupported method entered native path: %s", method)
		}
	}
}

func TestFolderLiteralPrefix(t *testing.T) {
	if actual := folderPrefixPattern(`曲/%_\`); actual != `曲/\%\_\\%` {
		t.Fatalf("literal SQL prefix differs: %q", actual)
	}
	if actual := folderID("12345678-1234-5678-abcd-1234567890ab", "曲🎵/%_"); actual != "folder_448d0e2a25e5cd06b888502a0c766eea912f7eb5bef34dee510dd0b03ffb187f" {
		t.Fatalf("Python folder SHA-256 differs: %s", actual)
	}
}
