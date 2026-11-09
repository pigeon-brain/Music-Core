package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"io"
	"math"
	"math/big"
	"os"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

const desktopSnapshotFormat = "musiccore-desktop-sqlite-v1"

var errDesktopImport = errors.New("desktop transfer refused; PostgreSQL transaction rolled back; original SQLite/key unchanged")

type desktopImportTable struct {
	Name    string   `json:"name"`
	Columns []string `json:"columns"`
	Rows    int64    `json:"rows"`
}
type desktopImportHeader struct {
	Format     string               `json:"format"`
	Schema     string               `json:"schema"`
	SchemaSHA  string               `json:"schema_sha256"`
	SourceSHA  string               `json:"source_sha256"`
	CoreKeySHA string               `json:"core_key_sha256"`
	Tables     []desktopImportTable `json:"tables"`
}
type desktopImportColumn struct{ name, kind string }

func desktopImportContract() map[string][]desktopImportColumn {
	result := map[string][]desktopImportColumn{}
	tables := regexp.MustCompile(`(?s)CREATE TABLE public\.([a-z_]+) \((.*?)\n\);`).FindAllStringSubmatch(standaloneBootstrapSQL, -1)
	col := regexp.MustCompile(`(?m)^    ("[a-z_0-9]+"|[a-z_0-9]+) (character varying\([0-9]+\)|double precision|text|jsonb?|integer|bigint|boolean|bytea)(?: |,|$)`)
	for _, t := range tables {
		if t[1] == "alembic_version" {
			continue
		}
		for _, c := range col.FindAllStringSubmatch(t[2], -1) {
			result[t[1]] = append(result[t[1]], desktopImportColumn{strings.Trim(c[1], `"`), c[2]})
		}
	}
	return result
}
func desktopSHA(data []byte) string { h := sha256.Sum256(data); return hex.EncodeToString(h[:]) }
func desktopValidSHA(value string) bool {
	b, e := hex.DecodeString(value)
	return e == nil && len(b) == 32 && value == strings.ToLower(value)
}

// Type tags keep JSON numbers distinct from lookalike user strings/objects.
func desktopCanonicalJSON(raw string) (string, error) {
	if !documentJSONUnicode([]byte(raw)) {
		return "", errDesktopImport
	}
	d := json.NewDecoder(strings.NewReader(raw))
	d.UseNumber()
	var value any
	if d.Decode(&value) != nil {
		return "", errDesktopImport
	}
	var extra any
	if d.Decode(&extra) != io.EOF {
		return "", errDesktopImport
	}
	var canonical func(any) (any, error)
	canonical = func(v any) (any, error) {
		switch x := v.(type) {
		case nil:
			return []any{"null"}, nil
		case string:
			return []any{"string", x}, nil
		case bool:
			return []any{"boolean", x}, nil
		case json.Number:
			if len(x) > 1000 {
				return nil, errDesktopImport
			}
			if i := strings.IndexAny(string(x), "eE"); i >= 0 {
				exponent, err := strconv.ParseInt(string(x)[i+1:], 10, 32)
				if err != nil || exponent < -4096 || exponent > 4096 {
					return nil, errDesktopImport
				}
			}
			rat, ok := new(big.Rat).SetString(string(x))
			if !ok || rat.Num().BitLen() > 1<<20 || rat.Denom().BitLen() > 1<<20 {
				return nil, errDesktopImport
			}
			return []any{"number", rat.RatString()}, nil
		case []any:
			out := make([]any, len(x))
			for i, v := range x {
				var e error
				out[i], e = canonical(v)
				if e != nil {
					return nil, e
				}
			}
			return []any{"array", out}, nil
		case map[string]any:
			keys := make([]string, 0, len(x))
			for k := range x {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			out := make([]any, 0, len(keys))
			for _, k := range keys {
				v, e := canonical(x[k])
				if e != nil {
					return nil, e
				}
				out = append(out, []any{k, v})
			}
			return []any{"object", out}, nil
		}
		return nil, errDesktopImport
	}
	out, e := canonical(value)
	if e != nil {
		return "", e
	}
	encoded, e := json.Marshal(out)
	return string(encoded), e
}
func desktopImportCell(cell *string, kind string, postgres bool) (any, *string, error) {
	if cell == nil {
		return nil, nil, nil
	}
	s := *cell
	var value any
	var normalized string
	switch {
	case strings.HasPrefix(kind, "character varying") || kind == "text":
		if strings.ContainsRune(s, 0) {
			return nil, nil, errDesktopImport
		}
		value = s
		normalized = s
	case kind == "json" || kind == "jsonb":
		var e error
		normalized, e = desktopCanonicalJSON(s)
		if e != nil {
			return nil, nil, e
		}
		value = json.RawMessage(s)
	case kind == "boolean":
		switch s {
		case "0":
			value = false
		case "1":
			value = true
		default:
			if !postgres {
				return nil, nil, errDesktopImport
			}
			switch s {
			case "t", "true":
				value = true
			case "f", "false":
				value = false
			default:
				return nil, nil, errDesktopImport
			}
		}
		normalized = strconv.FormatBool(value.(bool))
	case kind == "integer" || kind == "bigint":
		bits := 64
		if kind == "integer" {
			bits = 32
		}
		n, e := strconv.ParseInt(s, 10, bits)
		if e != nil {
			return nil, nil, errDesktopImport
		}
		if bits == 32 {
			value = int32(n)
		} else {
			value = n
		}
		normalized = strconv.FormatInt(n, 10)
	case kind == "double precision":
		n, e := strconv.ParseFloat(s, 64)
		if e != nil || math.IsNaN(n) || math.IsInf(n, 0) {
			return nil, nil, errDesktopImport
		}
		value = n
		normalized = strconv.FormatFloat(n, 'g', -1, 64)
	case kind == "bytea":
		var b []byte
		var e error
		if postgres {
			if !strings.HasPrefix(s, `\x`) {
				return nil, nil, errDesktopImport
			}
			b, e = hex.DecodeString(s[2:])
		} else {
			b, e = base64.StdEncoding.Strict().DecodeString(s)
		}
		if e != nil {
			return nil, nil, errDesktopImport
		}
		value = b
		normalized = base64.StdEncoding.EncodeToString(b)
	default:
		return nil, nil, errDesktopImport
	}
	return value, &normalized, nil
}

// SHA256 multiset sum plus count avoids collation-dependent sorting. Existing
// primary keys remain enabled; identical/duplicate rows cannot be inserted.
type desktopRowDigest struct {
	sum   big.Int
	count int64
}

func (d *desktopRowDigest) add(cells []*string) {
	raw, _ := json.Marshal(cells)
	h := sha256.Sum256(raw)
	d.sum.Add(&d.sum, new(big.Int).SetBytes(h[:]))
	d.sum.And(&d.sum, new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 256), big.NewInt(1)))
	d.count++
}
func (d *desktopRowDigest) String() string { return fmt.Sprintf("%064x:%d", &d.sum, d.count) }

type desktopImportRows struct {
	scanner   *bufio.Scanner
	table     desktopImportTable
	columns   []desktopImportColumn
	remaining int64
	values    []any
	err       error
	digest    desktopRowDigest
}

func (r *desktopImportRows) Next() bool {
	if r.remaining == 0 || r.err != nil {
		return false
	}
	if !r.scanner.Scan() {
		r.err = errDesktopImport
		return false
	}
	var row struct {
		Table  string    `json:"table"`
		Values []*string `json:"values"`
	}
	raw := r.scanner.Bytes()
	if !documentJSONUnicode(raw) || tracksDecode(raw, &row) != nil || row.Table != r.table.Name || len(row.Values) != len(r.columns) {
		r.err = errDesktopImport
		return false
	}
	normalized := make([]*string, len(row.Values))
	r.values = make([]any, len(row.Values))
	for i, c := range r.columns {
		r.values[i], normalized[i], r.err = desktopImportCell(row.Values[i], c.kind, false)
		if r.err != nil {
			return false
		}
	}
	r.digest.add(normalized)
	r.remaining--
	return true
}
func (r *desktopImportRows) Values() ([]any, error) { return r.values, r.err }
func (r *desktopImportRows) Err() error             { return r.err }
func desktopValidateTarget(ctx context.Context, tx pgx.Tx, contract map[string][]desktopImportColumn) error {
	var revision string
	var versions int
	if e := tx.QueryRow(ctx, `SELECT count(*),coalesce(min(version_num),'') FROM public.alembic_version`).Scan(&versions, &revision); e != nil || versions != 1 || revision != standaloneSchemaHead {
		return errDesktopImport
	}
	rows, e := tx.Query(ctx, `SELECT table_name,column_name,udt_name FROM information_schema.columns WHERE table_schema='public' ORDER BY table_name,ordinal_position`)
	if e != nil {
		return e
	}
	actual := map[string][]desktopImportColumn{}
	for rows.Next() {
		var t, c, k string
		if e = rows.Scan(&t, &c, &k); e != nil {
			rows.Close()
			return e
		}
		actual[t] = append(actual[t], desktopImportColumn{c, k})
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return e
	}
	rules := []desktopImportColumn{{"library_id", "varchar"}, {"literal_names", "jsonb"}, {"version", "int4"}}
	if !slices.Equal(actual["library_artist_rules"], rules) || len(actual) != len(contract)+2 {
		return errDesktopImport
	}
	kinds := map[string]string{"integer": "int4", "bigint": "int8", "double precision": "float8", "boolean": "bool", "bytea": "bytea", "text": "text", "json": "json", "jsonb": "jsonb"}
	for name, cols := range contract {
		got := actual[name]
		if len(got) != len(cols) {
			return errDesktopImport
		}
		for i, c := range cols {
			kind := kinds[c.kind]
			if strings.HasPrefix(c.kind, "character varying") {
				kind = "varchar"
			}
			if got[i].name != c.name || got[i].kind != kind {
				return errDesktopImport
			}
		}
	}
	constraints := regexp.MustCompile(`ADD CONSTRAINT ([a-z_0-9]+) `).FindAllStringSubmatch(standaloneBootstrapSQL, -1)
	expected := map[string]bool{
		"library_artist_rules_pkey": true, "library_artist_rules_library_id_fkey": true,
		"ck_library_artist_rules_version": true,
	}
	for _, c := range constraints {
		expected[c[1]] = true
	}
	rows, e = tx.Query(ctx, `SELECT conname FROM pg_constraint c JOIN pg_namespace n ON n.oid=c.connamespace WHERE n.nspname='public' AND c.contype <> 'n'`)
	if e != nil {
		return e
	}
	for rows.Next() {
		var name string
		if e = rows.Scan(&name); e != nil || !expected[name] {
			rows.Close()
			return errDesktopImport
		}
		delete(expected, name)
	}
	e = rows.Err()
	rows.Close()
	if e != nil || len(expected) != 0 {
		return errDesktopImport
	}
	var triggers int
	if e = tx.QueryRow(ctx, `SELECT count(*) FROM pg_trigger t JOIN pg_class c ON c.oid=t.tgrelid JOIN pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname='public' AND NOT t.tgisinternal`).Scan(&triggers); e != nil || triggers != 0 {
		return errDesktopImport
	}
	return nil
}
func importDesktopSnapshot(parent context.Context, pool *pgxpool.Pool, filename, expectedSHA, token, dsn string) (map[string]any, error) {
	if !desktopValidSHA(expectedSHA) || len(token) < 24 {
		return nil, errDesktopImport
	}
	file, e := os.Open(filename)
	if e != nil {
		return nil, errDesktopImport
	}
	defer file.Close()
	info, e := file.Stat()
	if e != nil || !info.Mode().IsRegular() || info.Size() > 64<<30 {
		return nil, errDesktopImport
	}
	checksum := sha256.New()
	scanner := bufio.NewScanner(io.TeeReader(file, checksum))
	scanner.Buffer(make([]byte, 64<<10), 64<<20)
	if !scanner.Scan() {
		return nil, errDesktopImport
	}
	var header desktopImportHeader
	if !documentJSONUnicode(scanner.Bytes()) || tracksDecode(scanner.Bytes(), &header) != nil || header.Format != desktopSnapshotFormat || header.Schema != desktopSnapshotSchema || header.SchemaSHA != desktopSHA([]byte(standaloneBootstrapSQL)) || !desktopValidSHA(header.SourceSHA) || header.CoreKeySHA != desktopSHA([]byte(token)) {
		return nil, errDesktopImport
	}
	contract := desktopImportContract()
	if len(contract) != 41 || len(header.Tables) != 41 {
		return nil, errDesktopImport
	}
	seen := map[string]bool{}
	deps := regexp.MustCompile(`ALTER TABLE ONLY public\.([a-z_]+)\s+ADD CONSTRAINT [^;]+?FOREIGN KEY [^;]+?REFERENCES public\.([a-z_]+)`).FindAllStringSubmatch(standaloneBootstrapSQL, -1)
	for _, table := range header.Tables {
		cols, ok := contract[table.Name]
		if !ok || seen[table.Name] || table.Rows < 0 || table.Rows > 1_000_000_000 || len(table.Columns) != len(cols) {
			return nil, errDesktopImport
		}
		for i, c := range cols {
			if c.name != table.Columns[i] {
				return nil, errDesktopImport
			}
		}
		for _, dep := range deps {
			if dep[1] == table.Name && !seen[dep[2]] {
				return nil, errDesktopImport
			}
		}
		seen[table.Name] = true
	}
	ctx, cancel := context.WithTimeout(parent, 15*time.Minute)
	defer cancel()
	tx, e := pool.Begin(ctx)
	if e != nil {
		return nil, errDesktopImport
	}
	defer func() {
		cleanup, stop := context.WithTimeout(context.Background(), 3*time.Second)
		defer stop()
		_ = tx.Rollback(cleanup)
	}()
	if e = requireDatabaseUTF8(ctx, tx); e != nil {
		return nil, e
	}
	var owned bool
	if e = tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock(714260102)`).Scan(&owned); e != nil || !owned {
		return nil, errDesktopImport
	}
	if _, e = tx.Exec(ctx, `SET LOCAL lock_timeout='3s'; SET LOCAL bytea_output='hex'`); e != nil {
		return nil, errDesktopImport
	}
	names := []string{pgx.Identifier{"public", "alembic_version"}.Sanitize(), pgx.Identifier{"public", "library_artist_rules"}.Sanitize()}
	for name := range contract {
		names = append(names, pgx.Identifier{"public", name}.Sanitize())
	}
	sort.Strings(names)
	if _, e = tx.Exec(ctx, "LOCK TABLE "+strings.Join(names, ",")+" IN ACCESS EXCLUSIVE MODE"); e != nil {
		return nil, errDesktopImport
	}
	if desktopValidateTarget(ctx, tx, contract) != nil {
		return nil, fmt.Errorf("%w: target schema validation", errDesktopImport)
	}
	var rulesCount int64
	if e = tx.QueryRow(ctx, "SELECT count(*) FROM public.library_artist_rules").Scan(&rulesCount); e != nil || rulesCount != 0 {
		return nil, errDesktopImport
	}
	for name := range contract {
		var count int64
		if e = tx.QueryRow(ctx, "SELECT count(*) FROM "+pgx.Identifier{"public", name}.Sanitize()).Scan(&count); e != nil || count != 0 {
			return nil, errDesktopImport
		}
	}
	fingerprints := map[string]string{}
	counts := map[string]int64{}
	for _, table := range header.Tables {
		source := &desktopImportRows{scanner: scanner, table: table, columns: contract[table.Name], remaining: table.Rows}
		count, e := tx.CopyFrom(ctx, pgx.Identifier{"public", table.Name}, table.Columns, source)
		if e != nil || source.err != nil || count != table.Rows {
			return nil, fmt.Errorf("%w: copy %s", errDesktopImport, table.Name)
		}
		fingerprints[table.Name] = source.digest.String()
		counts[table.Name] = count
	}
	if scanner.Scan() || scanner.Err() != nil || hex.EncodeToString(checksum.Sum(nil)) != expectedSHA {
		return nil, fmt.Errorf("%w: snapshot checksum or framing", errDesktopImport)
	}
	for _, table := range header.Tables {
		expressions := make([]string, len(table.Columns))
		for i, c := range table.Columns {
			expressions[i] = pgx.Identifier{c}.Sanitize() + "::text"
		}
		rows, e := tx.Query(ctx, "SELECT "+strings.Join(expressions, ",")+" FROM "+pgx.Identifier{"public", table.Name}.Sanitize())
		if e != nil {
			return nil, errDesktopImport
		}
		var digest desktopRowDigest
		for rows.Next() {
			cells := make([]*string, len(table.Columns))
			dest := make([]any, len(cells))
			for i := range cells {
				dest[i] = &cells[i]
			}
			if rows.Scan(dest...) != nil {
				rows.Close()
				return nil, errDesktopImport
			}
			for i, c := range contract[table.Name] {
				_, cells[i], e = desktopImportCell(cells[i], c.kind, true)
				if e != nil {
					rows.Close()
					return nil, errDesktopImport
				}
			}
			digest.add(cells)
		}
		e = rows.Err()
		rows.Close()
		if e != nil || digest.String() != fingerprints[table.Name] {
			return nil, fmt.Errorf("%w: readback %s", errDesktopImport, table.Name)
		}
	}
	if e = tx.Commit(ctx); e != nil {
		return nil, errors.New("desktop transfer commit did not confirm success; inspect target before retrying; original SQLite/key unchanged")
	}
	return map[string]any{"format": desktopSnapshotFormat, "verified": true, "schema": desktopSnapshotSchema, "snapshot_sha256": expectedSHA, "source_sha256": header.SourceSHA, "core_key_sha256": header.CoreKeySHA, "target_dsn_sha256": desktopSHA([]byte(dsn)), "table_count": 41, "rows": counts, "row_fingerprints": fingerprints}, nil
}
