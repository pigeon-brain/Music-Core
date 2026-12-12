//go:build linux

package main

import (
	"context"
	"errors"
	"io"
	"os"
	"slices"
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
		sourceParts := originalPosixParts(originalMountUnescape(source[1]))
		mountRoot := originalPosixParts(originalMountUnescape(fields[3]))
		if len(sourceParts) < 3 || sourceParts[0] != "//" || len(mountRoot) == 0 || mountRoot[0] != "/" {
			continue
		}
		// mountinfo describes a bind mount's root within the share. A source
		// may already include that prefix when mounted via a UNC subdirectory.
		sharePath, bindPath := sourceParts[3:], mountRoot[1:]
		if len(bindPath) >= len(sharePath) && slices.Equal(bindPath[:len(sharePath)], sharePath) {
			sharePath = bindPath
		} else {
			sharePath = append(sharePath, bindPath...)
		}
		value := "//" + strings.Join(append(append(sourceParts[1:3:3], sharePath...), parts[len(prefix):]...), "/")
		if len(prefix) > depth || len(prefix) == depth && value > best {
			depth, best = len(prefix), value
		}
	}
	return strings.ReplaceAll(best, "/", "\\"), nil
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
