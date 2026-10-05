package main

import (
	"encoding/json"
	"errors"
	"math"
	"math/big"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

var errDiscoveryRuleRepresentation = errors.New("unsupported discovery rule value representation")

// evaluateDiscoveryRule evaluates hydrated raw metadata, not catalog indexes.
// Rules have already passed tracksParseRule. nil rules impose no filter; nil
// results are Python UNKNOWN. Decode metadata with UseNumber to retain Python's
// integer/float distinction. now supplies the evaluation time at microsecond
// precision, matching datetime; the function never reads the wall clock.
func evaluateDiscoveryRule(rule *tracksRule, values map[string]any, now time.Time) (*bool, error) {
	result := func(value bool) (*bool, error) { return &value, nil }
	if rule == nil {
		return result(true)
	}
	if rule.Kind != "condition" {
		unknown, yes, no := false, false, false
		for _, child := range rule.Children {
			value, err := evaluateDiscoveryRule(child, values, now)
			if err != nil {
				return nil, err
			}
			if value == nil {
				unknown = true
			} else if *value {
				yes = true
			} else {
				no = true
			}
		}
		// Python builds the complete results list before reducing a group.
		// In particular, a decisive child does not suppress a later error.
		switch rule.Kind {
		case "not":
			if unknown {
				return nil, nil
			}
			return result(no)
		case "all":
			if no {
				return result(false)
			}
		case "any":
			if yes {
				return result(true)
			}
		default:
			return nil, errDiscoveryRuleRepresentation
		}
		if unknown {
			return nil, nil
		}
		return result(rule.Kind == "all")
	}
	raw := values[rule.Field]
	absent := raw == nil
	options := []any{raw}
	switch value := raw.(type) {
	case string:
		absent = value == ""
	case []any:
		absent, options = len(value) == 0, value
	case []string:
		absent, options = len(value) == 0, make([]any, len(value))
		for i, text := range value {
			options[i] = text
		}
	}
	if rule.Op == "exists" {
		return result(!absent)
	}
	if rule.Op == "missing" {
		return result(absent)
	}
	if absent {
		return nil, nil
	}
	if rule.Op == "older_than_days" || rule.Op == "newer_than_days" {
		text, err := discoveryRuleString(raw, false)
		if err != nil {
			return nil, err
		}
		stamp, err := discoveryRuleDate(text)
		if err != nil {
			return nil, err
		}
		if now.Year() < 1 || now.Year() > 9999 {
			return nil, errDiscoveryRuleRepresentation
		}
		// time.Duration overflows for dates more than 292 years apart. Python
		// timedelta.total_seconds performs one correctly rounded integer division.
		micros := (now.Unix()-stamp.Unix())*1_000_000 + int64(now.Nanosecond()/1000-stamp.Nanosecond()/1000)
		seconds, _ := new(big.Rat).SetFrac64(micros, 1_000_000).Float64()
		age := seconds / 86400
		op := "lt"
		if rule.Op == "older_than_days" {
			op = "gt"
		}
		matched, err := discoveryRuleCompare(age, rule.Value, op)
		if err != nil {
			return nil, err
		}
		return result(matched)
	}
	matched := false
	for _, value := range options {
		var err error
		matched, err = discoveryRuleCompare(value, rule.Value, rule.Op)
		if err != nil {
			return nil, err
		}
		if matched { // Python any(compare(x) for x in options) is lazy.
			break
		}
	}
	if rule.Op == "ne" || rule.Op == "not_contains" {
		matched = !matched
	}
	return result(matched)
}

func discoveryRuleFields(rule *tracksRule) map[string]bool {
	fields := make(map[string]bool)
	var collect func(*tracksRule)
	collect = func(rule *tracksRule) {
		if rule == nil {
			return
		}
		if rule.Kind == "condition" {
			fields[rule.Field] = true
		}
		for _, child := range rule.Children {
			collect(child)
		}
	}
	collect(rule)
	return fields
}

// Rat contains the exact integer or the exact binary64 value, not its decimal
// spelling. Python compares int/float without rounding large ints into floats.
type discoveryRuleNumber struct {
	rat     *big.Rat
	special float64
}

func discoveryRuleNumeric(value any) (discoveryRuleNumber, bool, error) {
	var text string
	var floating bool
	switch value := value.(type) {
	case bool:
		text = "0"
		if value {
			text = "1"
		}
	case int:
		text = strconv.Itoa(value)
	case int64:
		text = strconv.FormatInt(value, 10)
	case uint64:
		text = strconv.FormatUint(value, 10)
	case json.Number:
		text = string(value)
		floating = strings.ContainsAny(text, ".eE")
	case float64:
		if math.IsNaN(value) || math.IsInf(value, 0) {
			return discoveryRuleNumber{special: value}, true, nil
		}
		return discoveryRuleNumber{rat: new(big.Rat).SetFloat64(value)}, true, nil
	case nil, string, []any, []string, map[string]any:
		return discoveryRuleNumber{}, false, nil
	default:
		return discoveryRuleNumber{}, false, errDiscoveryRuleRepresentation
	}
	if floating {
		number, err := strconv.ParseFloat(text, 64)
		if math.IsInf(number, 0) { // json.loads accepts exponent overflow as infinity.
			return discoveryRuleNumber{special: number}, true, nil
		}
		if err != nil {
			return discoveryRuleNumber{}, false, errDiscoveryRuleRepresentation
		}
		return discoveryRuleNumber{rat: new(big.Rat).SetFloat64(number)}, true, nil
	}
	integer, ok := new(big.Int).SetString(text, 10)
	if !ok {
		return discoveryRuleNumber{}, false, errDiscoveryRuleRepresentation
	}
	return discoveryRuleNumber{rat: new(big.Rat).SetInt(integer)}, true, nil
}

func discoveryRuleCompare(raw, expected any, op string) (bool, error) {
	if text, ok := expected.(string); ok {
		value, err := discoveryRuleString(raw, false)
		if err != nil || !utf8.ValidString(text) {
			return false, errDiscoveryRuleRepresentation
		}
		left, right := normalized(value), normalized(text)
		switch op {
		case "eq", "ne":
			return left == right, nil
		case "contains", "not_contains":
			return strings.Contains(left, right), nil
		default:
			return false, errDiscoveryRuleRepresentation
		}
	}
	left, leftNumeric, err := discoveryRuleNumeric(raw)
	if err != nil {
		return false, err
	}
	right, rightNumeric, err := discoveryRuleNumeric(expected)
	if err != nil || !rightNumeric {
		return false, errDiscoveryRuleRepresentation
	}
	if !leftNumeric {
		if op == "eq" || op == "ne" {
			return false, nil
		}
		return false, errors.New("incomparable discovery rule values")
	}
	comparison := 0
	if left.rat != nil && right.rat != nil {
		comparison = left.rat.Cmp(right.rat)
	} else {
		if math.IsNaN(left.special) || math.IsNaN(right.special) {
			return false, nil
		}
		// Validated expectations are finite, but preserve ordinary infinity
		// comparison here for raw numeric values and internal callers.
		if left.special < right.special {
			comparison = -1
		} else if left.special > right.special {
			comparison = 1
		}
	}
	switch op {
	case "eq", "ne":
		return comparison == 0, nil
	case "gt":
		return comparison > 0, nil
	case "gte":
		return comparison >= 0, nil
	case "lt":
		return comparison < 0, nil
	case "lte":
		return comparison <= 0, nil
	}
	return false, errDiscoveryRuleRepresentation
}

// Python str for scalar/list JSON metadata. A Go map no longer contains the
// insertion order used by Python repr(dict), so nonempty maps are delegated.
func discoveryRuleString(value any, repr bool) (string, error) {
	switch value := value.(type) {
	case nil:
		return "None", nil
	case string:
		if !utf8.ValidString(value) {
			return "", errDiscoveryRuleRepresentation
		}
		if repr {
			return originalPythonRepr(value), nil
		}
		return value, nil
	case bool:
		if value {
			return "True", nil
		}
		return "False", nil
	case int:
		return strconv.Itoa(value), nil
	case int64:
		return strconv.FormatInt(value, 10), nil
	case uint64:
		return strconv.FormatUint(value, 10), nil
	case float64:
		if math.IsNaN(value) {
			return "nan", nil
		}
		if math.IsInf(value, 1) {
			return "inf", nil
		}
		if math.IsInf(value, -1) {
			return "-inf", nil
		}
		return pythonCompactJSON(playbackFloatNumber(value))
	case json.Number:
		if strings.ContainsAny(string(value), ".eE") {
			number, err := strconv.ParseFloat(string(value), 64)
			if err != nil && !math.IsInf(number, 0) {
				return "", errDiscoveryRuleRepresentation
			}
			return discoveryRuleString(number, false)
		}
		return pythonCompactJSON(value)
	case []string:
		values := make([]any, len(value))
		for i, text := range value {
			values[i] = text
		}
		return discoveryRuleString(values, true)
	case []any:
		parts := make([]string, len(value))
		for i, item := range value {
			text, err := discoveryRuleString(item, true)
			if err != nil {
				return "", err
			}
			parts[i] = text
		}
		return "[" + strings.Join(parts, ", ") + "]", nil
	case map[string]any:
		if len(value) == 0 {
			return "{}", nil
		}
	}
	return "", errDiscoveryRuleRepresentation
}

// Parse the fromisoformat forms used by rules, preserving UTC instants just
// outside calendar years 1..9999 and Python's zero-second offset behavior.
// tracksTimestamp instead returns null for invalid dates or UTC overflows,
// which would silently change a rule's failure or comparison.
func discoveryRuleDate(text string) (time.Time, error) {
	invalid := func() (time.Time, error) { return time.Time{}, errors.New("invalid discovery rule date") }
	if !utf8.ValidString(text) {
		return invalid()
	}
	text = strings.ReplaceAll(text, "Z", "+00:00")
	if len(text) < 7 {
		return invalid()
	}
	end := 8
	if text[4] == '-' {
		end = 10
		if text[5] == 'W' {
			end = 8
			if len(text) > 8 && text[8] == '-' {
				end = 10
				if len(text) > 10 && text[10] >= '0' && text[10] <= '9' {
					end = 8
				}
			}
		}
	} else if text[4] == 'W' {
		end = 7
		digits := 0
		for i := 7; i < len(text) && text[i] >= '0' && text[i] <= '9'; i++ {
			digits++
		}
		if digits == 1 || digits > 1 && digits%2 == 0 {
			end = 8
		}
	}
	if len(text) < end {
		return invalid()
	}
	dateText := text[:end]
	var date time.Time
	if strings.ContainsRune(dateText, 'W') {
		parts := tracksISOWeek.FindStringSubmatch(dateText)
		if parts == nil || parts[6] != "" {
			return invalid()
		}
		year, _ := strconv.Atoi(parts[1])
		week, day := parts[2], parts[3]
		if week == "" {
			week, day = parts[4], parts[5]
		}
		weekNumber, _ := strconv.Atoi(week)
		dayNumber := 1
		if day != "" {
			dayNumber, _ = strconv.Atoi(day)
		}
		jan4 := time.Date(year, 1, 4, 0, 0, 0, 0, time.UTC)
		date = jan4.AddDate(0, 0, -(int(jan4.Weekday())+6)%7+(weekNumber-1)*7+dayNumber-1)
		isoYear, isoWeek := date.ISOWeek()
		if isoYear != year || isoWeek != weekNumber {
			return invalid()
		}
	} else {
		layout := "20060102"
		if end == 10 {
			layout = "2006-01-02"
		}
		var err error
		date, err = time.Parse(layout, dateText)
		if err != nil {
			return invalid()
		}
	}
	if date.Year() < 1 || date.Year() > 9999 {
		return invalid()
	}
	if len(text) == end {
		return date, nil
	}
	_, width := utf8.DecodeRuneInString(text[end:])
	clockText := text[end+width:]
	zoneText, sign := "", time.Duration(1)
	if index := strings.IndexAny(clockText, "+-"); index >= 0 {
		zoneText = clockText[index+1:]
		if clockText[index] == '-' {
			sign = -1
		}
		clockText = clockText[:index]
		if zoneText == "" {
			return invalid()
		}
	}
	clock, ok := tracksTimeParts(clockText, false)
	if !ok {
		return invalid()
	}
	date = date.Add(clock)
	if zoneText != "" {
		zone, ok := tracksTimeParts(zoneText, true)
		if !ok || zone >= 24*time.Hour {
			return invalid()
		}
		if zone < time.Second {
			zone = 0 // CPython treats an offset with zero whole seconds as UTC.
		}
		date = date.Add(-sign * zone)
	}
	return date, nil
}
