package main

import (
	"crypto/md5"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"reflect"
	"strings"
	"testing"
)

// Actual Python registration/auth routes and ScanJobs use synthetic SQLite/HTTP.
// No worker starts, and provider replies are injected rather than server evidence.
//
//go:embed source_registration_fixture.json
var sourceRegistrationContractBytes []byte

type sourceRegistrationLibrary struct {
	ID              string         `json:"id"`
	Name            string         `json:"name"`
	Root            string         `json:"root"`
	RootIdentity    string         `json:"root_identity"`
	Status          string         `json:"status"`
	LastScan        *string        `json:"last_scan"`
	ScanReport      map[string]any `json:"scan_report"`
	CatalogRevision int            `json:"catalog_revision"`
}

type sourceRegistrationSource struct {
	LibraryID       string `json:"library_id"`
	Kind            string `json:"kind"`
	URL             string `json:"url"`
	Username        string `json:"username"`
	Enabled         bool   `json:"enabled"`
	Generation      int    `json:"generation"`
	CredentialValid bool   `json:"credential_valid"`
}

type sourceRegistrationState struct {
	Libraries []sourceRegistrationLibrary `json:"libraries"`
	Sources   []sourceRegistrationSource  `json:"sources"`
	Jobs      []scanJobContractData       `json:"jobs"`
	Pending   int                         `json:"pending"`
}

type sourceRegistrationProviderCall struct {
	Method      string                  `json:"method"`
	URL         string                  `json:"url"`
	ContentType string                  `json:"content_type"`
	Form        map[string]string       `json:"form"`
	TokenValid  bool                    `json:"token_valid"`
	DB          sourceRegistrationState `json:"db"`
}

type sourceRegistrationCase struct {
	Name           string                           `json:"name"`
	Body           json.RawMessage                  `json:"body"`
	Actor          string                           `json:"actor"`
	Provider       string                           `json:"provider"`
	Duplicate      bool                             `json:"duplicate"`
	SubmitFailure  bool                             `json:"submit_failure"`
	Status         int                              `json:"status"`
	JSON           json.RawMessage                  `json:"json"`
	ErrorClass     *string                          `json:"error_class"`
	ProviderCalls  []sourceRegistrationProviderCall `json:"provider_calls"`
	After          sourceRegistrationState          `json:"after"`
	SubmitObserved *sourceRegistrationState         `json:"submit_observed"`
}

type sourceRegistrationFixture struct {
	Source   []string `json:"source"`
	Evidence struct {
		Source        string         `json:"source"`
		Functions     []string       `json:"functions"`
		FunctionLines map[string]int `json:"function_lines"`
	} `json:"evidence"`
	LibraryID           string                   `json:"library_id"`
	Secret              string                   `json:"secret"`
	Password            string                   `json:"password"`
	Username            string                   `json:"username"`
	URL                 string                   `json:"url"`
	Stamp               string                   `json:"stamp"`
	Cases               []sourceRegistrationCase `json:"cases"`
	ObservedDifferences []string                 `json:"observed_differences"`
}

// Shared by registration runtime/HTTP tests; all credentials are synthetic.
func loadSourceRegistrationContracts(t testing.TB) sourceRegistrationFixture {
	t.Helper()
	var fixture sourceRegistrationFixture
	if err := json.Unmarshal(sourceRegistrationContractBytes, &fixture); err != nil {
		t.Fatal(err)
	}
	return fixture
}

func TestSourceRegistrationPythonFixtureProbesAndPersistedState(t *testing.T) {
	f := loadSourceRegistrationContracts(t)
	if len(f.Cases) != 38 || len(f.ObservedDifferences) != 4 ||
		!reflect.DeepEqual(f.Source, []string{"core/remote_sources.py", "core/providers.py", "core/jobs.py", "core/models.py"}) ||
		f.Evidence.Source != "core/api.py" ||
		!reflect.DeepEqual(f.Evidence.Functions, []string{"bad_value", "conflict", "session", "auth", "admin"}) {
		t.Fatal("fixture must execute actual registration, auth, error handlers and durable job code")
	}
	successes := 0
	for _, c := range f.Cases {
		t.Run(c.Name, func(t *testing.T) {
			var body map[string]any
			if err := json.Unmarshal(c.Body, &body); err != nil {
				t.Fatal(err)
			}
			for i, call := range c.ProviderCalls {
				u, err := url.Parse(call.URL)
				method := "ping"
				if i == 1 {
					method = "search3"
				}
				if err != nil || call.Method != "POST" || u.RawQuery != "" || u.User != nil ||
					u.Path != "/music/rest/"+method+".view" || call.ContentType != "application/x-www-form-urlencoded" ||
					!call.TokenValid || call.Form["u"] != f.Username || call.Form["p"] != "" ||
					call.Form["s"] != "0123456789abcdef01234567" || call.Form["v"] != "1.16.1" ||
					call.Form["c"] != "MusicCore" || call.Form["f"] != "json" {
					t.Fatalf("provider %d authentication/form contract", i)
				}
				password, ok := body["password"].(string)
				if !ok {
					t.Fatal("provider called without a string password")
				}
				digest := md5.Sum([]byte(password + call.Form["s"]))
				if call.Form["t"] != hex.EncodeToString(digest[:]) {
					t.Fatal("provider token is not bound to submitted password")
				}
				if i == 0 && len(call.Form) != 6 || i == 1 && (len(call.Form) != 10 || call.Form["query"] != "" ||
					call.Form["songCount"] != "1" || call.Form["albumCount"] != "0" || call.Form["artistCount"] != "0") {
					t.Fatalf("provider %d read-probe parameters", i)
				}
				if len(call.DB.Libraries) != 0 || len(call.DB.Sources) != 0 || len(call.DB.Jobs) != 0 || call.DB.Pending != 0 {
					t.Fatal("probe must run before source/library/job persistence")
				}
			}
			if c.Status == 201 || c.SubmitFailure {
				if len(c.ProviderCalls) != 2 || len(c.After.Libraries) != 1 || len(c.After.Sources) != 1 ||
					c.SubmitObserved == nil || len(c.SubmitObserved.Libraries) != 1 || len(c.SubmitObserved.Sources) != 1 ||
					len(c.SubmitObserved.Jobs) != 0 || c.SubmitObserved.Pending != 0 {
					t.Fatal("Python commits source/library after both probes and before submitting its job")
				}
				library, source := c.After.Libraries[0], c.After.Sources[0]
				wantURL := f.URL
				if c.Name == "HTTP explicitly allowed" {
					wantURL = "http://source.invalid/music"
				}
				if library.ID != f.LibraryID || library.Name != "Synthetic library" || library.Root != "navidrome:"+f.LibraryID ||
					library.RootIdentity != f.LibraryID || library.Status != "not_scanned" || library.LastScan != nil ||
					len(library.ScanReport) != 0 || library.CatalogRevision != 1 || source.LibraryID != f.LibraryID ||
					source.Kind != "navidrome" || source.URL != wantURL || source.Username != f.Username || !source.Enabled ||
					source.Generation != 1 || !source.CredentialValid {
					t.Fatal("persisted initial library/source defaults, trim/canonical URL or credential binding")
				}
				if c.SubmitFailure {
					if c.Status != 409 || len(c.After.Jobs) != 0 || c.After.Pending != 0 {
						t.Fatal("SQLite job-insert failure must preserve observed Python commit gap")
					}
					return
				}
				successes++
				if len(c.After.Jobs) != 1 || c.After.Pending != 1 {
					t.Fatal("accepted registration must enqueue exactly one durable job")
				}
				var response struct {
					ID  string              `json:"id"`
					Job scanJobContractData `json:"job"`
				}
				if err := json.Unmarshal(c.JSON, &response); err != nil {
					t.Fatal(err)
				}
				job := c.After.Jobs[0]
				if response.ID != f.LibraryID || !reflect.DeepEqual(response.Job, job) || job.ID == "" ||
					job.LibraryID != f.LibraryID || job.Status != "queued" || job.CreatedAt != f.Stamp ||
					job.FinishedAt != nil || job.Error != nil || len(job.Progress) != 0 {
					t.Fatal("HTTP job response must equal the durable queued job with empty report")
				}
				return
			}
			if len(c.After.Jobs) != 0 || c.After.Pending != 0 || c.SubmitObserved != nil {
				t.Fatal("rejected request may not submit a scan")
			}
			if c.Duplicate {
				if c.Status != 409 || len(c.ProviderCalls) != 0 || len(c.After.Libraries) != 1 || len(c.After.Sources) != 1 ||
					c.After.Libraries[0].Name != "Existing synthetic library" || !c.After.Sources[0].CredentialValid {
					t.Fatal("canonical duplicate must retain original source without any provider call")
				}
			} else if len(c.After.Libraries) != 0 || len(c.After.Sources) != 0 {
				t.Fatal("failed validation, auth or probe must leave no source/library")
			}
		})
	}
	if successes != 4 {
		t.Fatalf("actual success cases = %d, want 4", successes)
	}
}

func TestSourceRegistrationPythonFixtureValidationAndFailures(t *testing.T) {
	f := loadSourceRegistrationContracts(t)
	for _, c := range f.Cases {
		t.Run(c.Name, func(t *testing.T) {
			wantStatus := 400
			wantCalls := 0
			switch {
			case c.Name == "trim and canonicalize HTTPS" || c.Name == "HTTP explicitly allowed" ||
				c.Name == "maximum Unicode password" || c.Name == "search body shape is not inspected":
				wantStatus, wantCalls = 201, 2
			case c.Duplicate:
				wantStatus = 409
			case c.SubmitFailure:
				wantStatus, wantCalls = 409, 2
			case c.Actor == "missing" || c.Actor == "bad-format" || c.Actor == "invalid":
				wantStatus = 401
			case c.Actor == "reader":
				wantStatus = 403
			case strings.Contains(c.Name, "422") || strings.Contains(c.Name, "validation"):
				wantStatus = 422
			case c.Provider == "error-list":
				wantStatus, wantCalls = 500, 1
			case strings.HasPrefix(c.Provider, "search-"):
				wantCalls = 2
			case c.Provider != "ok":
				wantCalls = 1
			}
			if c.Status != wantStatus || len(c.ProviderCalls) != wantCalls {
				t.Fatalf("status/calls = %d/%d, want %d/%d", c.Status, len(c.ProviderCalls), wantStatus, wantCalls)
			}
			if c.Provider == "error-list" {
				if c.ErrorClass == nil || *c.ErrorClass != "AttributeError" || string(c.JSON) != "null" {
					t.Fatal("unhandled malformed error envelope must record class only")
				}
			} else if c.ErrorClass != nil {
				t.Fatalf("unexpected Python error class: %s", *c.ErrorClass)
			}
			if wantStatus == 422 {
				var response map[string]any
				if json.Unmarshal(c.JSON, &response) != nil || len(response) != 1 ||
					response["detail"] != "저장소 설정 항목과 입력 형식을 확인하세요." {
					t.Fatal("422 must use generic message without Pydantic input echo")
				}
			}
			for _, forbidden := range []string{f.Secret, f.Password, "synthetic-private-input-detail",
				"synthetic-private-provider-detail", "synthetic-private-transport-detail", "credential"} {
				if strings.Contains(string(c.JSON), forbidden) {
					t.Fatal("registration response contains submitted secret or private provider detail")
				}
			}
		})
	}
}
