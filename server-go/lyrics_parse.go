package main

import (
	"encoding/json"
	"errors"
	"math"
	"math/big"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

const lyricsMaxText = 256 * 1024

var lyricsStamp = regexp.MustCompile(`\[([\p{Nd}]{1,3}):([\p{Nd}]{2})(?:[.:]([\p{Nd}]{1,3}))?\]`)
var lyricsOffset = regexp.MustCompile(`(?i)\[offset:([+-]?[\p{Nd}]+)\]`)
var lyricsMetadata = regexp.MustCompile(`(?i)^\[(?:ar|al|ti|by|offset|re|ve|length):.*\]$`)

func emptyLyricsDocument() map[string]any {
	return map[string]any{"source": nil, "synced": false, "lines": []any{}, "text": ""}
}

// Python string limits count Unicode code points, including supplementary ones.
func lyricsBound(text string, limit int) string {
	if limit <= 0 {
		return ""
	}
	count := 0
	for index := range text {
		if count == limit {
			return text[:index]
		}
		count++
	}
	return text
}

func lyricsLength(text string) int {
	count := 0
	for range text {
		count++
	}
	return count
}

func lyricsDigits(text string) string {
	return strings.Map(func(r rune) rune {
		for _, row := range unicode.Digit.R16 {
			if r >= rune(row.Lo) && r <= rune(row.Hi) && (r-rune(row.Lo))%rune(row.Stride) == 0 {
				return '0' + (r-rune(row.Lo))/rune(row.Stride)%10
			}
		}
		for _, row := range unicode.Digit.R32 {
			if r >= rune(row.Lo) && r <= rune(row.Hi) && (r-rune(row.Lo))%rune(row.Stride) == 0 {
				return '0' + (r-rune(row.Lo))/rune(row.Stride)%10
			}
		}
		return r
	}, text)
}

func lyricsSplitLines(text string) []string {
	lines := []string{}
	start, skipLF := 0, false
	for index, r := range text {
		if skipLF && r == '\n' {
			start = index + 1
			skipLF = false
			continue
		}
		skipLF = false
		if r == '\n' || r == '\r' || r == '\v' || r == '\f' || r >= 0x1c && r <= 0x1e || r == 0x85 || r == 0x2028 || r == 0x2029 {
			lines = append(lines, text[start:index])
			start = index + len(string(r))
			skipLF = r == '\r'
		}
	}
	if start < len(text) {
		lines = append(lines, text[start:])
	}
	return lines
}

func lyricsTime(value float64) (json.Number, error) {
	if math.IsInf(value, 0) || math.IsNaN(value) {
		return "", errors.New("lyrics time overflow")
	}
	// Python max(0, value) returns its integer first argument at equality too.
	if value <= 0 {
		return json.Number("0"), nil
	}
	raw := strconv.FormatFloat(value, 'g', -1, 64)
	if !strings.ContainsAny(raw, ".eE") {
		raw += ".0"
	}
	canonical, err := pythonCompactJSON(json.Number(raw))
	if err != nil {
		return "", err
	}
	return json.Number(canonical), nil
}

type lyricsTimedLine struct {
	time  float64
	value map[string]any
}

func lyricsSorted(lines []lyricsTimedLine) []any {
	sort.SliceStable(lines, func(i, j int) bool { return lines[i].time < lines[j].time })
	result := make([]any, len(lines))
	for i, line := range lines {
		result[i] = line.value
	}
	return result
}

// parseLyrics mirrors core/lyrics.py parse; file and encoding selection belongs
// to the authorized reader. Plain text survives only if no valid timed rows exist.
func parseLyrics(text string, source any) (map[string]any, error) {
	text = strings.ReplaceAll(lyricsBound(text, lyricsMaxText), "\x00", "")
	offset := 0.0
	if offsets := lyricsOffset.FindAllStringSubmatch(text, -1); len(offsets) > 0 {
		raw := lyricsDigits(offsets[len(offsets)-1][1])
		if len(strings.TrimLeft(raw, "+-")) > 4300 {
			return nil, errors.New("lyrics offset integer exceeds Python digit limit")
		}
		number, ok := new(big.Int).SetString(raw, 10)
		if !ok {
			return nil, errors.New("invalid lyrics offset")
		}
		offset, _ = new(big.Rat).SetFrac(number, big.NewInt(1000)).Float64()
		if math.IsInf(offset, 0) {
			return nil, errors.New("lyrics offset overflow")
		}
	}
	lines := []lyricsTimedLine{}
	plain := []string{}
	remaining := lyricsMaxText
	for _, line := range lyricsSplitLines(text) {
		stamps := lyricsStamp.FindAllStringSubmatch(line, -1)
		content := documentStrip(lyricsStamp.ReplaceAllString(line, ""))
		// Python IGNORECASE also matches the dotted/dotless I in ASCII labels.
		metadata := strings.NewReplacer("İ", "i", "ı", "i").Replace(content)
		if lyricsMetadata.MatchString(metadata) {
			continue
		}
		if len(stamps) > 0 {
			for _, stamp := range stamps {
				if len(lines) >= 5000 || remaining <= 0 {
					break
				}
				seconds, _ := strconv.Atoi(lyricsDigits(stamp[2]))
				if seconds >= 60 {
					continue
				}
				minutes, _ := strconv.Atoi(lyricsDigits(stamp[1]))
				fraction := stamp[3]
				if fraction == "" {
					fraction = "0"
				}
				part, _ := strconv.ParseFloat("0."+lyricsDigits(fraction), 64)
				at := float64(minutes*60+seconds) + part + offset
				timeValue, err := lyricsTime(at)
				if err != nil {
					return nil, err
				}
				bounded := lyricsBound(content, remaining)
				lines = append(lines, lyricsTimedLine{math.Max(0, at), map[string]any{"time": timeValue, "text": bounded}})
				remaining -= lyricsLength(bounded) + 1
			}
		} else if content != "" {
			plain = append(plain, content)
		}
	}
	resultLines := lyricsSorted(lines)
	if len(lines) > 0 {
		plain = []string{}
		for _, value := range resultLines {
			plain = append(plain, value.(map[string]any)["text"].(string))
		}
	}
	return map[string]any{"source": source, "synced": len(lines) > 0, "lines": resultLines, "text": strings.Join(plain, "\n")}, nil
}

func lyricsInteger(value any) (*big.Int, bool) {
	switch v := value.(type) {
	case json.Number:
		if strings.ContainsAny(string(v), ".eE") {
			return nil, false
		}
		return new(big.Int).SetString(string(v), 10)
	case int:
		return big.NewInt(int64(v)), true
	case int64:
		return big.NewInt(v), true
	case *big.Int:
		if v != nil {
			return new(big.Int).Set(v), true
		}
	}
	return nil, false
}

// normalizeRemoteLyrics consumes an already decoded provider response. Boolean
// and floating-point offsets/starts never satisfy Python's exact int check.
func normalizeRemoteLyrics(response map[string]any) (map[string]any, error) {
	if response == nil {
		return nil, errors.New("malformed provider lyrics response")
	}
	value, exists := response["lyricsList"]
	if !exists {
		return emptyLyricsDocument(), nil
	}
	list, ok := value.(map[string]any)
	if !ok {
		return nil, errors.New("malformed provider lyricsList")
	}
	rows, ok := list["structuredLyrics"].([]any)
	if !ok {
		return emptyLyricsDocument(), nil
	}
	for _, value := range rows {
		row, ok := value.(map[string]any)
		if !ok {
			continue
		}
		input, ok := row["line"].([]any)
		if !ok {
			continue
		}
		synced, _ := row["synced"].(bool)
		offset, ok := lyricsInteger(row["offset"])
		if !ok {
			offset = new(big.Int)
		}
		lines, texts, length := []lyricsTimedLine{}, []string{}, 0
		for _, value := range input[:min(5000, len(input))] {
			line, ok := value.(map[string]any)
			if !ok {
				continue
			}
			text, ok := line["value"].(string)
			if !ok {
				continue
			}
			bounded := lyricsBound(text, min(8192, lyricsMaxText-length))
			length += lyricsLength(bounded) + 1
			texts = append(texts, bounded)
			start, integer := lyricsInteger(line["start"])
			if synced && integer && start.Sign() >= 0 {
				at, _ := new(big.Rat).SetFrac(new(big.Int).Add(start, offset), big.NewInt(1000)).Float64()
				timeValue, err := lyricsTime(at)
				if err != nil {
					return nil, err
				}
				lines = append(lines, lyricsTimedLine{math.Max(0, at), map[string]any{"time": timeValue, "text": bounded}})
			}
			if length >= lyricsMaxText {
				break
			}
		}
		if len(texts) > 0 {
			return map[string]any{"source": "opensubsonic", "synced": len(lines) > 0, "lines": lyricsSorted(lines), "text": strings.Join(texts, "\n")}, nil
		}
	}
	return emptyLyricsDocument(), nil
}
