package main

import (
	"errors"
	"math"
	"unicode/utf8"
)

type artworkActionInput struct {
	expected          int64
	hidden, reset     bool
	filename, content *string
}

// Invalid models and values that cannot safely increment PostgreSQL's integer
// version use the original Python response through the HTTP compatibility path.
// Cover mode selection is checked after asset authorization and version lookup.
func parseArtworkActionInput(raw []byte, cover bool) (artworkActionInput, error) {
	var input artworkActionInput
	var fields map[string]any
	if !documentJSONUnicode(raw) || tracksDecode(raw, &fields) != nil || fields == nil {
		return input, errors.New("invalid artwork body")
	}
	for key, value := range fields {
		switch key {
		case "expected_version":
			// This uses tracksInteger's exact conversion after applying Python's
			// float64 decoding and Pydantic's integer string syntax.
			number, err := playlistInteger(value)
			if err != nil || !number.IsInt64() || number.Sign() < 0 || number.Int64() >= math.MaxInt32 {
				return input, errors.New("invalid artwork version")
			}
			input.expected = number.Int64()
		case "hidden":
			if cover {
				return input, errors.New("unknown cover field")
			}
			flag, err := tracksBool(value)
			if err != nil {
				return input, err
			}
			input.hidden = flag
		case "reset":
			if !cover {
				return input, errors.New("unknown artwork field")
			}
			flag, err := tracksBool(value)
			if err != nil {
				return input, err
			}
			input.reset = flag
		case "filename", "content_base64":
			if !cover {
				return input, errors.New("unknown artwork field")
			}
			if value == nil {
				continue
			}
			text, ok := value.(string)
			maximum := 500
			if key == "content_base64" {
				maximum = 44_739_244
			}
			if !ok || utf8.RuneCountInString(text) > maximum {
				return input, errors.New("invalid cover string")
			}
			if key == "filename" {
				input.filename = &text
			} else {
				input.content = &text
			}
		default:
			return input, errors.New("unknown artwork field")
		}
	}
	if _, exists := fields["expected_version"]; !exists {
		return input, errors.New("missing artwork version")
	}
	if _, exists := fields["hidden"]; !cover && !exists {
		return input, errors.New("missing artwork hidden flag")
	}
	return input, nil
}
