package main

import (
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"math"
	"math/big"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

type originalRange struct{ start, end int64 }

func originalInteger(value string) (int64, error) {
	// Python int accepts underscores between digits and arbitrary precision.
	// Saturating beyond int64 retains the bounds outcome without overflow.
	for i, ch := range value {
		if ch == '_' && i > 0 && i+1 < len(value) && value[i-1] >= '0' && value[i-1] <= '9' && value[i+1] >= '0' && value[i+1] <= '9' {
			continue
		}
		if i == 0 && (ch == '+' || ch == '-') {
			continue
		}
		if ch < '0' || ch > '9' {
			return 0, fmt.Errorf("invalid integer")
		}
	}
	n, ok := new(big.Int).SetString(strings.ReplaceAll(value, "_", ""), 10)
	if !ok {
		return 0, fmt.Errorf("invalid integer")
	}
	if n.IsInt64() {
		return n.Int64(), nil
	}
	if n.Sign() > 0 {
		return 1<<63 - 1, nil
	}
	return -1 << 63, nil
}

// Retain the existing FileResponse range contract before using Go's streaming
// writer: malformed requests are 400, any unsatisfiable part is 416, overlapping
// parts merge, and more than 100 requested parts fall back to the whole file.
func originalRanges(header string, size int64) (string, int, string) {
	units, parts, ok := strings.Cut(header, "=")
	if !ok {
		return "", 400, "Malformed range header."
	}
	if strings.ToLower(strings.TrimSpace(units)) != "bytes" {
		return "", 400, "Only support bytes range"
	}
	if strings.Count(parts, ",") >= 100 {
		return "", 0, ""
	}
	ranges := []originalRange{}
	for _, part := range strings.Split(parts, ",") {
		part = strings.TrimSpace(part)
		if part == "" || part == "-" {
			continue
		}
		left, right, ok := strings.Cut(part, "-")
		if !ok {
			continue
		}
		left, right = strings.TrimSpace(left), strings.TrimSpace(right)
		var start, end int64
		var err error
		if left != "" {
			start, err = originalInteger(left)
		} else {
			var suffix int64
			suffix, err = originalInteger(right)
			if suffix >= 0 {
				start = max(size-suffix, 0)
			} else {
				start = 1<<63 - 1
			}
		}
		if err != nil {
			continue
		}
		end = size
		if left != "" && right != "" {
			last, err := originalInteger(right)
			if err != nil {
				continue
			}
			if last < size {
				end = last + 1
			}
		}
		ranges = append(ranges, originalRange{start, end})
	}
	if len(ranges) == 0 {
		return "", 400, "Range header: range must be requested"
	}
	for _, r := range ranges {
		if r.start < 0 || r.start >= size {
			return "", 416, ""
		}
	}
	for _, r := range ranges {
		if r.start >= r.end {
			return "", 400, "Range header: start must be less than end"
		}
	}
	sort.Slice(ranges, func(i, j int) bool { return ranges[i].start < ranges[j].start })
	merged := ranges[:0]
	for _, r := range ranges {
		if len(merged) > 0 && r.start <= merged[len(merged)-1].end {
			merged[len(merged)-1].end = max(merged[len(merged)-1].end, r.end)
		} else {
			merged = append(merged, r)
		}
	}
	var normalized strings.Builder
	normalized.WriteString("bytes=")
	for i, r := range merged {
		if i > 0 {
			normalized.WriteByte(',')
		}
		fmt.Fprintf(&normalized, "%d-%d", r.start, r.end-1)
	}
	return normalized.String(), 0, ""
}

func originalETag(info os.FileInfo) string {
	t := info.ModTime()
	seconds := float64(t.Unix()) + float64(t.Nanosecond())*1e-9
	stamp := strconv.FormatFloat(seconds, 'g', -1, 64)
	// Python's float repr retains .0 for integral timestamps and uses ordinary
	// decimal notation for these filesystem epoch seconds.
	if math.Abs(seconds) >= 1e-4 && math.Abs(seconds) < 1e16 || seconds == 0 {
		stamp = strconv.FormatFloat(seconds, 'f', -1, 64)
		if !strings.Contains(stamp, ".") {
			stamp += ".0"
		}
	}
	digest := md5.Sum([]byte(stamp + "-" + strconv.FormatInt(info.Size(), 10)))
	return `"` + hex.EncodeToString(digest[:]) + `"`
}

func serveOriginal(w http.ResponseWriter, r *http.Request, file *os.File) {
	serveOriginalETag(w, r, file, "")
}

func serveOriginalETag(w http.ResponseWriter, r *http.Request, file *os.File, etag string) {
	info, err := file.Stat()
	if err != nil {
		detail(w, 409, "원본 파일에 접근할 수 없습니다.")
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	if etag == "" {
		etag = originalETag(info)
	}
	w.Header().Set("ETag", etag)
	lastModified := info.ModTime().UTC().Format(http.TimeFormat)
	w.Header().Set("Last-Modified", lastModified)
	// Python's media MIME defaults, independent of the host's /etc/mime.types.
	types := map[string]string{".flac": "audio/flac", ".mp3": "audio/mpeg", ".wav": "audio/x-wav", ".m4a": "audio/mp4", ".mp4": "video/mp4", ".ogg": "audio/ogg", ".opus": "audio/ogg", ".aif": "audio/x-aiff", ".aiff": "audio/x-aiff"}
	contentType := types[strings.ToLower(filepath.Ext(file.Name()))]
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	w.Header().Set("Content-Type", contentType)
	request := r.Clone(r.Context())
	request.Header = r.Header.Clone()
	// The legacy FileResponse does not serve 304/precondition responses. Preserve
	// that behavior; If-Range alone decides whether to send partial content.
	for _, name := range []string{"If-Match", "If-None-Match", "If-Modified-Since", "If-Unmodified-Since"} {
		request.Header.Del(name)
	}
	ifRange := request.Header.Get("If-Range")
	_, hasIfRange := request.Header["If-Range"]
	request.Header.Del("If-Range")
	rangeHeader := request.Header.Get("Range")
	_, hasRange := request.Header["Range"]
	if hasRange && (!hasIfRange || ifRange == lastModified || ifRange == w.Header().Get("ETag")) {
		normalized, status, message := originalRanges(rangeHeader, info.Size())
		if status != 0 {
			// Starlette returns a separate PlainTextResponse for invalid ranges,
			// without the successful file response's validators/cache headers.
			for _, name := range []string{"Cache-Control", "Referrer-Policy", "ETag", "Last-Modified", "X-Content-SHA256", "X-Content-Type-Options"} {
				w.Header().Del(name)
			}
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			if status == 416 {
				w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", info.Size()))
			}
			w.Header().Set("Content-Length", strconv.Itoa(len(message)))
			w.WriteHeader(status)
			if r.Method != "HEAD" {
				_, _ = w.Write([]byte(message))
			}
			return
		}
		request.Header.Set("Range", normalized)
		if normalized == "" {
			request.Header.Del("Range")
		}
	} else {
		request.Header.Del("Range")
	}
	// Read from the already checked descriptor, not a second pathname lookup.
	// ServeContent streams with bounded buffers and stops after a write failure.
	http.ServeContent(w, request, file.Name(), time.Time{}, file)
}
