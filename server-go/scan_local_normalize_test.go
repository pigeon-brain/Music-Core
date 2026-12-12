package main

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func scanNormalizeTestTechnical() map[string]any {
	return map[string]any{"duration": 1.234, "sample_rate": 44100, "bit_depth": nil, "channels": 2, "bitrate": 128000, "codec": "MP3"}
}

func TestScanLocalNormalizeR128Comments(t *testing.T) {
	for _, test := range []struct {
		values []string
		want   any
	}{
		{[]string{"-2816"}, int64(-2816)},
		{[]string{"+00001"}, int64(1)},
		{[]string{"-32768"}, int64(-32768)},
		{[]string{"32767"}, int64(32767)},
		{[]string{"32768"}, nil},
		{[]string{"-32769"}, nil},
		{[]string{"-2.5"}, nil},
		{[]string{" -1280"}, nil},
		{[]string{"0000001"}, nil},
		{[]string{"-2816", "-2816"}, nil},
	} {
		raw := &scanLocalRawTags{values: map[string][]string{"R128_TRACK_GAIN": test.values, "R128_ALBUM_GAIN": {"-2048"}}}
		tags, err := scanLocalNormalize("song.opus", "Synthetic", raw, scanNormalizeTestTechnical())
		if err != nil || tags["r128_track_gain"] != test.want || tags["r128_album_gain"] != int64(-2048) {
			t.Errorf("R128 comments %v: %v, %v", test.values, tags, err)
		}
	}
}

func TestScanLocalNormalizeArraysAndAliases(t *testing.T) {
	raw := &scanLocalRawTags{hasArt: true, values: map[string][]string{
		"TIT2": {"곡 제목", "second title"}, "TALB": {"태그 앨범"},
		"TPE1": {"Earth, Wind & Fire", "AC/DC", "", "Earth, Wind & Fire"},
		"TPE2": {"Album artist", "Guest"}, "TCON": {"Rock", "Pop"},
		"TCOM": {"Composer A", "Composer B"}, "TPUB": {"Label A", "Label B"},
		"TDRC": {"２０２４-01-02"}, "TRCK": {" ７ / 12"}, "TPOS": {"-2/3"}, "TBPM": {"１２３.５"},
		"TXXX:MusicBrainz Track Id": {"recording-1", "recording-2"},
		"TXXX:MusicBrainz Album Id": {"release-1", "release-2"}, "TSRC": {"ISRC1", "ISRC2"},
		"TXXX:replaygain_track_gain": {"-7.25 dB", "-1 dB"}, "TXXX:replaygain_album_gain": {"-8.0 dB"},
		"duration": {"99999"},
	}}
	tags, err := scanLocalNormalize("Artist/Folder/song.mp3", "Root", raw, scanNormalizeTestTechnical())
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"title": "곡 제목", "album": "태그 앨범", "artist": raw.values["TPE1"], "album_artist": raw.values["TPE2"],
		"genre": raw.values["TCON"], "composer": raw.values["TCOM"], "label": raw.values["TPUB"],
		"year": json.Number("2024"), "track_number": json.Number("7"), "disc_number": json.Number("-2"), "bpm": 123.5,
		"musicbrainz_recording_id": raw.values["TXXX:MusicBrainz Track Id"], "musicbrainz_release_id": raw.values["TXXX:MusicBrainz Album Id"],
		"isrc": raw.values["TSRC"], "replaygain_track_gain": "-7.25 dB", "replaygain_album_gain": "-8.0 dB", "has_embedded_art": true,
	}
	for key, value := range scanNormalizeTestTechnical() {
		want[key] = value
	}
	if !reflect.DeepEqual(tags, want) {
		t.Fatalf("normalized tags differ: got %#v want %#v", tags, want)
	}
	tags["artist"].([]string)[0] = "changed"
	if raw.values["TPE1"][0] != "Earth, Wind & Fire" {
		t.Fatal("normalized array aliases raw storage")
	}
}

func TestScanLocalNormalizeFreeformAndAPE(t *testing.T) {
	for _, names := range [][2]string{{"MusicBrainz Track Id", "MusicBrainz Album Id"}, {"MUSICBRAINZ_TRACKID", "MUSICBRAINZ_ALBUMID"}} {
		raw := &scanLocalRawTags{values: map[string][]string{
			"----:com.apple.iTunes:" + names[0]:           {"recording-A", "recording-B"},
			"----:com.apple.iTunes:" + names[1]:           {"release-A", "release-B"},
			"----:com.apple.iTunes:ISRC":                  {"isrc-A", "isrc-B"},
			"----:com.apple.iTunes:REPLAYGAIN_TRACK_GAIN": {"-3.0 dB"},
			"----:com.apple.iTunes:REPLAYGAIN_ALBUM_GAIN": {"-4.0 dB"},
			"Artist": {"APE artist A", "APE artist B"}, "Album Artist": {"APE album artist"},
		}}
		tags, err := scanLocalNormalize("Album/song.m4a", "Root", raw, scanNormalizeTestTechnical())
		if err != nil {
			t.Fatal(err)
		}
		for key, expected := range map[string]any{
			"musicbrainz_recording_id": []string{"recording-A", "recording-B"},
			"musicbrainz_release_id":   []string{"release-A", "release-B"}, "isrc": []string{"isrc-A", "isrc-B"},
			"artist": []string{"APE artist A", "APE artist B"}, "album_artist": []string{"APE album artist"},
			"replaygain_track_gain": "-3.0 dB", "replaygain_album_gain": "-4.0 dB",
		} {
			if !reflect.DeepEqual(tags[key], expected) {
				t.Errorf("%s = %#v want %#v", key, tags[key], expected)
			}
		}
	}
}

func TestScanLocalNormalizeFallbackAndPriority(t *testing.T) {
	for _, c := range []struct{ relative, title, album string }{
		{"Artists/앨범/노래.MP3", "노래", "앨범"}, {"song.mp3", "song", "Library Root"},
		{"Album/.mp3", ".mp3", "Album"}, {"Album/song.", "song.", "Album"},
	} {
		tags, err := scanLocalNormalize(c.relative, "Library Root", &scanLocalRawTags{values: map[string][]string{
			"title": {"", "later title"}, "TIT2": {"lower priority title"}, "album": {""}, "TALB": {"lower priority album"},
			"artist": {""}, "TPE1": {"lower priority artist"}, "tracknumber": {"bad"}, "TRCK": {"1"},
			"trkn": {"(7, 10)"}, "disk": {"(2, 3)"}, "tmpo": {"123"},
		}}, scanNormalizeTestTechnical())
		if err != nil {
			t.Fatal(err)
		}
		if tags["title"] != c.title || tags["album"] != c.album || !reflect.DeepEqual(tags["artist"], []string{""}) || tags["track_number"] != nil || tags["disc_number"] != nil || tags["bpm"] != nil {
			t.Fatalf("fallback or priority differs for %q: %#v", c.relative, tags)
		}
		for _, key := range []string{"album_artist", "genre", "composer", "label", "isrc", "musicbrainz_recording_id", "musicbrainz_release_id"} {
			if !reflect.DeepEqual(tags[key], []string{}) {
				t.Fatalf("absent %s is not an allocated empty array: %#v", key, tags[key])
			}
		}
	}
}

func TestScanLocalNormalizeNumbers(t *testing.T) {
	for _, c := range []struct {
		text    string
		integer bool
		want    any
	}{
		{"+１_０００/10", true, json.Number("1000")}, {"\u00a0١_٢\u00a0", true, json.Number("12")},
		{"-2", true, json.Number("-2")}, {"-000", true, json.Number("0")},
		{"184467440737095516160", true, json.Number("184467440737095516160")},
		{"𝟡/10", true, json.Number("9")}, {"1_２.٥e+1", false, 125.0},
		{"-.5", false, -0.5}, {"1.", false, 1.0}, {"1e-999", false, 0.0},
		{"", true, nil}, {"1.0", true, nil}, {"²", true, nil}, {"1__2", true, nil},
		{"1_", true, nil}, {"_1", true, nil}, {"\u001c2\u001c", true, nil},
		{"0x1p2", false, nil}, {"1_/2", false, nil}, {"1e_2", false, nil},
		{"NaN", false, nil}, {"-Infinity", false, nil}, {"1e999", false, nil},
		{strings.Repeat("1", 4301), true, nil},
	} {
		got := scanLocalTagNumber(c.text, c.integer)
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("number length=%d integer=%v: got %#v want %#v", len(c.text), c.integer, got, c.want)
		}
	}
	for _, c := range []struct {
		text string
		want any
	}{
		{"𝟚𝟘𝟚𝟞-01-01", json.Number("2026")}, {" 2024", json.Number("202")}, {"-１２３4", json.Number("-123")}, {"invalid", nil},
	} {
		tags, err := scanLocalNormalize("Album/song.mp3", "Root", &scanLocalRawTags{values: map[string][]string{"date": {c.text}}}, scanNormalizeTestTechnical())
		if err != nil || !reflect.DeepEqual(tags["year"], c.want) {
			t.Errorf("year %q: got %#v err %v want %#v", c.text, tags["year"], err, c.want)
		}
	}
}

func TestScanLocalNormalizeCollisionAndInvalidInputs(t *testing.T) {
	for _, same := range []bool{true, false} {
		other := "Artist"
		if !same {
			other = "Different"
		}
		tags, err := scanLocalNormalize("Album/song.mp3", "Root", &scanLocalRawTags{values: map[string][]string{"artist": {"Artist"}, "ＡＲＴＩＳＴ": {other}}}, scanNormalizeTestTechnical())
		if same && (err != nil || !reflect.DeepEqual(tags["artist"], []string{"Artist"})) || !same && err == nil {
			t.Fatalf("collision same=%v: %#v %v", same, tags, err)
		}
	}
	for _, relative := range []string{"", ".", "..", "../song.mp3", "/song.mp3", "Album/../song.mp3", "a\x00.mp3"} {
		if _, err := scanLocalNormalize(relative, "Root", &scanLocalRawTags{}, scanNormalizeTestTechnical()); err == nil {
			t.Errorf("invalid relative path %q accepted", relative)
		}
	}
	if _, err := scanLocalNormalize("song.mp3", "Root", nil, scanNormalizeTestTechnical()); err == nil {
		t.Fatal("nil raw accepted")
	}
	technical := scanNormalizeTestTechnical()
	delete(technical, "duration")
	if _, err := scanLocalNormalize("song.mp3", "Root", &scanLocalRawTags{}, technical); err == nil {
		t.Fatal("missing technical field accepted")
	}
}
