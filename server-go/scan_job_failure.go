package main

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net"
)

const scanJobFailureKey = "__musiccore_scan_failure_v1"

type scanFailureCode string

const (
	scanAuthentication     scanFailureCode = "authentication"
	scanPermission         scanFailureCode = "permission"
	scanTimeout            scanFailureCode = "timeout"
	scanConnection         scanFailureCode = "connection"
	scanInvalidFormat      scanFailureCode = "invalid_format"
	scanStorageUnavailable scanFailureCode = "storage_unavailable"
	scanSourceChanged      scanFailureCode = "source_changed"
	scanInterrupted        scanFailureCode = "interrupted"
	scanInternal           scanFailureCode = "internal"
)

type scanJobFailure struct {
	Code scanFailureCode `json:"code"`
}

func (failure scanJobFailure) valid() bool {
	switch failure.Code {
	case scanAuthentication, scanPermission, scanTimeout, scanConnection, scanInvalidFormat,
		scanStorageUnavailable, scanSourceChanged, scanInterrupted, scanInternal:
		return true
	default:
		return false
	}
}

type scanCategorizedError struct {
	error
	code scanFailureCode
}

func (e *scanCategorizedError) Unwrap() error { return e.error }

func scanCategorize(code scanFailureCode, err error) error {
	return &scanCategorizedError{error: err, code: code}
}

func scanFailureCodeOf(err error) scanFailureCode {
	var classified *scanCategorizedError
	var network net.Error
	switch {
	case errors.As(err, &classified):
		return classified.code
	case errors.Is(err, context.Canceled):
		return scanInterrupted
	case errors.Is(err, context.DeadlineExceeded):
		return scanTimeout
	case errors.Is(err, fs.ErrPermission):
		return scanPermission
	case errors.Is(err, errOriginalChanged):
		return scanSourceChanged
	case errors.Is(err, errOriginalUnavailable):
		return scanStorageUnavailable
	case errors.As(err, &network) && network.Timeout():
		return scanTimeout
	default:
		return scanInternal
	}
}

// Private job metadata is written with the terminal state. Earlier progress
// updates replace the public report, and cannot erase a terminal failure.
func scanTerminalProgress(raw json.RawMessage, code scanFailureCode, httpFailure *coreHTTPError) (json.RawMessage, error) {
	var progress map[string]json.RawMessage
	if err := json.Unmarshal(raw, &progress); err != nil || progress == nil {
		progress = map[string]json.RawMessage{}
	}
	if code != "" {
		progress[scanJobFailureKey], _ = json.Marshal(scanJobFailure{Code: code})
	}
	if httpFailure != nil {
		progress[scanHTTPFailureKey], _ = json.Marshal(httpFailure)
	}
	return json.Marshal(progress)
}
