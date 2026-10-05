package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
)

func documentID() (string, error) {
	bytes := make([]byte, 16)
	if _, err := rand.Read(bytes); err != nil {
		return "", err
	}
	bytes[6] = (bytes[6] & 15) | 64
	bytes[8] = (bytes[8] & 63) | 128
	text := hex.EncodeToString(bytes)
	return text[:8] + "-" + text[8:12] + "-" + text[12:16] + "-" + text[16:20] + "-" + text[20:], nil
}

func documentWriteError(err error) error {
	var constraint *pgconn.PgError
	if errors.As(err, &constraint) && strings.HasPrefix(constraint.Code, "23") {
		return &coreHTTPError{409, "이미 등록됐거나 다른 요청과 충돌했습니다. 새로고침하세요."}
	}
	return err
}
