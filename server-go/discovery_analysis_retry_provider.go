package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
)

func analysisRetryDigest(value string) string {
	digest := sha256.Sum256([]byte(value))
	return hex.EncodeToString(digest[:])
}

func (p *audioMuseProvider) analysisProviderKey() string {
	// Credentials and the selected Core music server do not change the engine
	// queue. Equivalent host spellings and default ports use the same fence.
	u, _ := url.Parse(p.transport.base)
	host, port := strings.ToLower(u.Hostname()), u.Port()
	if (u.Scheme == "http" && port == "80") || (u.Scheme == "https" && port == "443") {
		port = ""
	}
	if port != "" {
		host = net.JoinHostPort(host, port)
	}
	return analysisRetryDigest("audiomuse\x00" + u.Scheme + "\x00" + host + "\x00" + u.EscapedPath())
}

func (p *audioMuseProvider) analysisFailureVersion(task upstreamAnalysisTask) string {
	if task.kind != "main_analysis" || task.status != "FAIL" || !validUUID(task.id) {
		return ""
	}
	return analysisRetryDigest(p.analysisProviderKey() + "\x00" + strings.ToLower(task.id))
}

type analysisRetryUpstream struct {
	ErrorCode int    `json:"error_code"`
	TaskID    string `json:"task_id"`
	TaskType  string `json:"task_type"`
	Status    string `json:"status"`
	State     string `json:"state"`
	DBType    string `json:"task_type_from_db"`
}

func (p *audioMuseProvider) callAnalysisRetry(ctx context.Context, method, path string) (int, analysisRetryUpstream) {
	var value analysisRetryUpstream
	var body io.Reader
	if method == http.MethodPost {
		body = strings.NewReader("{}")
	}
	req, err := http.NewRequestWithContext(ctx, method, p.transport.base+path, body)
	if err != nil {
		return 0, value
	}
	if method == http.MethodPost {
		req.GetBody = nil // The engine does not support idempotency or replay.
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Authorization", "Bearer "+p.token)
	req.Header.Set("Accept", "application/json")
	response, err := p.transport.client.Do(req)
	if err != nil {
		return 0, value
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, analysisStatusMaxBytes+1))
	if err != nil || len(raw) > analysisStatusMaxBytes || json.Unmarshal(raw, &value) != nil {
		return 0, analysisRetryUpstream{}
	}
	return response.StatusCode, value
}
