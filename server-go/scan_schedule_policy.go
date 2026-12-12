package main

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

const autoScanFailureLimit = 3
const autoScanStartupCooldown = 5 * time.Minute

var localStorageRetryDelays = [autoScanFailureLimit]time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute}

const (
	scanManual    = "manual"
	scanScheduled = "scheduled"
	scanStartup   = "startup"
)

var errAutoScanSkipped = errors.New("automatic scan is not due")

type autoScanState struct {
	Status              string  `json:"status"`
	ConsecutiveFailures int     `json:"consecutive_failures"`
	FailureLimit        int     `json:"failure_limit"`
	Reason              string  `json:"reason,omitempty"`
	NextAt              *string `json:"next_at,omitempty"`
}

func (r *scanJobsRuntime) autoScanState(ctx context.Context, tx pgx.Tx, library string, stamp time.Time, initiator string) (autoScanState, error) {
	state := autoScanState{Status: "disabled", FailureLimit: autoScanFailureLimit}
	if r.interval == 0 && !r.startup {
		return state, nil
	}
	scope, err := readScanSourceScope(ctx, tx, library)
	if err != nil {
		return state, err
	}
	if scope.remote && (scope.kind != "navidrome" || !scope.enabled) || !scope.remote && !r.s.localScanEnabled() {
		return state, nil
	}
	var active bool
	var lastScan *string
	if err := tx.QueryRow(ctx, `SELECT l.last_scan,EXISTS(SELECT 1 FROM scan_jobs WHERE library_id=l.id AND status IN ('queued','running')) FROM libraries l WHERE l.id=$1`, library).Scan(&lastScan, &active); err != nil {
		return state, err
	}
	rows, err := tx.Query(ctx, `SELECT j.status,coalesce(j.finished_at,j.created_at),j.progress,q.initiator,q.source_fingerprint
FROM scan_jobs j JOIN scan_job_requests q ON q.job_id=j.id
WHERE j.library_id=$1 AND q.operation::jsonb='{}'::jsonb
ORDER BY coalesce(j.finished_at,j.created_at)::timestamptz DESC,j.id DESC LIMIT $2`, library, autoScanFailureLimit+1)
	if err != nil {
		return state, scanScheduleError(err)
	}
	var failedAt time.Time
	var waitingForStorage bool
	for rows.Next() {
		var status, stamp, fingerprint string
		var origin *string
		var progress json.RawMessage
		if err := rows.Scan(&status, &stamp, &progress, &origin, &fingerprint); err != nil {
			rows.Close()
			return state, err
		}
		if fingerprint != scope.fingerprint {
			break
		}
		if (status == "queued" || status == "running") && (origin == nil || *origin != scanManual) {
			continue
		}
		if status != "failed" && status != "interrupted" {
			break
		}
		var fields map[string]json.RawMessage
		var failure scanJobFailure
		if json.Unmarshal(progress, &fields) == nil {
			_ = json.Unmarshal(fields[scanJobFailureKey], &failure)
		}
		// Keep durable recovery history separate from the ordinary failure
		// budget. The next full scan still verifies the registered root.
		storageFailure := !scope.remote && r.interval > 0 &&
			(failure.Code == scanStorageUnavailable || failure.Code == scanTimeout)
		if state.ConsecutiveFailures == 0 {
			waitingForStorage = storageFailure
			failedAt, err = time.Parse(time.RFC3339Nano, stamp)
			if err != nil {
				rows.Close()
				return state, scanValueError("스캔 시각을 읽을 수 없습니다.")
			}
			switch code := failure.Code; code {
			case scanAuthentication, scanPermission, scanInvalidFormat:
				state.Reason = string(code)
			}
		} else if waitingForStorage != storageFailure {
			break
		}
		state.ConsecutiveFailures++
		if state.ConsecutiveFailures == autoScanFailureLimit || origin != nil && *origin == scanManual {
			break
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return state, scanScheduleError(err)
	}
	if active {
		state.Status, state.Reason = "active", ""
		return state, nil
	}
	if waitingForStorage {
		state.Status = "ready"
		next := failedAt.Add(localStorageRetryDelays[state.ConsecutiveFailures-1])
		if stamp.Before(next) {
			formatted := playbackStamp(next)
			state.Status, state.Reason, state.NextAt = "waiting", "storage_recovery", &formatted
		}
		return state, nil
	}
	if state.ConsecutiveFailures == autoScanFailureLimit && state.Reason == "" {
		state.Reason = "failure_limit"
	}
	if state.Reason != "" {
		state.Status = "paused"
		return state, nil
	}
	state.Status = "ready"
	if initiator == scanStartup || r.interval == 0 {
		cooldown := r.interval
		if cooldown == 0 {
			cooldown = autoScanStartupCooldown
		}
		if !failedAt.IsZero() && stamp.Before(failedAt.Add(cooldown)) {
			next := playbackStamp(failedAt.Add(cooldown))
			state.Status, state.Reason, state.NextAt = "waiting", "startup_cooldown", &next
		}
		return state, nil
	}

	// Old rows still provide a cadence reference, but only separately recorded
	// full requests can contribute to the failure budget.
	var latest *string
	if err := tx.QueryRow(ctx, `SELECT (SELECT coalesce(j.finished_at,j.created_at)
 FROM scan_jobs j LEFT JOIN scan_job_requests q ON q.job_id=j.id WHERE j.library_id=$1
 AND (q.operation::jsonb='{}'::jsonb OR q.job_id IS NULL AND coalesce(j.progress->>'folder_path','')=''
 AND coalesce(j.progress->>'recovery','')='' AND coalesce(j.progress->>'verify_contents','false')<>'true')
 ORDER BY coalesce(j.finished_at,j.created_at)::timestamptz DESC,j.id DESC LIMIT 1)`, library).Scan(&latest); err != nil {
		return state, scanScheduleError(err)
	}
	previous := r.started
	found := false
	for _, value := range []*string{lastScan, latest} {
		if value == nil || *value == "" {
			continue
		}
		date, err := time.Parse(time.RFC3339Nano, *value)
		if err != nil {
			return state, scanValueError("스캔 시각을 읽을 수 없습니다.")
		}
		if !found || date.After(previous) {
			previous = date
		}
		found = true
	}
	if next := previous.Add(r.interval); stamp.Before(next) {
		formatted := playbackStamp(next)
		state.Status, state.NextAt = "waiting", &formatted
	}
	return state, nil
}
