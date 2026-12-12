package main

import (
	"net/http"
	"strings"
)

func rootRecoveryConflict() error {
	return scanCategorize(scanSourceChanged, &coreHTTPError{409, "저장소나 카탈로그가 변경됐습니다. 교체 폴더를 다시 확인해 주세요."})
}

func (s *server) serveRootRecovery(w http.ResponseWriter, r *http.Request) bool {
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if s.lifecycle == nil || s.scans == nil || len(parts) != 4 || parts[0] != "api" || parts[1] != "libraries" || parts[3] != "root-recovery" {
		return false
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		detail(w, 405, "Method Not Allowed")
		return true
	}
	library, err := tracksUUID(parts[2])
	raw, ok := readCoreJSONBody(r)
	var input map[string]any
	if err != nil || !ok || tracksDecode(raw, &input) != nil || input == nil || len(input) > 1 {
		detail(w, 422, "저장소 복구 요청을 확인해 주세요.")
		return true
	}
	operation := scanOperation{Recovery: "verify"}
	if len(input) == 1 {
		id, ok := input["verification_id"].(string)
		verified, err := tracksUUID(id)
		if !ok || err != nil {
			detail(w, 422, "저장소 검증 작업을 확인해 주세요.")
			return true
		}
		operation = scanOperation{Recovery: "apply", VerificationID: verified}
	}
	job, err := s.scans.submitOperation(r.Context(), r.Header.Get("Authorization"), library, true, operation)
	if err != nil {
		writeCoreFailure(w, r, err, "저장소 복구 작업을 시작할 수 없습니다.")
	} else {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		writePlaybackJSONStatus(w, r, http.StatusAccepted, job)
	}
	return true
}
