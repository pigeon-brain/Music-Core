package main

import "errors"

type tokenInput struct {
	User      string
	Libraries []string
}

// TokenInput's pattern accepts only ASCII identifiers, without trimming. Its
// library entries are strings, not UUID fields; keep their order and duplicates
// for the later database authorization check. Unsupported bodies use Python's
// original validation response through the HTTP handler's unchanged fallback.
func parseTokenInput(raw []byte) (tokenInput, error) {
	input := tokenInput{Libraries: []string{}}
	var fields map[string]any
	if !documentJSONUnicode(raw) || tracksDecode(raw, &fields) != nil || fields == nil {
		return input, errors.New("invalid token body")
	}
	for key := range fields {
		if key != "user_id" && key != "library_ids" {
			return input, errors.New("unknown token field")
		}
	}
	user, ok := fields["user_id"].(string)
	if !ok || len(user) < 1 || len(user) > 100 {
		return input, errors.New("invalid token user")
	}
	for i := 0; i < len(user); i++ {
		c := user[i]
		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return input, errors.New("invalid token user")
		}
	}
	libraries, ok := fields["library_ids"].([]any)
	if !ok || len(libraries) > 100 {
		return input, errors.New("invalid token libraries")
	}
	input.User = user
	input.Libraries = make([]string, len(libraries))
	for i, library := range libraries {
		if input.Libraries[i], ok = library.(string); !ok {
			return input, errors.New("invalid token library")
		}
	}
	return input, nil
}
