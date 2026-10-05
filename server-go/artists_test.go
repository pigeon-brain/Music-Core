package main

import (
	"net/url"
	"testing"
)

func TestArtistQueryBounds(t *testing.T) {
	for _, raw := range []string{"", "query=Stra%C3%9Fe&offset=2&limit=100", "query=x&query=y&limit=1", "unknown=x"} {
		v, err := url.ParseQuery(raw)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = parseArtistQuery(v); err != nil {
			t.Fatal(raw, err)
		}
	}
	for _, raw := range []string{"offset=-1", "limit=0", "limit=101", "limit=1.5", "offset=999999999999999999999999999999"} {
		v, _ := url.ParseQuery(raw)
		if _, err := parseArtistQuery(v); err == nil {
			t.Fatal("accepted", raw)
		}
	}
	q, _ := parseArtistQuery(url.Values{"query": {"first", "last"}})
	if q.Query != "last" || q.Limit != 48 || q.Offset != 0 {
		t.Fatal(q)
	}
}
