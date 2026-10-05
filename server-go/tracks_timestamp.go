package main

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

var tracksISOWeek = regexp.MustCompile(`^(\d{4})(?:-W(\d{2})(?:-([1-7]))?|W(\d{2})([1-7])?)(.*)$`)
var tracksISOTime = regexp.MustCompile(`^(\d{2})(?:(:?)(\d{2})(?:(:?)(\d{2}))?)?(?:[.,](\d+))?$`)

// imported_state.timestamp accepts Python's ISO calendar/week dates, basic or
// extended times, naive UTC dates and offsets. Invalid timestamps become null;
// output retains Python's six-place microseconds and explicit +00:00 suffix.
func tracksTimestamp(value any) any {
	if !tracksTruth(value) {
		return nil
	}
	var text string
	switch value := value.(type) {
	case string:
		text = value
	case json.Number:
		text = string(value)
	default:
		return nil
	}
	text = strings.ReplaceAll(text, "Z", "+00:00")
	var date time.Time
	var remaining string
	var found bool
	for _, layout := range []string{"2006-01-02", "20060102"} {
		if len(text) >= len(layout) {
			parsed, err := time.Parse(layout, text[:len(layout)])
			if err == nil && parsed.Year() > 0 {
				date, remaining, found = parsed, text[len(layout):], true
				break
			}
		}
	}
	if !found {
		parts := tracksISOWeek.FindStringSubmatch(text)
		if parts == nil {
			return nil
		}
		year, _ := strconv.Atoi(parts[1])
		week, dayText := parts[2], parts[3]
		if week == "" {
			week, dayText = parts[4], parts[5]
		}
		n, _ := strconv.Atoi(week)
		day := 1
		if dayText != "" {
			day, _ = strconv.Atoi(dayText)
		}
		jan4 := time.Date(year, 1, 4, 0, 0, 0, 0, time.UTC)
		date = jan4.AddDate(0, 0, -((int(jan4.Weekday())+6)%7)+(n-1)*7+day-1)
		actualYear, actualWeek := date.ISOWeek()
		if year < 1 || actualYear != year || actualWeek != n {
			return nil
		}
		remaining = parts[6]
	}
	if remaining != "" {
		_, separatorBytes := utf8.DecodeRuneInString(remaining)
		remaining = remaining[separatorBytes:]
		if remaining == "" {
			return nil
		}
		timeText, zoneText, sign := remaining, "", 1
		if at := strings.IndexAny(remaining, "+-"); at >= 0 {
			timeText, zoneText = remaining[:at], remaining[at+1:]
			if remaining[at] == '-' {
				sign = -1
			}
			if zoneText == "" {
				return nil
			}
		}
		clock, valid := tracksTimeParts(timeText, false)
		if !valid {
			return nil
		}
		date = date.Add(clock)
		if zoneText != "" {
			zone, valid := tracksTimeParts(zoneText, true)
			if !valid || zone >= 24*time.Hour {
				return nil
			}
			date = date.Add(-time.Duration(sign) * zone)
		}
	}
	if date.Year() < 1 || date.Year() > 9999 {
		return nil
	}
	if date.Nanosecond() == 0 {
		return date.Format("2006-01-02T15:04:05+00:00")
	}
	return date.Format("2006-01-02T15:04:05.000000+00:00")
}

func tracksTimeParts(text string, offset bool) (time.Duration, bool) {
	parts := tracksISOTime.FindStringSubmatch(text)
	if parts == nil || (parts[5] != "" && parts[2] != parts[4]) {
		return 0, false
	}
	hour, _ := strconv.Atoi(parts[1])
	minute, _ := strconv.Atoi(parts[3])
	second, _ := strconv.Atoi(parts[5])
	if hour > 23 || (!offset && (minute > 59 || second > 59)) {
		return 0, false
	}
	microseconds := 0
	if parts[6] != "" {
		fraction := (parts[6] + "000000")[:6]
		microseconds, _ = strconv.Atoi(fraction)
	}
	return time.Duration(hour)*time.Hour + time.Duration(minute)*time.Minute + time.Duration(second)*time.Second + time.Duration(microseconds)*time.Microsecond, true
}
