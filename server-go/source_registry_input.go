package main

import (
	"errors"
	"net"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"
	"golang.org/x/text/unicode/norm"
)

// JSON exclusion keeps plaintext credentials out of responses. Values
// remain request-local; the registry seals Password before any database write.
type sourceRegistryInput struct {
	Name, URL, Username, Password   string `json:"-"`
	HasPassword, Enabled, AllowHTTP bool   `json:"-"`
}

var errSourceRegistryInput = errors.New("invalid source registry input")
var errSourceRegistryURL = errors.New("invalid source registry URL")
var errSourceRegistryURLUnsupported = errors.New("source registry URL requires unsupported transport spelling")

// Match the real SourceInput/SourceUpdate models before route-level trimming,
// HTTP consent, duplicate detection and seal's separate password length check.
// Neither errors nor JSON marshaling expose the submitted credentials.
func parseSourceRegistryInput(raw []byte, update bool) (sourceRegistryInput, error) {
	input := sourceRegistryInput{}
	var fields map[string]any
	if !documentJSONUnicode(raw) || tracksDecode(raw, &fields) != nil || fields == nil {
		return input, errSourceRegistryInput
	}
	text := func(key string, maximum int) (string, bool) {
		value, ok := fields[key].(string)
		return value, ok && utf8.RuneCountInString(value) >= 1 && utf8.RuneCountInString(value) <= maximum
	}
	var ok bool
	if input.Name, ok = text("name", 200); !ok {
		return sourceRegistryInput{}, errSourceRegistryInput
	}
	if update {
		flag, exists := fields["enabled"]
		var err error
		if !exists {
			return sourceRegistryInput{}, errSourceRegistryInput
		}
		if input.Enabled, err = tracksBool(flag); err != nil {
			return sourceRegistryInput{}, errSourceRegistryInput
		}
	} else {
		if input.URL, ok = text("url", 2000); !ok {
			return sourceRegistryInput{}, errSourceRegistryInput
		}
		if input.Username, ok = text("username", 200); !ok {
			return sourceRegistryInput{}, errSourceRegistryInput
		}
		if flag, exists := fields["allow_http"]; exists {
			var err error
			if input.AllowHTTP, err = tracksBool(flag); err != nil {
				return sourceRegistryInput{}, errSourceRegistryInput
			}
		}
	}
	password, exists := fields["password"]
	if !update || exists && password != nil {
		if input.Password, ok = password.(string); !exists || !ok {
			return sourceRegistryInput{}, errSourceRegistryInput
		}
		input.HasPassword = true
	}
	for key := range fields {
		if key == "name" || key == "password" || update && key == "enabled" ||
			!update && (key == "url" || key == "username" || key == "allow_http") {
			continue
		}
		return sourceRegistryInput{}, errSourceRegistryInput
	}
	return input, nil
}

func sourceRegistryPasswordValid(value string) bool {
	count := utf8.RuneCountInString(value)
	return utf8.ValidString(value) && count >= 1 && count <= 4096
}

// Normalize like source_url without net/url's percent decoding or path rewrite.
// The existing remote media helper is the final transport compatibility gate:
// Python-valid URLs it cannot represent receive a distinct hold error.
func sourceRegistryURL(value string) (string, error) {
	if !utf8.ValidString(value) || strings.ContainsRune(value, '\\') {
		return "", errSourceRegistryURL
	}
	for _, char := range value {
		if char < 32 {
			return "", errSourceRegistryURL
		}
	}
	value = documentStrip(value)
	scheme, rest, found := strings.Cut(value, "://")
	scheme = strings.ToLower(scheme)
	if !found || scheme != "http" && scheme != "https" {
		return "", errSourceRegistryURL
	}
	// Empty query/fragment markers are accepted; nonempty values are forbidden.
	if index := strings.IndexByte(rest, '#'); index >= 0 {
		if index != len(rest)-1 {
			return "", errSourceRegistryURL
		}
		rest = rest[:index]
	}
	if index := strings.IndexByte(rest, '?'); index >= 0 {
		if index != len(rest)-1 {
			return "", errSourceRegistryURL
		}
		rest = rest[:index]
	}
	authority, path := rest, ""
	if index := strings.IndexByte(rest, '/'); index >= 0 {
		authority, path = rest[:index], rest[index:]
	}
	if authority == "" || strings.ContainsRune(authority, '@') {
		return "", errSourceRegistryURL
	}
	// urllib rejects compatibility characters which normalize to URL separators.
	check := strings.NewReplacer(":", "", "#", "", "?", "").Replace(authority)
	if strings.ContainsAny(norm.NFKC.String(check), "/?#@:") {
		return "", errSourceRegistryURL
	}
	host, portText := authority, ""
	if strings.ContainsAny(authority, "[]") {
		if !strings.HasPrefix(authority, "[") {
			return "", errSourceRegistryURL
		}
		end := strings.IndexByte(authority, ']')
		if end < 0 {
			return "", errSourceRegistryURL
		}
		host = authority[1:end]
		suffix := authority[end+1:]
		if suffix != "" {
			if !strings.HasPrefix(suffix, ":") {
				return "", errSourceRegistryURL
			}
			portText = suffix[1:]
		}
		if strings.HasPrefix(host, "v") {
			version, address, found := strings.Cut(host[1:], ".")
			if !found || version == "" || address == "" {
				return "", errSourceRegistryURL
			}
			for _, char := range version {
				if !(char >= '0' && char <= '9' || char >= 'a' && char <= 'f' || char >= 'A' && char <= 'F') {
					return "", errSourceRegistryURL
				}
			}
		} else {
			address := host
			if base, zone, found := strings.Cut(host, "%"); found {
				if zone == "" || strings.ContainsRune(zone, '%') {
					return "", errSourceRegistryURL
				}
				address = base
			}
			if !strings.ContainsRune(address, ':') || net.ParseIP(address) == nil {
				return "", errSourceRegistryURL
			}
		}
	} else if name, port, found := strings.Cut(authority, ":"); found {
		host, portText = name, port
	}
	if host == "" {
		return "", errSourceRegistryURL
	}
	host = cases.Lower(language.Und).String(host)
	if strings.ContainsRune(host, ':') {
		host = "[" + host + "]"
	}
	if portText != "" {
		// Parse digit by digit: Python accepts arbitrarily many leading zeroes.
		port := 0
		for _, char := range portText {
			if char < '0' || char > '9' {
				return "", errSourceRegistryURL
			}
			port = port*10 + int(char-'0')
			if port > 65535 {
				return "", errSourceRegistryURL
			}
		}
		if port != 0 && !(scheme == "http" && port == 80) && !(scheme == "https" && port == 443) {
			host += ":" + strconv.Itoa(port)
		}
	}
	result := scheme + "://" + host + strings.TrimRight(path, "/")
	if normalized, err := remoteSourceURL(result); err != nil || normalized != result {
		return "", errSourceRegistryURLUnsupported
	}
	return result, nil
}
