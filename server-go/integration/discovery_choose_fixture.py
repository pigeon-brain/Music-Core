"""Synthetic actual-Python contracts for the Go candidate selector; no DB or network."""
from __future__ import annotations

import argparse
import copy
import json
import random
import sys
import unicodedata
from pathlib import Path

from core.discovery import MixSource, Recipe, artist_keys, choose, quotas


REFERENCE_ID = "00000000-0000-4000-8000-000000000001"


def source(name="Library", kind="library", weight=100):
    value = {"name": name, "kind": kind, "weight": weight}
    if kind == "sonic":
        value["seed_asset_id"] = REFERENCE_ID
    if kind == "playlist":
        value["playlist_id"] = REFERENCE_ID
    return value


def item(asset, recording=None, artists=None, album=None, **extra):
    return {"track": {"id": asset, "recording_id": recording or asset,
                      "release_id": album, "metadata": {"artist": artists or []}},
            "method": "synthetic", "similarity": None, **extra}


def build():
    result = {"python": sys.version.split()[0], "unicode": unicodedata.unidata_version,
              "choose": [], "quotas": [], "artists": [], "rng": []}

    def selection(name, pools, *, sources=None, count=10, artist_gap=0, album_gap=0,
                  seed="fixed", history=(), excluded=(), targets=None):
        recipe = Recipe(sources=sources or [source()], count=count,
                        artist_gap=artist_gap, album_gap=album_gap)
        case = {"name": name, "recipe": recipe.model_dump(mode="json"),
                "pools": pools, "seed": str(seed), "history": list(history),
                "excluded_recordings": list(excluded), "source_targets": targets}
        before = copy.deepcopy([pools, history, targets])
        try:
            case["expected"] = choose(recipe, pools, seed, history, excluded,
                                      source_targets=targets)
        except (TypeError, ValueError, KeyError, IndexError) as error:
            case["error"] = type(error).__name__
        assert before == [pools, history, targets], name
        result["choose"].append(case)

    basic = [item(f"asset-{i}", artists=[f"Artist {i}"], album=f"album-{i}") for i in range(20)]
    for seed in ["fixed", "", "seed", "Seed", "0", 0, None, "한글🎵", "e\u0301", "é", "\x00prefix", REFERENCE_ID]:
        selection(f"seed-{len(result['choose'])}", [basic], count=12, seed=seed)
    selection("playlist-shuffle", [basic], sources=[source(kind="playlist")], count=12)
    selection("sonic-order-is-not-score-sort", [[{**v, "similarity": (i % 3) / 10} for i, v in enumerate(basic)]],
              sources=[source(kind="sonic")], count=12)
    selection("equal-share-index-ties", [basic[:5], basic[5:10], basic[10:]],
              sources=[source(name=str(i), weight=1) for i in range(3)], count=11)
    selection("no-transfer-on-empty-source", [basic, [], basic[10:]],
              sources=[source(name=str(i), weight=w) for i, w in enumerate([80, 15, 5])], count=20)
    selection("all-empty", [[], []], sources=[source("A"), source("B")], count=9)
    selection("zero-target-still-consumes-shuffle", [basic, basic],
              sources=[source("A"), source("B")], count=6, targets=[0, 6])
    selection("zero-sonic-target-consumes-no-shuffle", [basic, basic],
              sources=[source("A", "sonic"), source("B")], count=6, targets=[0, 6])
    selection("explicit-targets-override-weight", [basic[:10], basic[10:]],
              sources=[source("A", weight=999), source("B", weight=1)], count=9, targets=[2, 7])
    selection("excluded-recordings", [basic], count=8, excluded=["asset-1", "asset-3", "asset-1", "missing"])
    repeated = [item("a", "shared"), item("alternate-a", "shared"), item("b"), item("b")]
    selection("recording-dedup-within-source", [repeated], count=9)
    selection("recording-dedup-across-sources", [repeated, repeated], sources=[source("A"), source("B")], count=6)
    selection("history-alone-does-not-exclude-recording", [basic[:3]], count=3, history=[v["track"] for v in basic[:3]])
    selection("candidate-fields-preserved-and-reason-overridden", [[{**v, "reason": "old", "source_index": 99,
              "extra": {"list": [None, False, "한국어"]}} for v in basic[:3]]], count=3)

    sonic = [source(kind="sonic")]
    a = item("a", artists=["ONE", "two"], album="x")
    b = item("b", artists=["three"], album="y")
    c = item("c", artists=["four"], album="z")
    d = item("d", artists=["one"], album="w")
    selection("rescan-blocked-first-after-window-advances", [[d, b, c]], sources=sonic,
              count=3, artist_gap=2, album_gap=2, history=[a["track"]])
    selection("do-not-relax-impossible-diversity", [[a, d, b]], sources=sonic, count=6, artist_gap=2)
    selection("artist-collaboration-overlap-counted-once", [[a, b, c, d]], sources=sonic,
              count=4, artist_gap=2, history=[item("h", artists=["ONE", "ONE"])["track"]])
    selection("history-retains-only-last-gap", [[a, d, b, c]], sources=sonic, count=4,
              artist_gap=1, album_gap=2, history=[a["track"], d["track"], b["track"], c["track"]])
    selection("album-gap-independent", [[item(str(i), artists=[str(i)], album=str(i % 3)) for i in range(10)]],
              sources=sonic, count=8, artist_gap=1, album_gap=2)
    selection("missing-and-empty-albums-never-block", [[item("a"), item("b", album=""),
              {"track": {"id": "c", "recording_id": "c", "metadata": {}}}]], sources=sonic, count=3, album_gap=3)
    selection("empty-artists-do-not-block", [[item("a"), item("b"), item("c")]],
              sources=sonic, count=3, artist_gap=100)
    selection("whitespace-artists-are-not-stripped", [[item("a", artists=[" "]), item("b", artists=[" "]),
              item("c", artists=["  "])]], sources=sonic, count=3, artist_gap=2)
    same_id = copy.deepcopy(d)
    same_id["track"]["id"] = "a"
    same_id["track"]["metadata"] = {"artist": ["different"]}
    selection("artist-cache-keyed-by-asset-id", [[same_id, b, c]], sources=sonic,
              count=3, artist_gap=2, history=[a["track"]])
    id_a, id_b, id_c = copy.deepcopy(a), copy.deepcopy(b), copy.deepcopy(c)
    id_a["track"]["metadata"]["artist_ids"] = ["entity-a", "entity-a"]
    id_b["track"]["metadata"]["artist_ids"] = ["entity-a"]
    id_c["track"]["metadata"]["artist_ids"] = ["entity-c"]
    selection("artist-IDs-override-display-names", [[id_a, id_b, id_c]], sources=sonic, count=3, artist_gap=1)
    selection("nfkc-and-casefold-diversity", [[item("a", artists=["ＳＴＲＡＳＳＥ"]),
              item("b", artists=["Straße"]), item("c", artists=["other"])]], sources=sonic, count=3, artist_gap=1)
    for targets in [[], [2], [1, -1], [1, 0], [3, 0], [True, 1], [1.0, 1], ["1", 1]]:
        selection(f"invalid-targets-{len(result['choose'])}", [basic, basic], count=2,
                  sources=[source("A"), source("B")], targets=targets)
    selection("count-and-window-maxima", [[item(str(i), artists=[str(i)], album=str(i)) for i in range(500)]],
              count=500, artist_gap=100, album_gap=100)

    generator = random.Random("discovery-choose-synthetic-cases-v1")
    for case_index in range(100):
        sources = [source(f"Source {i}", generator.choice(["library", "playlist", "sonic"]), generator.randint(1, 1000))
                   for i in range(generator.randint(1, 8))]
        pools = []
        for i, candidate_source in enumerate(sources):
            pool = []
            for j in range(generator.randint(0, 22)):
                asset = f"track-{i}-{j}"
                recording = f"recording-{generator.randrange(35)}"
                artists = generator.sample(["one", "two", "three", "four", "Straße", "ＳＴＲＡＳＳＥ", "한글", ""], generator.randrange(3))
                album = generator.choice([None, "", "a", "b", "c", "d", "e", "f"])
                pool.append(item(asset, recording, artists, album, method=candidate_source["kind"], similarity=generator.random()))
            pools.append(pool)
        count = generator.randint(1, 40)
        targets = None
        if case_index % 3 == 0:
            targets = [0] * len(sources)
            for _ in range(count):
                targets[generator.randrange(len(sources))] += 1
        history = [item(f"history-{i}", artists=[generator.choice(["one", "two", "three", "four"])],
                        album=generator.choice(["a", "b", "c"]))["track"] for i in range(generator.randrange(8))]
        selection(f"generated-{case_index}", pools, sources=sources, count=count,
                  artist_gap=generator.randrange(5), album_gap=generator.randrange(5),
                  history=history, seed=f"seed {case_index}🎵", targets=targets,
                  excluded=[f"recording-{generator.randrange(35)}" for _ in range(generator.randrange(6))])

    quota_inputs = [([1, 1, 1], n) for n in range(1, 20)]
    quota_inputs += [([80, 15, 5], n) for n in range(1, 30)]
    quota_inputs += [([1] * 16, n) for n in [1, 7, 16, 17, 499, 500]]
    quota_inputs += [([1000, 1, 1, 1], n) for n in [1, 3, 499, 500]]
    quota_inputs += [([generator.randint(1, 1000) for _ in range(generator.randint(1, 16))], generator.randint(1, 500)) for _ in range(300)]
    for weights, count in quota_inputs:
        result["quotas"].append({"weights": weights, "count": count,
                                 "expected": quotas([MixSource(name=str(i), weight=w) for i, w in enumerate(weights)], count)})

    artist_inputs = [{}, {"artist": None}, {"artist": []}, {"artist": ""}, {"artist": ["", None, False, 0]},
                     {"artist": "Single"}, {"artist": ["Straße", "STRASSE", "ＡＢＣ", "Σς", "İ", "K", "ﬁ", "가", "가", "🎵"]},
                     {"artist": [" ", "  ", "\n", "É", "E\u0301", "e"]},
                     {"artist": "ignored", "artist_ids": ["Alias", "Alias", "alias", "", "한글"]},
                     {"artist": "fallback", "artist_ids": []}, {"artist": "fallback", "artist_ids": None},
                     {"artist": "fallback", "artist_ids": False}, {"artist_ids": "A🎵A"},
                     {"artist": [True, False, 0, 1, -2, 1.0, -0.0, 1e20, 1e-7]},
                     {"artist_ids": [1]}, {"artist_ids": True},
                     {"artist": "fallback", "artist_ids": {}}, {"artist_ids": {"entity": None, "별명": True}}]
    for i, metadata in enumerate(artist_inputs):
        case = {"name": f"artist-{i}", "track": {"metadata": metadata}}
        try:
            case["expected"] = sorted(artist_keys(case["track"]))
        except (ValueError, TypeError) as error:
            case["error"] = type(error).__name__
        result["artists"].append(case)
    # Every Unicode character for which this Python release changes NFKC/casefold.
    # Prefix with its number so set deduplication cannot hide a wrong mapping.
    changed = [chr(value) for value in range(0x110000)
               if not 0xD800 <= value <= 0xDFFF and unicodedata.normalize("NFKC", chr(value)).casefold() != chr(value)]
    for offset in range(0, len(changed), 100):
        names = [f"{offset+i}:{value}" for i, value in enumerate(changed[offset:offset+100])]
        track = {"metadata": {"artist": names}}
        result["artists"].append({"name": f"unicode-{offset}", "track": track,
                                   "expected": sorted(artist_keys(track))})
    result["unicode_changed_characters"] = len(changed)

    seeds = ["", "fixed", "0", "None", "한글🎵", "e\u0301", "é", "\0\0x", "\0" * 4, REFERENCE_ID, "long" * 800]
    for index, seed in enumerate(seeds):
        rng = random.Random(str(seed))
        widths = [0, 1, 2, 3, 7, 8, 16, 31, 32, 33, 40, 63, 64] + [32] * 1300
        samples = [{"width": width, "value": rng.getrandbits(width)} for width in widths]
        rng = random.Random(str(seed))
        shuffles = []
        for length in [0, 1, 2, 3, 8, 33, 65, 1000]:
            values = list(range(length))
            rng.shuffle(values)
            shuffles.append({"length": length, "expected": values})
        rng = random.Random(str(seed))
        limits = [1, 2, 3, 4, 7, 8, 9, 2**31-1, 2**31, 2**32-1, 2**32, 2**32+1, 2**62, 2**63-1] * 10
        bounded = [{"limit": limit, "expected": rng.randrange(limit)} for limit in limits]
        result["rng"].append({"name": f"rng-{index}", "seed": seed, "samples": samples,
                              "shuffles": shuffles, "bounded": bounded})
    return result


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--out", type=Path, default=Path(__file__).resolve().parents[1] / "discovery_choose_fixture.json")
    args = parser.parse_args()
    data = build()
    args.out.write_text(json.dumps(data, ensure_ascii=True, separators=(",", ":")) + "\n", encoding="utf-8")
    print(json.dumps({name: len(data[name]) for name in ["choose", "quotas", "artists", "rng"]}
                     | {"unicode_changed_characters": data["unicode_changed_characters"]}))


if __name__ == "__main__":
    main()
