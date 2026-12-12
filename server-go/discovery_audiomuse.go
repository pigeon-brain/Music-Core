package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

type audioMuseProvider struct {
	transport     *discoverySonicProvider
	token, server string
	revisionToken string
	analysis      analysisStatusCache
	trackChecks   chan struct{}
}

func newAudioMuseProvider(base, token, server string) (*audioMuseProvider, error) {
	if token == "" || server == "" {
		return nil, errors.New("AudioMuse 인증 토큰과 Music Core 음악 서버 선택을 설정하세요.")
	}
	transport, err := newDiscoverySonicProvider(base, "", "")
	if err != nil {
		return nil, err
	}
	return &audioMuseProvider{transport: transport, token: token, server: server, trackChecks: make(chan struct{}, 4)}, nil
}

func (p *audioMuseProvider) close() { p.transport.close() }

func (p *audioMuseProvider) sonicCandidates(ctx context.Context, id string, limit int) ([]sonicCandidate, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	limit = max(1, min(1000, limit))
	parameters := url.Values{"item_id": {id}, "n": {strconv.Itoa(limit)},
		"server": {p.server}, "eliminate_duplicates": {"false"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		p.transport.base+"/api/similar_tracks?"+parameters.Encode(), nil)
	if err != nil {
		return nil, errors.New("AudioMuse 연결 설정을 확인하세요.")
	}
	req.Header.Set("Authorization", "Bearer "+p.token)
	req.Header.Set("Accept", "application/json")
	response, err := p.transport.client.Do(req)
	if err != nil {
		return nil, errors.New("AudioMuse 연결에 실패했습니다.")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, errors.New("AudioMuse 분석 결과를 조회하지 못했습니다.")
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, (8<<20)+1))
	if err != nil || len(raw) > 8<<20 {
		return nil, errors.New("AudioMuse 응답 크기 또는 시간을 확인하세요.")
	}
	var rows []map[string]any
	if tracksDecode(raw, &rows) != nil || rows == nil {
		return nil, errors.New("AudioMuse 응답 형식이 올바르지 않습니다.")
	}
	result := []sonicCandidate{}
	seen := map[string]bool{}
	for _, row := range rows {
		item, ok := row["item_id"].(string)
		if !ok || item == "" || seen[item] {
			continue
		}
		distance, ok := row["distance"].(json.Number)
		if !ok {
			continue
		}
		value, err := distance.Float64()
		if err != nil || math.IsNaN(value) || math.IsInf(value, 0) || value < 0 {
			continue
		}
		// Preserve distance ordering on the discovery engine's 0..1 score scale.
		result = append(result, sonicCandidate{ExternalID: item, Similarity: 1 / (1 + value)})
		seen[item] = true
		if len(result) == limit {
			break
		}
	}
	return result, nil
}
