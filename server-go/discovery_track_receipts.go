package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

var trackReceiptDigest = regexp.MustCompile(`^[0-9a-f]{64}$`)

type trackAnalysisReceipt struct {
	Audio     string
	Embedding string
}

func parseTrackAnalysisReceipts(raw []byte, ids []string) map[string]trackAnalysisReceipt {
	fields, err := trackAnalysisObject(raw)
	var rows []json.RawMessage
	if err != nil || json.Unmarshal(fields["tracks"], &rows) != nil || rows == nil || len(rows) > len(ids) {
		return nil
	}
	allowed := make(map[string]bool, len(ids))
	for _, id := range ids {
		allowed[id] = true
	}
	receipts := make(map[string]trackAnalysisReceipt, len(rows))
	for _, raw := range rows {
		fields, err := trackAnalysisObject(raw)
		var id string
		var row trackAnalysisReceipt
		if err != nil || json.Unmarshal(fields["id"], &id) != nil || !allowed[id] ||
			json.Unmarshal(fields["audio_sha256"], &row.Audio) != nil || !trackReceiptDigest.MatchString(row.Audio) ||
			json.Unmarshal(fields["embedding_sha256"], &row.Embedding) != nil || !trackReceiptDigest.MatchString(row.Embedding) {
			return nil
		}
		if _, exists := receipts[id]; exists {
			return nil
		}
		receipts[id] = row
	}
	return receipts
}

func (p *audioMuseProvider) trackAnalysisReceipts(parent context.Context, ids []string) map[string]trackAnalysisReceipt {
	if p.revisionToken == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(parent, 2*time.Second)
	defer cancel()
	select {
	case p.trackChecks <- struct{}{}:
		defer func() { <-p.trackChecks }()
	default:
		return nil
	}
	params := url.Values{"server": {p.server}, "ids": {strings.Join(ids, ",")}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		p.transport.base+"/plugins/musiccore_revisions/tracks?"+params.Encode(), nil)
	if err != nil {
		return nil
	}
	req.Header.Set("Authorization", "Bearer "+p.token)
	req.Header.Set("X-MusicCore-Revision-Token", p.revisionToken)
	req.Header.Set("Accept", "application/json")
	response, err := p.transport.client.Do(req)
	if err != nil {
		return nil
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, 8193))
	if err != nil || len(raw) > 8192 {
		return nil
	}
	return parseTrackAnalysisReceipts(raw, ids)
}
