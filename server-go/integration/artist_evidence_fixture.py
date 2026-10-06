"""Capture actual Python evidence contracts using its existing synthetic tests."""
import copy
import importlib.util
import itertools
import json
import math
import sys
from pathlib import Path

root = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(root))
spec = importlib.util.spec_from_file_location("evidence_contract_tests", root / "tests/test_artist_evidence.py")
module = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)
operations = ("artist_credit", "comparison_key", "duration_matches", "recording_proposal", "release_proposals", "select_release_proposals", "source_ids", "title_identity", "select_recording_proposal", "release_consensus_proposals", "selected_release_proposals")
cases = []
current = ""
def capture(op, function):
    def run(*args, **kwargs):
        inputs = copy.deepcopy(dict(args=args, kwargs=kwargs))
        result = function(*args, **kwargs)
        cases.append(dict(name=current, operation=op, **inputs, expected=copy.deepcopy(result)))
        return result
    return run
for operation in operations:
    setattr(module, operation, capture(operation, getattr(module, operation)))
count = 0
for name, test in vars(module).copy().items():
    if not name.startswith("test_"):
        continue
    parameters = []
    for mark in getattr(test, "pytestmark", []):
        if mark.name != "parametrize":
            raise RuntimeError("Unexpected test marker")
        names, values = mark.args
        names = [s.strip() for s in names.split(",")] if isinstance(names, str) else names
        parameters.append([dict(zip(names, (v,) if len(names) == 1 else v)) for v in values])
    for combination in itertools.product(*parameters):
        kwargs = {k: v for group in combination for k, v in group.items()}
        current = f"{name}/{count}"
        test(**kwargs)
        count += 1
output = root / "server-go/artist_evidence_fixture.json"
def json_inputs(value):
    # JSON cannot transport non-finite test inputs. Both implementations reject
    # their string forms for timing evidence as well.
    if isinstance(value, float) and not math.isfinite(value):
        return str(value)
    if isinstance(value, (list, tuple)):
        return [json_inputs(v) for v in value]
    if isinstance(value, dict):
        return {k: json_inputs(v) for k, v in value.items()}
    return value
output.write_text(json.dumps(json_inputs(cases), ensure_ascii=False, allow_nan=False, separators=(",", ":")) + "\n")
print(f"Passed {count} original Python test cases; captured {len(cases)} contracts")
