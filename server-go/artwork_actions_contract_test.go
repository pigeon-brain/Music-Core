package main

import (
	"bytes"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
)

//go:embed artwork_actions_contract_fixture.json
var artworkActionContracts []byte

type artworkActionContractState struct {
	Hidden  bool  `json:"hidden"`
	Version int64 `json:"version"`
}

type artworkActionContractCase struct {
	Name, Method, Operation, Folder string
	Body                            json.RawMessage
	Remote                          bool
	InitialState                    *artworkActionContractState `json:"initial_state"`
	InitialOverride                 bool                        `json:"initial_override"`
	Status                          int
	JSON                            map[string]any
	AfterState                      artworkActionContractState `json:"after_state"`
	AfterOverride                   bool                       `json:"after_override"`
}

type artworkActionContractFixture struct {
	AssetID   string `json:"asset_id"`
	ReleaseID string `json:"release_id"`
	PNGBase64 string `json:"png_base64"`
	Cases     []artworkActionContractCase
	Base64    []struct {
		Name, Value   string
		Valid         bool
		DecodedBase64 string `json:"decoded_base64"`
	}
}

// HTTP/DB tests can seed each case's synthetic initial state and compare its
// status/JSON and post-write state with actual Python route results.
func loadArtworkActionContracts(t testing.TB) artworkActionContractFixture {
	t.Helper()
	var fixture artworkActionContractFixture
	if err := json.Unmarshal(artworkActionContracts, &fixture); err != nil {
		t.Fatal(err)
	}
	return fixture
}

func TestArtworkActionBase64PythonContracts(t *testing.T) {
	fixture := loadArtworkActionContracts(t)
	for _, item := range fixture.Base64 {
		t.Run(item.Name, func(t *testing.T) {
			decoded, err := decodeArtworkUpload(item.Value)
			if (err == nil) != item.Valid {
				t.Fatalf("Python base64 validity %v differs: %v", item.Valid, err)
			}
			if err != nil {
				var failure *coreHTTPError
				if !errors.As(err, &failure) || failure.Status != 422 || failure.Message != "사진 데이터를 읽을 수 없습니다." {
					t.Fatalf("unexpected invalid base64 response: %v", err)
				}
				return
			}
			want, err := base64.StdEncoding.DecodeString(item.DecodedBase64)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(decoded, want) {
				t.Fatal("Python base64 decoded bytes differ")
			}
		})
	}
}

func TestArtworkActionResponsePythonContracts(t *testing.T) {
	fixture := loadArtworkActionContracts(t)
	for _, item := range fixture.Cases {
		if item.Method == "GET" && item.Operation == "artwork-state" {
			t.Run(item.Name, func(t *testing.T) {
				state := artworkActionState{}
				if item.InitialState != nil {
					state.hidden, state.version = item.InitialState.Hidden, item.InitialState.Version
				}
				data, err := json.Marshal(artworkActionData(state))
				if err != nil {
					t.Fatal(err)
				}
				var normalized map[string]any
				if err = json.Unmarshal(data, &normalized); err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(normalized, item.JSON) {
					t.Fatalf("state JSON differs: got %v, want %v", normalized, item.JSON)
				}
			})
		}
		if item.Name == "stale hidden version" || item.Name == "stale reset version" || item.Name == "stale cover before mode validation" {
			t.Run(item.Name, func(t *testing.T) {
				err := artworkActionConflict(item.Operation == "artwork-override", false)
				var failure *coreHTTPError
				if !errors.As(err, &failure) || failure.Status != item.Status || failure.Message != item.JSON["detail"] {
					t.Fatalf("Python stale version response differs: %v", err)
				}
			})
		}
	}
}
