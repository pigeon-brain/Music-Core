"""Actual Python lyric parser and remote normalization, synthetic text only."""
import hashlib
import gzip
import json
from pathlib import Path
from types import SimpleNamespace

from core.lyrics import MAX_TEXT, parse
from core.models import RemoteAsset, RemoteSource
from core.remote_artwork import lyrics


parses, remotes = [], []


def record(collection, case, operation):
    try:
        result = operation()
        canonical = json.dumps(result, sort_keys=True, ensure_ascii=False, separators=(",", ":"))
        wire = json.dumps(result, ensure_ascii=False, separators=(",", ":"))
        case.update(expected=result, canonical_sha256=hashlib.sha256(canonical.encode()).hexdigest(),
                    wire_json=wire, wire_sha256=hashlib.sha256(wire.encode()).hexdigest())
    except (ValueError, OverflowError, TypeError, AttributeError) as error:
        case["python_error"] = type(error).__name__
    collection.append(case)


def parser(name, text, source="sidecar"):
    record(parses, {"name": name, "text": text, "source": source}, lambda: parse(text, source))


parser("empty", "", None)
parser("unicode_plain", "  합성 🎵\n第二行\n\n  third  ")
parser("source_empty_string", "text", "")
parser("source_embedded", "[00:01]embedded", "embedded")
parser("nul_removed_after_bound", "\0" * MAX_TEXT + "lost")
parser("codepoint_bound_plain", "🎵" * (MAX_TEXT + 1))
parser("codepoint_bound_stamp", "🎵" * (MAX_TEXT - 8) + "[00:01]end")
parser("mixed_timed_plain", "preamble\n[00:02]second\nplain trailing\n[00:01]first")
parser("stable_sort_duplicate", "[00:03]third\n[00:01]first-a\n[00:01]first-b\n[00:02]second")
parser("stamp_midline", "before[00:02]after[00:01]end")
parser("multiple_timestamps", "[00:03][00:01][00:02]same")
parser("empty_timed_content", "[00:02]\n[00:01]   ")
parser("invalid_seconds_discard_timed", "[00:60]not plain\n[00:99]also\nplain")
parser("invalid_and_valid_stamp", "[00:60][00:59]kept")
parser("all_metadata_tags", "\n".join("[" + tag + ": hidden]" for tag in ("ar", "al", "ti", "by", "offset", "re", "ve", "length")) + "\n[xx:kept]\n[la:kept]")
parser("metadata_timestamp_removed", "[00:01][AR: performer]\n[00:02]visible")
parser("metadata_case_unicode_i", "[Tİ: hidden]\n[tı: hidden]\n[OFFſET:+1000]\n[00:01]visible")
parser("offset_last_global", "[offset:1000]\n[00:00]a\n[offset:-250]\n[00:01]b\n[OFFSET:+500]")
parser("offset_inline_preserved", "[00:01]inline[offset:100]")
parser("offset_negative_clamp", "[offset:-1000]\n[00:00.500]a\n[00:01]b\n[00:01.001]c")
parser("offset_invalid_format", "[offset: 1000]\n[offset:1_000]\n[offset:1.0]\n[00:01]x")
parser("offset_unicode_digits", "[offset:+١٢٣]\n[０１:٠٢.３４５]x")
parser("nondecimal_digit_not_stamp", "[²:01]plain\n[00:²1]plain\n[00:01.²]plain")
parser("three_digit_minutes", "[999:59.999]last\n[000:00]zero\n[1000:00]plain")
parser("seconds_exact_width", "[00:1]plain\n[00:001]plain\n[00:01]timed")
parser("hours_not_supported", "[01:02:03]x")
parser("fraction_too_long", "[00:01.1234]plain")
parser("enhanced_markers_preserved", "[00:01]<00:01.00>word<00:02.00>")
parser("crlf", "a\r\nb\r\n\r\n[00:01]c\r\n")
for separator in ("\n", "\r", "\v", "\f", "\x1c", "\x1d", "\x1e", "\x85", "\u2028", "\u2029"):
    parser("splitlines_" + hex(ord(separator)), "a" + separator + "b" + separator)
for whitespace in ("\t", "\x1f", "\x85", "\u00a0", "\u1680", "\u2007", "\u202f", "\u3000", "\ufeff", "\u200b"):
    parser("strip_" + hex(ord(whitespace)), whitespace + "plain" + whitespace + "\n[00:01]" + whitespace + "timed" + whitespace)
for fraction in ("1", "01", "001", "999"):
    for separator in (".", ":"):
        parser("fraction_" + separator + fraction, "[00:01" + separator + fraction + "]x")
parser("5001_stamps", "[00:01]x\n" * 5001)
parser("replicated_content_budget", "[00:01]" * 33 + "🎵" * 8192)
parser("plain_after_lines_budget", "[00:01]" * 33 + "x" * 8192 + "\nplain ignored")
parser("offset_integer_float_rounding", "[offset:9007199254740993]\n[00:01.001]x")
parser("offset_overflow", "[offset:" + "9" * 400 + "]\n[00:01]x")
parser("offset_digit_limit", "[offset:" + "9" * 4301 + "]\n[00:01]x")
parser("offset_leading_zero_digit_limit", "[offset:" + "0" * 4301 + "]\n[00:01]x")


class DB:
    def get(self, model, key):
        if model is RemoteAsset:
            return SimpleNamespace(source_id="synthetic-source", external_id="synthetic-song")
        assert model is RemoteSource and key == "synthetic-source"
        return SimpleNamespace(library_id=key)


def remote(name, response):
    calls = []

    def provider_call(method, parameters, deadline):
        calls.append({"method": method, "parameters": parameters, "bounded_deadline": isinstance(deadline, float)})
        return response

    sources = SimpleNamespace(adapter=lambda _: SimpleNamespace(call=provider_call))
    case = {"name": name, "response": response}
    record(remotes, case, lambda: lyrics(sources, SimpleNamespace(id="synthetic-asset"), DB()))
    case["calls"] = calls


def rows(name, value):
    remote(name, {"lyricsList": {"structuredLyrics": value}})


remote("missing_lyrics_list", {})
remote("null_provider_response", None)
for value in (None, [], "bad", False, 1):
    remote("malformed_lyrics_list_" + repr(value), {"lyricsList": value})
for value in (None, {}, "bad", False, 1):
    rows("nonlist_structured_" + repr(value), value)
rows("empty_rows", [])
rows("invalid_rows_skipped", [None, False, 1, "bad", {}, {"line": None}, {"line": {}}])
rows("first_usable_row_wins", [{"line": [None]}, {"line": [{"value": "first"}]}, {"synced": True, "line": [{"value": "second", "start": 1000}]}])
rows("empty_string_counts_usable", [{"line": [{"value": ""}]}, {"line": [{"value": "second"}]}])
rows("plain_preserves_nul_and_whitespace", [{"line": [{"value": " \0 합성 🎵  "}, {"value": "next\nline"}]}])
rows("stable_sort_but_text_provider_order", [{"synced": True, "line": [{"value": "third", "start": 3000}, {"value": "first-a", "start": 1000}, {"value": "first-b", "start": 1000}]}])
rows("unmatched_starts_still_plaintext", [{"synced": True, "line": [{"value": "untimed"}, {"value": "negative", "start": -1}, {"value": "timed", "start": 1000}]}])
for synced in (None, False, 0, 1, "true", [], {}, True):
    rows("synced_type_" + repr(synced), [{"synced": synced, "line": [{"value": "x", "start": 1000}]}])
for start in (None, False, True, -1, 0, 1, 1001, 1000.0, 1e6, "1000", [], {}, 9007199254740993, 18446744073709551615, 10**309, 10**400):
    rows("start_type_" + str(start)[:30], [{"synced": True, "line": [{"value": "x", "start": start}]}])
for offset in (None, False, True, -1000, 0, 1, 1000, 1000.0, "1000", [], {}, 9007199254740993, -10**400, 10**400):
    rows("offset_type_" + str(offset)[:30], [{"synced": True, "offset": offset, "line": [{"value": "x", "start": 1000}]}])
rows("invalid_value_types_skip", [{"synced": True, "line": [{"value": value, "start": 1000} for value in (None, True, 1, [], {}, "valid")]}])
for size in (8191, 8192, 8193):
    rows("perline_codepoint_" + str(size), [{"synced": True, "line": [{"value": "🎵" * size, "start": 1}]}])
rows("total_text_codepoint_budget", [{"synced": True, "line": [{"value": "🎵" * 8192, "start": i} for i in range(33)]}])
rows("5001_input_lines", [{"line": [{"value": str(i)} for i in range(5001)]}])
rows("invalid_lines_consume_5000_input_slots", [{"line": [None] * 5000 + [{"value": "ignored"}]}])
rows("offset_clamp_stable", [{"synced": True, "offset": -2000, "line": [{"value": "first", "start": 1000}, {"value": "second", "start": 0}, {"value": "positive", "start": 3000}]}])

output = {"parse": parses, "remote": remotes}
fixture = (json.dumps(output, ensure_ascii=False, separators=(",", ":"), allow_nan=False) + "\n").encode("utf-8")
Path(__file__).resolve().parents[1].joinpath("lyrics_fixture.json.gz").write_bytes(
    gzip.compress(fixture, compresslevel=9, mtime=0))
print(json.dumps({"parse_cases": len(parses), "remote_cases": len(remotes),
                  "actual_python_errors": sum("python_error" in case for case in parses + remotes)}))
