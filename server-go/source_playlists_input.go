package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"unicode/utf8"
)

// Passwords are request-local and must never enter JSON or error messages.
type sourcePlaylistInput struct {
	Source, External, Username, Password string `json:"-"`
	Configured, Skip                     bool   `json:"-"`
	Revision, Playlist, Operation, Name  string
	Version                              int64
}

func parseSourcePlaylistInput(raw []byte, action string) (sourcePlaylistInput, error) {
	var in sourcePlaylistInput
	var f map[string]any
	bad := errors.New("invalid source playlist input")
	if !documentJSONUnicode(raw) || tracksDecode(raw, &f) != nil || f == nil {
		return in, bad
	}
	allowed := map[string]bool{"source_id": true, "configured": true, "username": true, "password": true}
	if action != "list" {
		allowed["external_id"] = true
	}
	if action == "copy" || action == "attach" {
		for _, k := range []string{"preview_revision", "expected_version", "skip_unmatched"} {
			allowed[k] = true
		}
	}
	if action == "copy" {
		for _, k := range []string{"playlist_id", "operation_id", "name"} {
			allowed[k] = true
		}
	}
	for k := range f {
		if !allowed[k] {
			return in, bad
		}
	}
	text := func(k string, min, max int, required bool) (string, error) {
		v, exists := f[k]
		if !exists && !required {
			return "", nil
		}
		s, ok := v.(string)
		if !ok || utf8.RuneCountInString(s) < min || utf8.RuneCountInString(s) > max {
			return "", bad
		}
		return s, nil
	}
	var err error
	v, err := text("source_id", 1, 100, true)
	if err != nil {
		return in, err
	}
	if in.Source, err = tracksUUID(v); err != nil {
		return in, bad
	}
	if in.Username, err = text("username", 0, 200, false); err != nil {
		return in, err
	}
	if v, ok := f["password"]; ok {
		var valid bool
		in.Password, valid = v.(string)
		if !valid {
			return in, bad
		}
	}
	for _, k := range []string{"configured", "skip_unmatched"} {
		if v, ok := f[k]; ok {
			flag, e := tracksBool(v)
			if e != nil {
				return in, bad
			}
			if k == "configured" {
				in.Configured = flag
			} else {
				in.Skip = flag
			}
		}
	}
	if action != "list" {
		if in.External, err = text("external_id", 1, 500, true); err != nil {
			return in, err
		}
	}
	if action == "copy" || action == "attach" {
		if in.Revision, err = text("preview_revision", 64, 64, true); err != nil {
			return in, err
		}
		for _, c := range in.Revision {
			if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
				return in, bad
			}
		}
		v, exists := f["expected_version"]
		if !exists && action == "attach" {
			return in, bad
		}
		if exists {
			n, e := playlistInteger(v)
			if e != nil || !n.IsInt64() || n.Sign() < 0 || action == "attach" && n.Sign() < 1 {
				return in, bad
			}
			in.Version = n.Int64()
		}
	}
	if action == "copy" {
		for _, k := range []string{"playlist_id", "operation_id"} {
			v, e := text(k, 1, 100, true)
			if e != nil {
				return in, bad
			}
			id, e := tracksUUID(v)
			if e != nil {
				return in, bad
			}
			if k == "playlist_id" {
				in.Playlist = id
			} else {
				in.Operation = id
			}
		}
		if in.Name, err = text("name", 1, 200, true); err != nil {
			return in, err
		}
		in.Name = documentStrip(in.Name)
		if in.Name == "" {
			return in, bad
		}
	}
	return in, nil
}

// Python's preview digest uses ensure_ascii=False. The existing compact
// serializer is ASCII for durable receipts, so preview strings need this variant.
func sourcePlaylistCompact(value any) (string, error) {
	switch v := value.(type) {
	case nil:
		return "null", nil
	case string:
		var out strings.Builder
		out.WriteByte('"')
		for _, r := range v {
			switch r {
			case '"', '\\':
				out.WriteByte('\\')
				out.WriteRune(r)
			case '\b':
				out.WriteString(`\b`)
			case '\f':
				out.WriteString(`\f`)
			case '\n':
				out.WriteString(`\n`)
			case '\r':
				out.WriteString(`\r`)
			case '\t':
				out.WriteString(`\t`)
			default:
				if r < 32 {
					const h = "0123456789abcdef"
					out.WriteString(`\u00`)
					out.WriteByte(h[r>>4])
					out.WriteByte(h[r&15])
				} else {
					out.WriteRune(r)
				}
			}
		}
		out.WriteByte('"')
		return out.String(), nil
	case []any:
		items := make([]string, len(v))
		for i, item := range v {
			s, e := sourcePlaylistCompact(item)
			if e != nil {
				return "", e
			}
			items[i] = s
		}
		return "[" + strings.Join(items, ",") + "]", nil
	default:
		return "", errors.New("invalid source playlist revision value")
	}
}
func sourcePlaylistRevision(value []any) (string, error) {
	s, e := sourcePlaylistCompact(value)
	if e != nil {
		return "", e
	}
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:]), nil
}
