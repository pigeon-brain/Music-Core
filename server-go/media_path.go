package main

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"math/big"
	"os"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	errOriginalChanged     = errors.New("original file changed")
	errOriginalUnavailable = errors.New("original file unavailable")
	// The pilot delegates these platforms to Python until scanner identities
	// and handle-based, no-symlink traversal have been verified there.
	errOriginalUnsupported = fmt.Errorf("%w: native original access requires Linux", errOriginalUnavailable)
)

func originalPathParts(relative string) ([]string, error) {
	// Scanner stores canonical slash-separated relative paths. In particular,
	// reject .. before any cleaning could hide it.
	if relative == "." || !fs.ValidPath(relative) || strings.ContainsRune(relative, 0) {
		return nil, errOriginalUnavailable
	}
	return strings.Split(relative, "/"), nil
}

func checkOriginalFile(file *os.File, size, mtimeNS string) error {
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return errOriginalUnavailable
	}
	// UnixNano overflows for dates outside 1678..2262; Python's st_mtime_ns
	// has no such limit. Keep the stored decimal comparison exact.
	ns := big.NewInt(info.ModTime().Unix())
	ns.Mul(ns, big.NewInt(1_000_000_000))
	ns.Add(ns, big.NewInt(int64(info.ModTime().Nanosecond())))
	if strconv.FormatInt(info.Size(), 10) != size || ns.String() != mtimeNS {
		return errOriginalChanged
	}
	return nil
}

type originalMount struct {
	depth                    int
	root, filesystem, source string
}

func (m originalMount) greater(other originalMount) bool {
	if m.depth != other.depth {
		return m.depth > other.depth
	}
	if m.root != other.root {
		return m.root > other.root
	}
	if m.filesystem != other.filesystem {
		return m.filesystem > other.filesystem
	}
	return m.source > other.source
}

// originalRootIdentity matches core/scanner.py, including Python tuple max and
// repr rules. mountinfo's root field is deliberately NOT unescaped: Python
// stores fields[3] verbatim, but unescapes the mountpoint and source.
func originalRootIdentity(root, snapshot string, dev, ino uint64) (string, error) {
	identity, _, err := originalRootMountIdentity(root, snapshot, dev, ino)
	return identity, err
}

func originalRootMountIdentity(root, snapshot string, dev, ino uint64) (string, string, error) {
	if !utf8.ValidString(snapshot) {
		return "", "", errOriginalUnavailable
	}
	parts := originalPosixParts(root)
	var best originalMount
	found := false
	for line := range strings.SplitSeq(snapshot, "\n") {
		if line == "" {
			continue
		}
		left, right, ok := strings.Cut(line, " - ")
		var fields [6]string
		var source [3]string
		if !ok || !originalMountFields(left, fields[:]) || !originalMountFields(right, source[:]) {
			return "", "", errOriginalUnavailable
		}
		prefix := originalPosixParts(originalMountUnescape(fields[4]))
		if len(prefix) > len(parts) {
			continue
		}
		matches := true
		for i := range prefix {
			if prefix[i] != parts[i] {
				matches = false
				break
			}
		}
		if !matches {
			continue
		}
		candidate := originalMount{len(prefix), fields[3], source[0], originalMountUnescape(source[1])}
		if !found || candidate.greater(best) {
			best, found = candidate, true
		}
	}
	if !found {
		return fmt.Sprintf("%d:%d", dev, ino), "", nil
	}
	value := fmt.Sprintf("(%d, %s, %s, %s):%d", best.depth,
		originalPythonRepr(best.root), originalPythonRepr(best.filesystem), originalPythonRepr(best.source), ino)
	return fmt.Sprintf("%x", sha256.Sum256([]byte(value))), best.filesystem, nil
}

// Only the required mountinfo fields are needed. Leave optional fields in the
// snapshot and avoid allocating a slice for each entry on every root check.
func originalMountFields(line string, fields []string) bool {
	i := 0
	for field := range strings.FieldsSeq(line) {
		fields[i] = field
		i++
		if i == len(fields) {
			return true
		}
	}
	return false
}

func originalPosixParts(value string) []string {
	var parts []string
	if strings.HasPrefix(value, "/") {
		anchor := "/"
		if strings.HasPrefix(value, "//") && !strings.HasPrefix(value, "///") {
			anchor = "//"
		}
		parts = append(parts, anchor)
	}
	for part := range strings.SplitSeq(value, "/") {
		if part != "" && part != "." {
			parts = append(parts, part)
		}
	}
	return parts
}

func originalMountUnescape(value string) string {
	if !strings.ContainsRune(value, '\\') {
		return value
	}
	var out strings.Builder
	for i := 0; i < len(value); i++ {
		if value[i] == '\\' && i+3 < len(value) {
			triplet := value[i+1 : i+4]
			if triplet[0] >= '0' && triplet[0] <= '7' && triplet[1] >= '0' && triplet[1] <= '7' && triplet[2] >= '0' && triplet[2] <= '7' {
				v, _ := strconv.ParseUint(triplet, 8, 9)
				out.WriteRune(rune(v))
				i += 3
				continue
			}
		}
		out.WriteByte(value[i])
	}
	return out.String()
}

func originalPythonRepr(value string) string {
	quote := byte('\'')
	if strings.ContainsRune(value, '\'') && !strings.ContainsRune(value, '"') {
		quote = '"'
	}
	var out strings.Builder
	out.WriteByte(quote)
	for _, r := range value {
		switch {
		case r == '\\' || r == rune(quote):
			out.WriteByte('\\')
			out.WriteRune(r)
		case r == '\t':
			out.WriteString(`\t`)
		case r == '\n':
			out.WriteString(`\n`)
		case r == '\r':
			out.WriteString(`\r`)
		case r == ' ' || unicode.IsLetter(r) || unicode.IsMark(r) || unicode.IsNumber(r) || unicode.IsPunct(r) || unicode.IsSymbol(r):
			out.WriteRune(r)
		case r <= 0xff:
			fmt.Fprintf(&out, `\x%02x`, r)
		case r <= 0xffff:
			fmt.Fprintf(&out, `\u%04x`, r)
		default:
			fmt.Fprintf(&out, `\U%08x`, r)
		}
	}
	out.WriteByte(quote)
	return out.String()
}
