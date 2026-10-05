package main

import (
	_ "embed"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

// Actual core.jobs.ScanJobs and core.api route ASTs run against temporary SQLite.
// Scanner reports are injected synthetic values; this fixture does not test scanning.
//
//go:embed scan_jobs_contract_fixture.json
var scanJobsContractBytes []byte

type scanJobContractData struct {
	ID         string         `json:"id"`
	LibraryID  string         `json:"library_id"`
	Status     string         `json:"status"`
	CreatedAt  string         `json:"created_at"`
	FinishedAt *string        `json:"finished_at"`
	Progress   map[string]any `json:"progress"`
	Error      *string        `json:"error"`
}

type scanJobsWorkerContract struct {
	Name              string                `json:"name"`
	Queued            scanJobContractData   `json:"queued"`
	Running           scanJobContractData   `json:"running"`
	DuplicateRunning  scanJobContractData   `json:"duplicate_running"`
	DuplicateQueued   scanJobContractData   `json:"duplicate_queued"`
	OtherLibrary      scanJobContractData   `json:"other_library"`
	ScannerReport     map[string]any        `json:"scanner_report"`
	Final             scanJobContractData   `json:"final"`
	Resubmitted       scanJobContractData   `json:"resubmission_after_finish"`
	WorkerStopped     bool                  `json:"worker_stopped"`
	PendingBeforeStop int                   `json:"pending_before_stop"`
	AfterStop         []scanJobContractData `json:"after_stop"`
}

type scanJobsDueContract struct {
	Name            string                `json:"name"`
	IntervalSeconds int                   `json:"interval_seconds"`
	Stopping        bool                  `json:"stopping"`
	StartedAt       string                `json:"started_at"`
	Timestamp       string                `json:"timestamp"`
	LastScan        *string               `json:"last_scan"`
	InitialJobs     []scanJobContractData `json:"initial_jobs"`
	Result          []scanJobContractData `json:"result"`
	ErrorClass      *string               `json:"error_class"`
	AfterJobs       []scanJobContractData `json:"after_jobs"`
}

type scanJobsAPIContract struct {
	Name   string          `json:"name"`
	Method string          `json:"method"`
	URL    string          `json:"url"`
	Actor  string          `json:"actor"`
	Status int             `json:"status"`
	JSON   json.RawMessage `json:"json"`
}

type scanJobsContractFixture struct {
	Source          []string                 `json:"source"`
	LibraryID       string                   `json:"library_id"`
	SecondLibraryID string                   `json:"second_library_id"`
	Stamp           string                   `json:"stamp"`
	Finish          string                   `json:"finish"`
	Progress        map[string]any           `json:"progress"`
	WorkerCases     []scanJobsWorkerContract `json:"worker_cases"`
	Restart         struct {
		Before         []scanJobContractData `json:"before"`
		After          []scanJobContractData `json:"after"`
		WorkerStopped  bool                  `json:"worker_stopped"`
		StartupJobs    []scanJobContractData `json:"startup_jobs"`
		StartupPending int                   `json:"startup_pending"`
	} `json:"restart"`
	DueCases      []scanJobsDueContract `json:"due_cases"`
	SettingsCases []struct {
		IntervalSeconds any `json:"interval_seconds"`
		ScanOnStartup   any `json:"scan_on_startup"`
		Error           *struct {
			Class, Message string
		} `json:"error"`
	} `json:"settings_cases"`
	API struct {
		Evidence struct {
			Source        string         `json:"source"`
			Functions     []string       `json:"functions"`
			FunctionLines map[string]int `json:"function_lines"`
		} `json:"evidence"`
		Cases         []scanJobsAPIContract `json:"cases"`
		ListSeedCount int                   `json:"list_seed_count"`
	} `json:"api"`
}

// Runtime/SQL/HTTP tests can use this loader without regenerating Python fixtures.
func loadScanJobsContracts(t testing.TB) scanJobsContractFixture {
	t.Helper()
	var fixture scanJobsContractFixture
	if err := json.Unmarshal(scanJobsContractBytes, &fixture); err != nil {
		t.Fatal(err)
	}
	return fixture
}

func TestScanJobsPythonContractFixtureWorkerStates(t *testing.T) {
	f := loadScanJobsContracts(t)
	if len(f.WorkerCases) != 10 {
		t.Fatalf("worker cases = %d", len(f.WorkerCases))
	}
	statuses := map[string]string{"complete": "complete", "partial": "partial", "unavailable": "failed",
		"ValueError": "failed", "OSError": "failed", "missing report status": "failed",
		"stop at progress": "interrupted", "stop after progress": "complete"}
	for _, c := range f.WorkerCases {
		t.Run(c.Name, func(t *testing.T) {
			if c.Queued.Status != "queued" || c.Queued.FinishedAt != nil || c.Queued.Error != nil || len(c.Queued.Progress) != 0 {
				t.Fatalf("new job defaults: %+v", c.Queued)
			}
			if c.Queued.CreatedAt != f.Stamp {
				t.Fatalf("created_at = %q", c.Queued.CreatedAt)
			}
			if status, ok := statuses[c.Name]; ok {
				if c.Running.Status != "running" || !reflect.DeepEqual(c.Running.Progress, f.Progress) ||
					!reflect.DeepEqual(c.Running, c.DuplicateRunning) {
					t.Fatalf("running progress/dedup: %+v", c)
				}
				if c.Final.Status != status || c.Final.FinishedAt == nil || *c.Final.FinishedAt != f.Finish || !c.WorkerStopped {
					t.Fatalf("terminal result: %+v", c.Final)
				}
				if c.Resubmitted.Status != "queued" || c.Resubmitted.ID == c.Final.ID || c.Resubmitted.FinishedAt != nil ||
					c.Resubmitted.Error != nil || len(c.Resubmitted.Progress) != 0 {
					t.Fatalf("terminal job must permit a fresh submission: %+v", c.Resubmitted)
				}
				if c.Name == "complete" || c.Name == "partial" || c.Name == "unavailable" || c.Name == "stop after progress" {
					if !reflect.DeepEqual(c.Final.Progress, c.ScannerReport) || c.Final.Error != nil {
						t.Fatalf("report must replace progress and retain null error: %+v", c.Final)
					}
				} else if !reflect.DeepEqual(c.Final.Progress, f.Progress) || c.Final.Error == nil {
					t.Fatalf("exception must preserve latest progress: %+v", c.Final)
				}
				if c.Name == "ValueError" && *c.Final.Error != "스캔 실패 (ValueError)" ||
					c.Name == "OSError" && *c.Final.Error != "스캔 실패 (OSError)" ||
					c.Name == "missing report status" && *c.Final.Error != "스캔 실패 (KeyError)" ||
					c.Name == "stop at progress" && *c.Final.Error != "서버 종료로 스캔을 중단했습니다. 다시 실행하세요." {
					t.Fatalf("sanitized failure message: %+v", c.Final.Error)
				}
			} else if c.Name == "queued dedup and stop before worker starts" {
				if !reflect.DeepEqual(c.Queued, c.DuplicateQueued) || c.PendingBeforeStop != 2 || len(c.AfterStop) != 2 ||
					c.OtherLibrary.LibraryID != f.SecondLibraryID || c.AfterStop[0].Status != "queued" || c.AfterStop[1].Status != "queued" {
					t.Fatalf("queued stop contract: %+v", c)
				}
			}
		})
	}
	if len(f.Restart.Before) != 6 || len(f.Restart.After) != 6 || !f.Restart.WorkerStopped {
		t.Fatal("missing restart cases")
	}
	for i, before := range f.Restart.Before {
		after := f.Restart.After[i]
		if before.Status == "queued" || before.Status == "running" {
			if after.Status != "interrupted" || after.FinishedAt == nil || *after.FinishedAt != f.Finish || after.Error == nil ||
				*after.Error != "서버가 다시 시작됐습니다. 스캔을 다시 실행하세요." || !reflect.DeepEqual(before.Progress, after.Progress) {
				t.Fatalf("restart recovery: %+v", after)
			}
		} else if !reflect.DeepEqual(before, after) {
			t.Fatalf("restart changed terminal row: %+v", after)
		}
	}
	if len(f.Restart.StartupJobs) != 2 || f.Restart.StartupPending != 2 {
		t.Fatal("startup scan must submit each library")
	}
}

func TestScanJobsPythonContractFixtureDueTiming(t *testing.T) {
	f := loadScanJobsContracts(t)
	due := map[string]bool{"startup baseline exact boundary": true, "offset last scan due": true,
		"failed attempt exact boundary": true, "interrupted attempt exact boundary": true,
		"finished time preferred to created time": true, "SQL max is lexical across offsets": true}
	errors := map[string]string{"invalid last scan": "ValueError", "naive last scan": "TypeError", "naive supplied timestamp": "TypeError"}
	if len(f.DueCases) != 18 {
		t.Fatalf("due cases = %d", len(f.DueCases))
	}
	for _, c := range f.DueCases {
		t.Run(c.Name, func(t *testing.T) {
			if expected, ok := errors[c.Name]; ok {
				if c.ErrorClass == nil || *c.ErrorClass != expected || c.Result != nil || !reflect.DeepEqual(c.InitialJobs, c.AfterJobs) {
					t.Fatalf("due error: %+v", c)
				}
				return
			}
			want := 0
			if due[c.Name] {
				want = 1
			}
			if c.ErrorClass != nil || len(c.Result) != want || len(c.AfterJobs) != len(c.InitialJobs)+want {
				t.Fatalf("due outcome: %+v", c)
			}
		})
	}
	if len(f.SettingsCases) != 10 {
		t.Fatalf("settings cases = %d", len(f.SettingsCases))
	}
	for i, c := range f.SettingsCases {
		if i < 3 && c.Error != nil || i >= 3 && (c.Error == nil || c.Error.Class != "ValueError") {
			t.Fatalf("settings validation case %d: %+v", i, c)
		}
	}
}

func TestScanJobsPythonContractFixtureActualRoutes(t *testing.T) {
	f := loadScanJobsContracts(t)
	if f.API.Evidence.Source != "core/api.py" ||
		!reflect.DeepEqual(f.API.Evidence.Functions, []string{"session", "auth", "admin", "start_scan", "scan_jobs", "scan_job"}) {
		t.Fatal("fixture must execute actual API auth and route definitions")
	}
	if len(f.API.Cases) != 18 || f.API.ListSeedCount != 55 {
		t.Fatal("missing API corpus")
	}
	var accepted scanJobContractData
	for _, c := range f.API.Cases {
		t.Run(c.Name, func(t *testing.T) {
			want := 200
			switch c.Actor {
			case "missing auth", "bad format", "invalid token":
				want = 401
			case "reader forbidden":
				want = 403
			case "admin":
				if c.Name == "library missing" || c.Name == "job missing" {
					want = 404
				} else if strings.HasPrefix(c.Name, "async ") {
					want = 202
				}
			}
			if c.Status != want {
				t.Fatalf("HTTP status = %d, want %d", c.Status, want)
			}
			if want == 202 || c.Name == "job get" {
				var job scanJobContractData
				if err := json.Unmarshal(c.JSON, &job); err != nil {
					t.Fatal(err)
				}
				if accepted.ID == "" {
					accepted = job
				} else if !reflect.DeepEqual(accepted, job) {
					t.Fatal("queued duplicate/get must return the same durable job")
				}
			}
			if c.Name == "list newest 50 of 55" {
				var rows []scanJobContractData
				if err := json.Unmarshal(c.JSON, &rows); err != nil {
					t.Fatal(err)
				}
				if len(rows) != 50 {
					t.Fatalf("list length = %d", len(rows))
				}
				for i, row := range rows {
					stamp, err := time.Parse(time.RFC3339Nano, row.CreatedAt)
					if err != nil {
						t.Fatal(err)
					}
					base, _ := time.Parse(time.RFC3339Nano, f.Stamp)
					if stamp != base.Add(time.Duration(54-i)*time.Second) || row.Progress["added"] != float64(54-i) {
						t.Fatalf("row %d order: %+v", i, row)
					}
				}
			}
		})
	}
}
