package main

import (
	"encoding/binary"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/text/encoding/korean"
)

const lyricsTextLimit = 256 * 1024

func lyricsSidecar(data []byte) (string, bool) {
	if len(data) > lyricsTextLimit {
		return "", false
	}
	if len(data) >= 2 && (data[0] == 0xff && data[1] == 0xfe || data[0] == 0xfe && data[1] == 0xff) {
		if len(data)%2 != 0 {
			return "", false
		}
		var order binary.ByteOrder = binary.BigEndian
		if data[0] == 0xff {
			order = binary.LittleEndian
		}
		var text strings.Builder
		for i := 2; i < len(data); i += 2 {
			v := order.Uint16(data[i : i+2])
			if v >= 0xd800 && v <= 0xdbff {
				if i+3 >= len(data) {
					return "", false
				}
				low := order.Uint16(data[i+2 : i+4])
				if low < 0xdc00 || low > 0xdfff {
					return "", false
				}
				text.WriteRune(utf16.DecodeRune(rune(v), rune(low)))
				i += 2
			} else if v >= 0xdc00 && v <= 0xdfff {
				return "", false
			} else {
				text.WriteRune(rune(v))
			}
		}
		return text.String(), true
	}
	if utf8.Valid(data) {
		return strings.TrimPrefix(string(data), "\ufeff"), true
	}
	// x/text's EUC-KR implements the Windows 949 extension used by Python cp949.
	text, err := korean.EUCKR.NewDecoder().Bytes(data)
	if err != nil || strings.ContainsRune(string(text), utf8.RuneError) {
		// U+FFFD is not representable in cp949: it signals a replaced invalid byte.
		return "", false
	}
	return string(text), true
}

func lyricsSidecarName(filename, extension string) string {
	index := strings.LastIndex(filename, ".")
	if index > 0 && index < len(filename)-1 {
		filename = filename[:index]
	}
	return filename + extension
}
