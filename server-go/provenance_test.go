package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestProvenanceAndMappingsPostgresHTTP(t *testing.T) {
	ctx, s, _ := sourcePlaylistPostgresFixture(t)
	scanJobsSQL(t, ctx, s.pool, `UPDATE file_assets SET status='missing',raw_tags='{"TITLE":["Raw Synthetic"]}',tags='{"title":"Synthetic normalized"}'`)
	scanJobsSQL(t, ctx, s.pool, `INSERT INTO user_tags(user_id,recording_id,"values",version) VALUES('synthetic-reader',$1,'{"mood":["reader-only"]}',1),('other-user',$1,'{"mood":["other-private"]}',1)`, sourcePlaylistTestAsset)
	scanJobsSQL(t, ctx, s.pool, `INSERT INTO provider_user_state(instance,user_id,asset_id,"values",fetched_at) VALUES($1,'synthetic-reader',$2,'{"favorite":true,"navidrome_play_count":7}','2000'),($1,'other-user',$2,'{"favorite":false,"navidrome_play_count":99}','2001')`, discoveryInstance, sourcePlaylistTestAsset)
	owner := httptest.NewServer(s)
	defer owner.Close()
	request := func(method, path, token string, body any, status int) map[string]any {
		t.Helper()
		var data []byte
		if body != nil {
			data, _ = json.Marshal(body)
		}
		r, err := http.NewRequest(method, owner.URL+path, bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Content-Type", "application/json")
		response, err := owner.Client().Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		if response.StatusCode != status {
			t.Fatalf("%s %s: got %d want %d", method, path, response.StatusCode, status)
		}
		var value map[string]any
		if err = json.NewDecoder(response.Body).Decode(&value); err != nil {
			t.Fatal(err)
		}
		if status < 300 && response.Header.Get("Cache-Control") != "no-store" {
			t.Fatal("personal provenance cacheable")
		}
		return value
	}
	path := "/api/assets/" + sourcePlaylistTestAsset + "/provenance"
	value := request("GET", path, sourcePlaylistTestReader, nil, 200)
	if value["identity"] != "provisional_tag_import" || len(value["mappings"].([]any)) != 0 {
		t.Fatal("empty provenance contract differs", value)
	}
	if value["user_tags"].(map[string]any)["mood"].([]any)[0] != "reader-only" {
		t.Fatal("another account tag exposed")
	}
	imported := value["navidrome_user_state"].(map[string]any)
	if imported["fetched_at"] != "2000" || imported["values"].(map[string]any)["navidrome_play_count"] != float64(7) {
		t.Fatal("another account state exposed")
	}
	if value["file_tags"].(map[string]any)["TITLE"].([]any)[0] != "Raw Synthetic" || value["normalized"].(map[string]any)["title"] != "Synthetic normalized" {
		t.Fatal("raw and normalized tags collapsed")
	}
	body := map[string]any{"instance": discoveryInstance, "external_id": "synthetic-external", "asset_id": sourcePlaylistTestAsset}
	request("POST", "/api/provider-mappings", sourcePlaylistTestReader, body, 403)
	saved := request("POST", "/api/provider-mappings", "synthetic-source-playlist-admin-token", body, 201)
	if saved["id"] == nil {
		t.Fatal("mapping not created")
	}
	request("POST", "/api/provider-mappings", "synthetic-source-playlist-admin-token", body, 409)
	value = request("GET", path, sourcePlaylistTestReader, nil, 200)
	mapping := value["mappings"].([]any)
	if len(mapping) != 1 || mapping[0].(map[string]any)["method"] != "manual" || mapping[0].(map[string]any)["external_id"] != "synthetic-external" {
		t.Fatal("mapping publication differs", mapping)
	}
	request("POST", "/api/provider-mappings", "synthetic-source-playlist-admin-token", map[string]any{"instance": discoveryInstance, "external_id": "unknown", "asset_id": sourcePlaylistTestOperation}, 404)
	request("POST", "/api/provider-mappings", "synthetic-source-playlist-admin-token", map[string]any{"instance": discoveryInstance, "external_id": "unknown", "asset_id": sourcePlaylistTestAsset, "method": "automatic"}, 422)
	scanJobsSQL(t, ctx, s.pool, `UPDATE api_tokens SET library_ids='[]'`)
	request("GET", path, sourcePlaylistTestReader, nil, 404)
	scanJobsSQL(t, ctx, s.pool, `UPDATE api_tokens SET revoked=true`)
	request("GET", path, sourcePlaylistTestReader, nil, 401)
	request("GET", path, "synthetic-source-playlist-admin-token", nil, 200)
}
