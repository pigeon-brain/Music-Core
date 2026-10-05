package main

import (
	"context"
	"crypto/md5"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

type sonicCandidate struct {
	ExternalID string  `json:"external_id"`
	Similarity float64 `json:"similarity"`
}

// Created from server settings, never from a user-supplied discovery body.
// The credential lives in this adapter and is neither logged nor cached in results.
type discoverySonicProvider struct {
	base, username, password string
	client                   *http.Client
	supported                atomic.Bool
}

func newDiscoverySonicProvider(base, username, password string) (*discoverySonicProvider, error) {
	u, err := url.Parse(strings.TrimRight(base, "/"))
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, errors.New("음향 추천 연결 설정을 확인하세요.")
	}
	transport := &http.Transport{Proxy: http.ProxyFromEnvironment,
		DialContext:         (&net.Dialer{Timeout: 3 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		TLSHandshakeTimeout: 3 * time.Second, ResponseHeaderTimeout: 5 * time.Second,
		MaxIdleConns: 2, MaxIdleConnsPerHost: 2, IdleConnTimeout: 30 * time.Second}
	return &discoverySonicProvider{base: u.String(), username: username, password: password,
		client: &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

func (p *discoverySonicProvider) close() { p.client.CloseIdleConnections() }

func (p *discoverySonicProvider) call(ctx context.Context, method string, fields url.Values) (map[string]any, error) {
	if method != "getOpenSubsonicExtensions" && method != "getSonicSimilarTracks" {
		return nil, errors.New("음향 추천 요청 형식이 올바르지 않습니다.")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var random [12]byte
	if _, err := rand.Read(random[:]); err != nil {
		return nil, err
	}
	salt := hex.EncodeToString(random[:])
	// MD5 is the existing Subsonic password+salt wire protocol, not a DB digest.
	token := md5.Sum([]byte(p.password + salt))
	parameters := url.Values{"u": {p.username}, "t": {hex.EncodeToString(token[:])}, "s": {salt}, "v": {"1.16.1"}, "c": {"MusicCore"}, "f": {"json"}}
	for key, value := range fields {
		parameters[key] = value
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, p.base+"/rest/"+method+".view", strings.NewReader(parameters.Encode()))
	if err != nil {
		return nil, errors.New("음향 추천 연결 설정을 확인하세요.")
	}
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response, err := p.client.Do(r)
	if err != nil {
		return nil, errors.New("음향 추천 연결에 실패했습니다.")
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, errors.New("음향 추천 서버 응답을 확인하세요.")
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, (8<<20)+1))
	if err != nil || len(raw) > 8<<20 {
		return nil, errors.New("음향 추천 응답 크기 또는 시간을 확인하세요.")
	}
	var envelope map[string]any
	if tracksDecode(raw, &envelope) != nil {
		return nil, errors.New("음향 추천 응답 형식이 올바르지 않습니다.")
	}
	root, ok := envelope["subsonic-response"].(map[string]any)
	if !ok || root["status"] != "ok" {
		return nil, errors.New("음향 추천 API 응답을 확인하세요.")
	}
	return root, nil
}

func discoverySonicCandidates(root map[string]any) ([]sonicCandidate, error) {
	rows, ok := root["sonicMatch"].([]any)
	if !ok {
		return nil, errors.New("음향 추천 응답 형식이 올바르지 않습니다.")
	}
	if len(rows) > 1000 {
		rows = rows[:1000]
	}
	result := []sonicCandidate{}
	for _, value := range rows {
		row, ok := value.(map[string]any)
		if !ok {
			continue
		}
		entry, ok := row["entry"].(map[string]any)
		if !ok {
			continue
		}
		id, ok := entry["id"].(string)
		if !ok {
			continue
		}
		n, ok := row["similarity"].(json.Number)
		if !ok {
			continue
		}
		score, err := n.Float64()
		if err != nil || math.IsNaN(score) || math.IsInf(score, 0) || score < 0 || score > 1 {
			continue
		}
		result = append(result, sonicCandidate{id, score})
	}
	return result, nil
}

func (p *discoverySonicProvider) sonicCandidates(ctx context.Context, id string, limit int) ([]sonicCandidate, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if !p.supported.Load() {
		root, err := p.call(ctx, "getOpenSubsonicExtensions", nil)
		if err != nil {
			return nil, err
		}
		rows, _ := root["openSubsonicExtensions"].([]any)
		for _, value := range rows {
			row, ok := value.(map[string]any)
			if !ok || row["name"] != "sonicSimilarity" {
				continue
			}
			versions, _ := row["versions"].([]any)
			for _, version := range versions {
				_, number := version.(json.Number)
				if version == true || number && playbackIntegerEqual(version, 1) {
					p.supported.Store(true)
				}
			}
		}
		if !p.supported.Load() {
			return nil, errors.New("Navidrome의 sonicSimilarity 확장이 활성화되지 않았습니다.")
		}
	}
	if limit < 1 {
		limit = 1
	}
	if limit > 1000 {
		limit = 1000
	}
	root, err := p.call(ctx, "getSonicSimilarTracks", url.Values{"id": {id}, "count": {strconv.Itoa(limit)}})
	if err != nil {
		return nil, err
	}
	return discoverySonicCandidates(root)
}
