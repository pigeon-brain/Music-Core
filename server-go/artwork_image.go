package main

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image/jpeg"
	"image/png"
	"io"
	"unicode/utf8"

	"golang.org/x/image/webp"
)

const artworkOriginalMaxBytes = 32 << 20
const artworkOriginalMaxPixels = 20_000_000

func artworkLE24(data []byte) int {
	return int(data[0]) | int(data[1])<<8 | int(data[2])<<16
}

func artworkImageType(data []byte) string {
	if bytes.HasPrefix(data, []byte{0xff, 0xd8, 0xff}) {
		return "image/jpeg"
	}
	if bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")) {
		return "image/png"
	}
	if len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP" {
		return "image/webp"
	}
	return ""
}

// These are header checks, not full compressed-pixel integrity checks. In
// particular Python/Pillow accepts JPEG without scan pixels and PNG without
// IDAT pixels, provided its header parser reaches SOS/IDAT/IEND successfully.
func validateOriginalArtwork(data []byte) error {
	_, err := artworkOriginalResolution(data)
	return err
}

func artworkOriginalResolution(data []byte) (uint64, error) {
	if len(data) > artworkOriginalMaxBytes {
		return 0, &coreHTTPError{413, "원본 사진은 32MiB까지 지원합니다."}
	}
	var width, height uint64
	var err error
	switch artworkImageType(data) {
	case "image/jpeg":
		width, height, err = artworkJPEGHeader(data)
	case "image/png":
		width, height, err = artworkPNGHeader(data)
	case "image/webp":
		width, height, err = artworkWebPHeader(data)
	default:
		err = errors.New("unsupported artwork raster")
	}
	if err != nil || width == 0 || height == 0 {
		return 0, &coreHTTPError{422, "원본 사진을 읽을 수 없습니다."}
	}
	if width > artworkOriginalMaxPixels/height {
		if !artworkLargeJPEG(data, width, height) {
			return 0, &coreHTTPError{413, "원본 사진은 2천만 픽셀까지 지원합니다."}
		}
		if _, err := artworkJPEGProcessLimit(); err != nil {
			return 0, err
		}
	}
	return min(width, height), nil
}

func artworkJPEGHeader(data []byte) (uint64, uint64, error) {
	invalid := errors.New("invalid artwork JPEG header")
	var width, height uint64
	legacyFrame := false
	for position := 2; position < len(data); {
		if data[position] != 0xff {
			position++ // Pillow permits non-marker padding after the signature.
			continue
		}
		for position < len(data) && data[position] == 0xff {
			position++
		}
		if position == len(data) {
			break
		}
		marker := data[position]
		position++
		if marker == 0 || marker == 0xd8 || marker == 0xd9 || marker == 0x01 || marker >= 0xd0 && marker <= 0xd7 {
			continue
		}
		frame := marker >= 0xc0 && marker <= 0xcf && marker != 0xc4 && marker != 0xc8 && marker != 0xcc
		if !frame && marker != 0xc4 && marker != 0xcc && marker != 0xda && marker != 0xdb && marker != 0xdc && marker != 0xdd && marker != 0xde && marker != 0xdf && marker != 0xfe && !(marker >= 0xe0 && marker <= 0xef) {
			return 0, 0, invalid
		}
		if len(data)-position < 2 {
			return 0, 0, invalid
		}
		length := int(binary.BigEndian.Uint16(data[position:]))
		if length < 2 || length > len(data)-position {
			return 0, 0, invalid
		}
		payload := data[position+2 : position+length]
		position += length
		if frame {
			if len(payload) < 6 || payload[0] != 8 || (payload[5] != 1 && payload[5] != 3 && payload[5] != 4) || (len(payload)-6)%3 != 0 {
				return 0, 0, invalid
			}
			height, width = uint64(binary.BigEndian.Uint16(payload[1:])), uint64(binary.BigEndian.Uint16(payload[3:]))
			legacyFrame = marker != 0xc0 && marker != 0xc1 && marker != 0xc2
		}
		if marker == 0xdb {
			for len(payload) != 0 {
				length := 65
				if payload[0]>>4 != 0 {
					length = 129
				}
				if len(payload) < length {
					return 0, 0, invalid
				}
				payload = payload[length:]
			}
		}
		if marker == 0xda {
			if width == 0 || height == 0 {
				return 0, 0, invalid
			}
			// Reuse the standard header decoder where it accepts the format.
			// Pillow also opens the other eight-bit SOF variants without pixel
			// decoding; these are actual Python fixture cases, not blind fallback.
			if _, err := jpeg.DecodeConfig(bytes.NewReader(data)); err == nil {
				return width, height, nil
			}
			if !legacyFrame {
				return 0, 0, invalid
			}
			return width, height, nil
		}
	}
	return 0, 0, invalid
}

func artworkPNGHeader(data []byte) (uint64, uint64, error) {
	invalid := errors.New("invalid artwork PNG header")
	var width, height uint64
	seenHeader := false
	var sequence *uint32
	textMemory := 0
	for position := 8; len(data)-position >= 8; {
		length := uint64(binary.BigEndian.Uint32(data[position:]))
		kind := data[position+4 : position+8]
		position += 8
		if string(kind) == "IDAT" || string(kind) == "IEND" {
			if !seenHeader {
				return 0, 0, invalid
			}
			// Pillow stops before reading the IDAT/IEND payload or its CRC.
			if _, err := png.DecodeConfig(bytes.NewReader(data)); err == nil {
				return width, height, nil
			}
			// Verified Pillow header-only allowances: extra IHDR bytes,
			// nonzero compression and noncanonical interlace flags, or IEND
			// before IDAT. No decoder or pixel allocation is attempted here.
			return width, height, nil
		}
		if string(kind) == "fdAT" {
			// Like IDAT, Pillow stops after the sequence word without reading
			// compressed pixels or CRC; validate its APNG sequence first.
			if !seenHeader || length < 4 || len(data)-position < 4 || sequence == nil || *sequence == ^uint32(0) || binary.BigEndian.Uint32(data[position:]) != *sequence+1 {
				return 0, 0, invalid
			}
			return width, height, nil
		}
		if length+4 > uint64(len(data)-position) {
			return 0, 0, invalid
		}
		payload := data[position : position+int(length)]
		crc := crc32.Update(0, crc32.IEEETable, kind)
		crc = crc32.Update(crc, crc32.IEEETable, payload)
		if crc != binary.BigEndian.Uint32(data[position+int(length):]) {
			return 0, 0, invalid
		}
		position += int(length) + 4
		if string(kind) == "IHDR" {
			if len(payload) < 13 || payload[11] != 0 {
				return 0, 0, invalid
			}
			depth, color := payload[8], payload[9]
			validMode := color == 0 && (depth == 1 || depth == 2 || depth == 4 || depth == 8 || depth == 16) || color == 3 && (depth == 1 || depth == 2 || depth == 4 || depth == 8) || (color == 2 || color == 4 || color == 6) && (depth == 8 || depth == 16)
			if !validMode {
				return 0, 0, invalid
			}
			width, height = uint64(binary.BigEndian.Uint32(payload)), uint64(binary.BigEndian.Uint32(payload[4:]))
			seenHeader = true
		}
		switch string(kind) {
		case "acTL":
			if len(payload) < 8 {
				return 0, 0, invalid
			}
		case "fcTL":
			if len(payload) < 26 {
				return 0, 0, invalid
			}
			value := binary.BigEndian.Uint32(payload)
			if sequence == nil && value != 0 || sequence != nil && (*sequence == ^uint32(0) || value != *sequence+1) ||
				uint64(binary.BigEndian.Uint32(payload[4:]))+uint64(binary.BigEndian.Uint32(payload[12:])) > width ||
				uint64(binary.BigEndian.Uint32(payload[8:]))+uint64(binary.BigEndian.Uint32(payload[16:])) > height {
				return 0, 0, invalid
			}
			sequence = &value
		case "tEXt", "zTXt", "iTXt", "iCCP":
			count, err := artworkPNGMetadata(string(kind), payload)
			if err != nil || count > 64<<20-textMemory {
				return 0, 0, invalid
			}
			textMemory += count
		}
	}
	return 0, 0, invalid
}

// Pillow's compressed metadata budget is independent of raster pixels. Read
// at most one extra byte to reject expansion beyond its 1MiB per-chunk limit.
func artworkPNGMetadata(kind string, payload []byte) (int, error) {
	invalid := errors.New("invalid artwork PNG metadata")
	separator := bytes.IndexByte(payload, 0)
	keyword, value := payload, []byte(nil)
	if separator >= 0 {
		keyword, value = payload[:separator], payload[separator+1:]
	}
	decompress := func(data []byte) ([]byte, error) {
		reader, err := zlib.NewReader(bytes.NewReader(data))
		if err != nil {
			return nil, nil // Pillow ignores corrupt compressed metadata.
		}
		defer reader.Close()
		text, err := io.ReadAll(io.LimitReader(reader, (1<<20)+1))
		if len(text) > 1<<20 {
			return nil, invalid
		}
		if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
			return nil, nil
		}
		return text, nil
	}
	switch kind {
	case "iCCP":
		index := separator + 1
		if index >= len(payload) || payload[index] != 0 {
			return 0, invalid
		}
		_, err := decompress(payload[index+1:])
		return 0, err
	case "zTXt":
		if len(value) != 0 {
			if value[0] != 0 {
				return 0, invalid
			}
			var err error
			value, err = decompress(value[1:])
			if err != nil {
				return 0, err
			}
		}
	case "iTXt":
		if separator < 0 || len(value) < 2 {
			return 0, nil
		}
		flag, method := value[0], value[1]
		parts := bytes.SplitN(value[2:], []byte{0}, 3)
		if len(parts) != 3 || flag != 0 && method != 0 {
			return 0, nil
		}
		value = parts[2]
		if flag != 0 {
			var err error
			value, err = decompress(value)
			if err != nil {
				return 0, err
			}
		}
		if !utf8.Valid(parts[0]) || !utf8.Valid(parts[1]) || !utf8.Valid(value) {
			return 0, nil
		}
		return utf8.RuneCount(value), nil
	}
	if len(keyword) == 0 {
		return 0, nil
	}
	return len(value), nil
}

// DecodeConfig alone accepts a VP8X header without an image. Validate the full
// declared RIFF container first, including animated frame containers, while
// retaining the official Go decoder for dimensions and coded frame headers.
func artworkWebPHeader(data []byte) (uint64, uint64, error) {
	return artworkWebPFrameHeader(data, false)
}

func artworkWebPFrameHeader(data []byte, frame bool) (uint64, uint64, error) {
	invalid := errors.New("invalid artwork WebP header")
	if len(data) < 12 {
		return 0, 0, invalid
	}
	end := uint64(binary.LittleEndian.Uint32(data[4:8])) + 8
	if end < 12 || end > uint64(len(data)) {
		return 0, 0, invalid
	}
	config, err := webp.DecodeConfig(bytes.NewReader(data[:end]))
	if err != nil {
		return 0, 0, invalid
	}
	hasImage := false
	for position := uint64(12); position < end; {
		if end-position < 8 {
			return 0, 0, invalid
		}
		kind := string(data[position : position+4])
		length := uint64(binary.LittleEndian.Uint32(data[position+4:]))
		position += 8
		if length > end-position || length+(length&1) > end-position {
			return 0, 0, invalid
		}
		payload := data[position : position+length]
		switch kind {
		case "VP8X":
			if len(payload) != 10 || payload[0]&0xc1 != 0 {
				return 0, 0, invalid
			}
		case "VP8 ", "VP8L":
			coded := make([]byte, 20+int(length)+(int(length)&1))
			copy(coded, "RIFF")
			binary.LittleEndian.PutUint32(coded[4:], uint32(len(coded)-8))
			copy(coded[8:], "WEBP")
			copy(coded[12:], kind)
			binary.LittleEndian.PutUint32(coded[16:], uint32(length))
			copy(coded[20:], payload)
			codedConfig, err := webp.DecodeConfig(bytes.NewReader(coded))
			if err != nil || codedConfig.Width != config.Width || codedConfig.Height != config.Height {
				return 0, 0, invalid
			}
			hasImage = true
		case "ANMF":
			if frame || len(payload) < 16 {
				return 0, 0, invalid
			}
			frameWidth, frameHeight := artworkLE24(payload[6:])+1, artworkLE24(payload[9:])+1
			if artworkLE24(payload)*2+frameWidth > config.Width || artworkLE24(payload[3:])*2+frameHeight > config.Height || payload[15]&0xfc != 0 {
				return 0, 0, invalid
			}
			// The frame's coded image is a regular WebP chunk sequence.
			coded := make([]byte, 30+len(payload)-16)
			copy(coded, "RIFF")
			binary.LittleEndian.PutUint32(coded[4:], uint32(len(coded)-8))
			copy(coded[8:], "WEBPVP8X")
			binary.LittleEndian.PutUint32(coded[16:], 10)
			if bytes.HasPrefix(payload[16:], []byte("ALPH")) {
				coded[20] = 16
			}
			for i := range 3 {
				coded[24+i], coded[27+i] = byte((frameWidth-1)>>(8*i)), byte((frameHeight-1)>>(8*i))
			}
			copy(coded[30:], payload[16:])
			if _, _, err := artworkWebPFrameHeader(coded, true); err != nil {
				return 0, 0, invalid
			}
			hasImage = true
		}
		position += length + (length & 1)
	}
	if !hasImage {
		return 0, 0, invalid
	}
	return uint64(config.Width), uint64(config.Height), nil
}
