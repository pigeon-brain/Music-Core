package main

import (
	"context"
	"encoding/binary"
	"os/exec"
	"runtime"
)

const (
	artworkLargeJPEGMaxSide   = 13000
	artworkLargeJPEGMaxPixels = 120_000_000
)

// The larger profile allows one interleaved, sequential baseline scan.
// Metadata is skipped by length. Scan data must terminate at a real EOI;
// stuffed byte pairs and restart markers cannot terminate the scan.
func artworkLargeJPEG(data []byte, width, height uint64) bool {
	if width == 0 || height == 0 || width > artworkLargeJPEGMaxSide || height > artworkLargeJPEGMaxSide ||
		width > artworkLargeJPEGMaxPixels/height ||
		len(data) < 4 || len(data) > artworkOriginalMaxBytes || artworkImageType(data) != "image/jpeg" {
		return false
	}
	var components []byte
	for pos := 2; pos+4 <= len(data); {
		if data[pos] != 0xff {
			return false
		}
		for pos < len(data) && data[pos] == 0xff {
			pos++
		}
		if pos+3 > len(data) {
			return false
		}
		marker := data[pos]
		size := int(binary.BigEndian.Uint16(data[pos+1:]))
		if size < 2 || size > len(data)-pos-1 {
			return false
		}
		payload := data[pos+3 : pos+1+size]
		pos += 1 + size
		switch {
		case marker == 0xc0:
			if components != nil || len(payload) < 6 || payload[0] != 8 ||
				uint64(binary.BigEndian.Uint16(payload[1:])) != height ||
				uint64(binary.BigEndian.Uint16(payload[3:])) != width {
				return false
			}
			count := int(payload[5])
			if (count != 1 && count != 3) || len(payload) != 6+3*count {
				return false
			}
			components = make([]byte, 0, count)
			blocks := 0
			for i := 6; i < len(payload); i += 3 {
				id, sampling := payload[i], payload[i+1]
				h, v := int(sampling>>4), int(sampling&15)
				if h < 1 || h > 2 || v < 1 || v > 2 || payload[i+2] > 3 {
					return false
				}
				for _, previous := range components {
					if previous == id {
						return false
					}
				}
				blocks += h * v
				components = append(components, id)
			}
			if blocks > 10 {
				return false
			}
		case marker == 0xda:
			count := len(components)
			if count == 0 || len(payload) != 4+2*count || int(payload[0]) != count ||
				payload[len(payload)-3] != 0 || payload[len(payload)-2] != 63 || payload[len(payload)-1] != 0 {
				return false
			}
			for i, component := range components {
				if payload[1+2*i] != component || payload[2+2*i]&0xee != 0 {
					return false
				}
			}
			start := pos
			for pos < len(data) {
				if data[pos] != 0xff {
					pos++
					continue
				}
				for pos < len(data) && data[pos] == 0xff {
					pos++
				}
				if pos == len(data) {
					return false
				}
				marker := data[pos]
				if marker == 0xd9 {
					return pos > start+1 && pos+1 == len(data)
				}
				if marker != 0 && (marker < 0xd0 || marker > 0xd7) {
					return false
				}
				pos++
			}
			return false
		case marker == 0xc4 || marker == 0xdb || marker == 0xdd || marker == 0xfe || marker >= 0xe0 && marker <= 0xef:
			// The strict decoder validates table contents and entropy.
		default:
			return false
		}
	}
	return false
}

func artworkLargeJPEGSource(data []byte) bool {
	if artworkImageType(data) != "image/jpeg" {
		return false
	}
	width, height, err := artworkJPEGHeader(data)
	return err == nil && height != 0 && width > artworkOriginalMaxPixels/height
}

func artworkSupportedLargeJPEG(data []byte) bool {
	if artworkImageType(data) != "image/jpeg" {
		return false
	}
	width, height, err := artworkJPEGHeader(data)
	return err == nil && height != 0 && width > artworkOriginalMaxPixels/height && artworkLargeJPEG(data, width, height)
}

func artworkJPEGProcessLimit() (string, error) {
	if runtime.GOOS != "linux" {
		return "", &coreHTTPError{415, "이 플랫폼에서는 고해상도 JPEG를 지원하지 않습니다."}
	}
	path, err := exec.LookPath("prlimit")
	if err != nil {
		return "", &coreHTTPError{503, "고해상도 JPEG 검증을 사용할 수 없습니다."}
	}
	return path, nil
}

func validateLargeArtworkPixels(ctx context.Context, data []byte, render func(context.Context, []byte, int) ([]byte, string, error)) error {
	if render == nil {
		return errArtworkRender
	}
	thumbnail, _, err := render(ctx, data, 960)
	if err != nil {
		return err
	}
	if len(thumbnail) == 0 {
		return &coreHTTPError{422, "원본 사진을 읽을 수 없습니다."}
	}
	return nil
}
