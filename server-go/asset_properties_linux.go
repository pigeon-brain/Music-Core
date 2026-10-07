//go:build linux

package main

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"unicode/utf8"
)

// Informational CIFS mapping only: no connection, credentials or guessed root.
// The longest containing mount wins, matching core.artwork_actions.windows_root.
func propertyWindowsRootSnapshot(root, snapshot string) (string, error) {
	if !utf8.ValidString(snapshot) || len(snapshot) > 1<<20 {
		return "", errors.New("invalid mount snapshot")
	}
	parts := originalPosixParts(root)
	depth := -1
	best := ""
	for _, line := range strings.Split(snapshot, "\n") {
		if line == "" {
			continue
		}
		left, right, ok := strings.Cut(line, " - ")
		fields, source := strings.Fields(left), strings.Fields(right)
		if !ok || len(fields) < 5 || len(source) < 2 {
			return "", errors.New("invalid mount snapshot")
		}
		if source[0] != "cifs" || !strings.HasPrefix(source[1], "//") {
			continue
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
		relative := "."
		if len(parts) > len(prefix) {
			relative = strings.Join(parts[len(prefix):], "/")
		}
		value := strings.TrimRight(originalMountUnescape(source[1]), "/") + "/" + relative
		if len(prefix) > depth || len(prefix) == depth && value > best {
			depth, best = len(prefix), value
		}
	}
	return strings.ReplaceAll(strings.TrimRight(best, "/."), "/", "\\"), nil
}

func propertyWindowsRoot(ctx context.Context, root string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	file, err := os.Open("/proc/self/mountinfo")
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer file.Close()
	snapshot, err := io.ReadAll(io.LimitReader(file, (1<<20)+1))
	if err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return propertyWindowsRootSnapshot(root, string(snapshot))
}
