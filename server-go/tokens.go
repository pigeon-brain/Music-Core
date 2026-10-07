package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type issuedToken struct {
	ID    string `json:"id"`
	Token string `json:"token"`
	User  string `json:"user_id"`
}

// A DB user named owner is not an administrator. Only the configured owner
// credential grants administrative rights in this bearer-only migration stage.
func (s *server) authenticateAdmin(ctx context.Context, tx pgx.Tx, header string) (principal, error) {
	actor, err := s.authenticate(ctx, tx, header)
	if err != nil {
		return actor, err
	}
	digest, err := hex.DecodeString(actor.Digest)
	if err != nil || subtle.ConstantTimeCompare(digest, s.adminDigest[:]) != 1 {
		return actor, &coreHTTPError{403, "관리자 권한이 필요합니다."}
	}
	return actor, nil
}

func (s *server) issueToken(ctx context.Context, authorization string, input tokenInput) (*issuedToken, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	actor, err := s.authenticateAdmin(ctx, tx, authorization)
	if err != nil {
		return nil, err
	}
	valid := input.User != "owner"
	known := map[string]bool{}
	for _, id := range actor.Libraries {
		known[id] = true
	}
	for _, id := range input.Libraries {
		valid = valid && known[id]
	}
	if !valid {
		return nil, &coreHTTPError{400, "사용자 또는 라이브러리 설정이 올바르지 않습니다."}
	}
	// Match secrets.token_urlsafe(32): 256 bits, URL-safe encoding, no padding.
	bytes := make([]byte, 32)
	if _, err = rand.Read(bytes); err != nil {
		return nil, err
	}
	secret := base64.RawURLEncoding.EncodeToString(bytes)
	digest := sha256.Sum256([]byte(secret))
	id, err := documentID()
	if err != nil {
		return nil, err
	}
	libraries, err := json.Marshal(input.Libraries)
	if err != nil {
		return nil, err
	}
	_, err = tx.Exec(ctx, `INSERT INTO api_tokens (id,user_id,digest,library_ids,revoked) VALUES ($1,$2,$3,$4,false)`, id, input.User, hex.EncodeToString(digest[:]), libraries)
	if err != nil {
		return nil, documentWriteError(err)
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, documentWriteError(err)
	}
	return &issuedToken{ID: id, Token: secret, User: input.User}, nil
}

func (s *server) revokeToken(ctx context.Context, authorization, id string) error {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = s.authenticateAdmin(ctx, tx, authorization); err != nil {
		return err
	}
	changed, err := tx.Exec(ctx, `UPDATE api_tokens SET revoked=true WHERE id=$1`, id)
	if err != nil {
		return documentWriteError(err)
	}
	if changed.RowsAffected() != 1 {
		return &coreHTTPError{404, "Not Found"}
	}
	return documentWriteError(tx.Commit(ctx))
}

func (s *server) serveTokens(w http.ResponseWriter, r *http.Request) bool {
	id := ""
	var input tokenInput
	if r.URL.Path == "/api/tokens" {
		if r.Method != http.MethodPost {
			return s.rejectCoreMethod(w, r, "POST")
		}
		raw, ok := readCoreJSONBody(r)
		if !ok {
			return s.rejectCoreValidation(w, r, raw, true)
		}
		var err error
		if input, err = parseTokenInput(raw); err != nil {
			return s.rejectCoreValidation(w, r, raw, true)
		}
	} else {
		parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/"), "/")
		if len(parts) != 3 || parts[0] != "api" || parts[1] != "tokens" || parts[2] == "" {
			return false
		}
		if r.Method != http.MethodDelete {
			return s.rejectCoreMethod(w, r, "DELETE")
		}
		id = parts[2]
		// Retain legacy invalid database-text behavior during the pilot.
		if strings.ContainsRune(id, 0) {
			return s.rejectCoreValidation(w, r, nil, true)
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 50*time.Second)
	defer cancel()
	var result any
	var err error
	if id == "" {
		result, err = s.issueToken(ctx, r.Header.Get("Authorization"), input)
	} else {
		err = s.revokeToken(ctx, r.Header.Get("Authorization"), id)
		result = map[string]bool{"revoked": true}
	}
	if err != nil {
		writeCoreFailure(w, r, err, "토큰을 처리할 수 없습니다.")
		return true
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Music-Core-Tokens", "go-postgresql")
	if id == "" {
		w.WriteHeader(http.StatusCreated)
	}
	_ = json.NewEncoder(w).Encode(result)
	return true
}
