package main

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

var errDatabaseEncoding = errors.New("Go Core requires a PostgreSQL UTF8 database for multilingual JSON queries; restore into a UTF8 database before starting; the existing database was not changed")

// A JSON column can accept Unicode escapes in SQL_ASCII while later jsonb
// conversion fails. Check before schema writes or starting runtime workers.
func requireDatabaseUTF8(ctx context.Context, connection interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}) error {
	var encoding string
	if err := connection.QueryRow(ctx, "SHOW server_encoding").Scan(&encoding); err != nil {
		return errors.New("PostgreSQL encoding inspection failed")
	}
	if encoding != "UTF8" {
		return errDatabaseEncoding
	}
	return nil
}
