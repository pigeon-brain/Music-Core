"""Run original Python album resolution with bounded, synthetic public replies."""
import copy
import importlib.util
import json
import sys
from pathlib import Path
root = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(root))
from core.artist_enrichment import proposals_for_album, literal_query, word_query
spec = importlib.util.spec_from_file_location("evidence_catalog", root / "tests/test_artist_evidence.py")
m = importlib.util.module_from_spec(spec); spec.loader.exec_module(m)
cases = []
for mode in ("edition consensus", "multiple editions", "recording disagreement", "wrapper aliases", "recording search", "truncated search", "tagged release", "selected translated release", "recording and work relations", "public unavailable", "manual literal names", "string duration"):
    assets, release = m.catalog()
    releases = [release]
    hint = None
    if mode in ("multiple editions", "recording disagreement"):
        other = copy.deepcopy(release); other["id"] = m.ident(501)
        other["artist-credit"] = [m.credit("Different edition owner", 81)]
        if mode == "recording disagreement": other["media"][0]["tracks"][0]["recording"]["id"] = m.ident(199)
        releases.append(other)
    if mode == "wrapper aliases":
        for i, a in enumerate(assets, 1): a["tags"]["title"] = f'“Song {i}” by 別名 {i}'
    if mode == "tagged release":
        for a in assets: a["tags"]["musicbrainz_release_id"] = [release["id"]]
    if mode == "selected translated release":
        hint = release["id"]
        for i, a in enumerate(assets, 1): a["tags"]["title"] = f"翻訳 {i}"
    if mode == "recording and work relations":
        rel = {"target-type":"artist", "type":"composer", "artist":{"id":m.ident(90),"name":"Literal Composer & Guest/Guest"}}
        release["relations"] = [rel, copy.deepcopy(rel)]
        for track in release["media"][0]["tracks"]:
            track["recording"]["relations"] = [{"target-type":"work", "type":"performance", "work":{"id":m.ident(800)}},rel]
    if mode == "manual literal names":
        for track in release["media"][0]["tracks"]: track["recording"]["artist-credit"][0]["name"]="Earth, Wind & Fire / AC/DC"
    if mode == "string duration":
        for a in assets: a["tags"]["duration"] = str(a["tags"]["duration"])
    recordings = {t["recording"]["id"]:t["recording"] for r in releases for med in r["media"] for t in med["tracks"]}
    responses = []
    def fetch(entity, ident=None, query=None):
        reply = dict(entity=entity, id=ident or "", query=query or "")
        if mode == "public unavailable":
            reply["failure"] = True; responses.append(reply); raise ValueError("synthetic public failure")
        if entity == "release" and query:
            count = 0 if mode in ("recording search", "truncated search", "string duration") else len(releases)
            value = {"count":count, "releases":[dict(id=r["id"],title=r["title"]) for r in releases] if count else []}
        elif entity == "release": value = copy.deepcopy(next(r for r in releases if r["id"] == ident))
        elif entity == "recording" and query:
            value = {"count":26 if mode == "truncated search" else len(recordings), "recordings":list(recordings.values())}
        elif entity == "recording": value = copy.deepcopy(recordings[ident])
        elif entity == "artist":
            value = {"id":ident,"aliases":[{"name":f"別名 {int(ident[-12:],16)}", "locale":"ja"}]}
        elif entity == "work":
            value = {"id":ident,"relations":[{"target-type":"artist", "type":"lyricist", "artist":{"id":m.ident(91),"name":"Synthetic Lyricist"}}]}
        else: raise ValueError("Unexpected public request")
        reply["value"] = copy.deepcopy(value); responses.append(reply); return copy.deepcopy(value)
    case = dict(name=mode, assets=copy.deepcopy(assets), hint=hint or "")
    try: case["expected"] = proposals_for_album(assets, fetch, hint)
    except ValueError: case["failure"] = True
    case["responses"] = responses; cases.append(case)
Path(root / "server-go/artist_enrichment_fixture.json").write_text(json.dumps({"cases":cases, "queries":[{"field":"release","value":s,"literal":literal_query("release",s),"words":word_query("release",s)} for s in ["합성 A+B (test)/guest", "Fullwidth Ａ—Ⅳ", "one, two / three four"]]}, ensure_ascii=False, separators=(",", ":")) + "\n")
print("Captured",len(cases),"original Python album resolution flows")
