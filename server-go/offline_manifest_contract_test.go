package main

import (
	_ "embed"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
)

//go:embed offline_manifest_fixture.json
var offlineManifestContractFixture []byte

type offlineManifestContractGolden struct {
	Cases []struct {
		Name, Owner   string
		PythonError   string `json:"python_error"`
		MalformedSize bool   `json:"malformed_size"`
		Body          map[string]any
		Now           float64
		Status        int
		Response      map[string]any
		Checked       []string
		SourceError   []any `json:"source_error"`
		Snapshot      struct {
			Catalog       []tracksItem
			PlaylistItems []tracksItem `json:"playlist_items"`
			Playlist      map[string]any
			Assets        []struct {
				ID, Status, Size string
				Library          string `json:"library_id"`
				Relative         string `json:"relative_path"`
				Mtime            string `json:"mtime_ns"`
				Hash             string `json:"content_hash"`
			}
			Remotes []struct {
				Asset    string `json:"asset_id"`
				Source   string `json:"source_id"`
				Revision string
			}
			Verified []struct {
				Asset      string `json:"asset_id"`
				Revision   string `json:"source_revision"`
				Generation int64  `json:"source_generation"`
				Digest     string `json:"sha256"`
				Size       int64
				Verified   float64 `json:"verified_at"`
			}
			Sources []struct {
				Library    string `json:"library_id"`
				Generation int64
			}
			States []struct {
				User      string `json:"user_id"`
				Recording string `json:"recording_id"`
				Version   int64
				Values    map[string]any
			}
		}
	} `json:"cases"`
	Validations []struct {
		Name       string
		Body       json.RawMessage
		Valid      bool
		Normalized struct {
			Assets   []string `json:"asset_ids"`
			Playlist *string  `json:"playlist_id"`
		}
	} `json:"validations"`
}

func offlineManifestContractGoldens(t *testing.T) offlineManifestContractGolden {
	t.Helper()
	var fixture offlineManifestContractGolden
	if err := tracksDecode(offlineManifestContractFixture, &fixture); err != nil {
		t.Fatal("invalid actual Python manifest fixture")
	}
	return fixture
}

func TestOfflineManifestActualPython(t *testing.T) {
	fixture := offlineManifestContractGoldens(t)
	for _, test := range fixture.Cases {
		t.Run(test.Name, func(t *testing.T) {
			if test.PythonError != "" && !test.MalformedSize {
				t.Skip("malformed snapshot raises actual Python " + test.PythonError + "; outside typed native snapshot")
			}
			if test.Status == 404 || len(test.SourceError) > 0 {
				t.Skip("actual endpoint catalog/playlist ownership or source adapter error; outside pure builder boundary")
			}
			snapshot := offlineManifestSnapshot{Assets: map[string]mediaAsset{}, Remotes: map[string]offlineManifestRemote{}, Preferences: map[string]offlineManifestPreference{}}
			for _, a := range test.Snapshot.Assets {
				snapshot.Assets[a.ID] = mediaAsset{ID: a.ID, Library: a.Library, Relative: a.Relative, Size: a.Size, Mtime: a.Mtime, Revision: a.Hash, Status: a.Status}
			}
			for _, remote := range test.Snapshot.Remotes {
				value := offlineManifestRemote{Revision: remote.Revision}
				for _, source := range test.Snapshot.Sources {
					if source.Library == remote.Source {
						value.Generation = source.Generation
					}
				}
				for _, verified := range test.Snapshot.Verified {
					if verified.Asset == remote.Asset {
						value.Verified = &offlineOriginal{Asset: verified.Asset, Revision: verified.Revision, Generation: verified.Generation, Digest: verified.Digest, Size: verified.Size, Verified: verified.Verified}
					}
				}
				snapshot.Remotes[remote.Asset] = value
				asset := snapshot.Assets[remote.Asset]
				asset.Remote, asset.Revision = true, remote.Revision
				snapshot.Assets[remote.Asset] = asset
			}
			for _, state := range test.Snapshot.States {
				if state.User == test.Owner {
					snapshot.Preferences[state.Recording] = offlineManifestPreference{Values: state.Values, Version: state.Version}
				}
			}
			var source map[string]any
			var tracks []tracksItem
			if test.Body["playlist_id"] != nil {
				p := test.Snapshot.Playlist
				source = map[string]any{"id": p["id"], "name": p["name"], "kind": p["kind"], "version": p["version"]}
				if p["kind"] == "STATIC" {
					source["entries"] = p["entries"]
				} else {
					source["entries"], source["rule"], source["sort_by"], source["limit"] = []any{}, p["rule"], p["sort_by"], p["limit"]
				}
				tracks = test.Snapshot.PlaylistItems
			} else {
				for _, id := range test.Body["asset_ids"].([]any) {
					for _, row := range test.Snapshot.Catalog {
						if row.ID == id.(string) {
							tracks = append(tracks, row)
							break
						}
					}
				}
			}
			checked := []string{}
			before, marshalErr := json.Marshal([]any{source, tracks, snapshot})
			if marshalErr != nil {
				t.Fatal("invalid synthetic builder input")
			}
			got, err := buildOfflineManifest(principal{User: test.Owner}, source, tracks, snapshot, test.Now, func(asset mediaAsset) error {
				checked = append(checked, asset.ID)
				if test.Status == 409 {
					return &coreHTTPError{409, test.Response["detail"].(string)}
				}
				return nil
			})
			if test.MalformedSize {
				// SQL FileAsset.size is text. Require a controlled native error
				// for the representable legacy ValueError, never a partial result.
				if err == nil {
					t.Fatal("malformed textual size accepted despite actual Python ValueError")
				}
			} else if test.Status != 200 {
				var failure *coreHTTPError
				if !errors.As(err, &failure) || failure.Status != test.Status || failure.Message != test.Response["detail"] {
					t.Fatal("local original failure did not match actual Python endpoint")
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				raw, err := json.Marshal(got)
				if err != nil {
					t.Fatal("native manifest was not JSON serializable")
				}
				var normalized map[string]any
				if tracksDecode(raw, &normalized) != nil || !reflect.DeepEqual(normalized, test.Response) {
					if len(normalized) != len(test.Response) {
						t.Error("manifest response keys differ from actual Python")
					}
					for key, expected := range test.Response {
						if !reflect.DeepEqual(normalized[key], expected) {
							t.Errorf("manifest field %s differs from actual Python", key)
						}
					}
				}
			}
			if !reflect.DeepEqual(checked, test.Checked) {
				t.Error("local original checks differ in count/order from actual Python")
			}
			after, marshalErr := json.Marshal([]any{source, tracks, snapshot})
			if marshalErr != nil || string(before) != string(after) {
				t.Error("manifest builder mutated its input snapshot")
			}
		})
	}
}

func TestOfflineManifestActualPythonInput(t *testing.T) {
	for _, test := range offlineManifestContractGoldens(t).Validations {
		t.Run(test.Name, func(t *testing.T) {
			got, err := parseOfflineManifestInput(test.Body)
			if (err == nil) != test.Valid {
				t.Fatalf("input accepted=%v, actual Pydantic=%v", err == nil, test.Valid)
			}
			if !test.Valid {
				return // Detailed 422 type/loc/message parity is a separate gate.
			}
			if len(got.Assets) != len(test.Normalized.Assets) {
				t.Fatal("normalized asset selection length differs")
			}
			for i, id := range got.Assets {
				if id != test.Normalized.Assets[i] {
					t.Fatal("UUID canonicalization or duplicate order differs")
				}
			}
			playlist := ""
			if test.Normalized.Playlist != nil {
				playlist = *test.Normalized.Playlist
			}
			if got.Playlist != playlist {
				t.Error("normalized playlist differs")
			}
		})
	}
}
