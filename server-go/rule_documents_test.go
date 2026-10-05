package main

import "testing"

func TestSavedDocumentUnicode(t *testing.T) {
	for _, raw := range []string{`{"name":"初音🎵"}`, `"\ud83c\udfb5"`, `"\uD83C\uDFB5"`, `"\ud799"`, `"\\ud800"`, `"�"`} {
		if !documentJSONUnicode([]byte(raw)) {
			t.Fatal("rejected intact Unicode", raw)
		}
	}
	for _, raw := range [][]byte{[]byte(`"\ud800"`), []byte(`"\udc00"`), []byte(`"\ud800\u0020"`), {'"', 0xff, '"'}} {
		if documentJSONUnicode(raw) {
			t.Fatal("accepted lossy JSON input")
		}
	}
}
