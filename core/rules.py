"""Validated rule trees. Missing values are UNKNOWN, including beneath NOT."""
import math
import re
import unicodedata
from datetime import datetime, timezone
from typing import Any, Literal

from pydantic import BaseModel, ConfigDict, Field, model_validator

FIELDS = {
    "title": "text", "artist": "text", "album": "text", "album_artist": "text",
    "genre": "text", "composer": "text", "label": "text", "codec": "text",
    "year": "number", "duration": "number", "sample_rate": "number", "bit_depth": "number",
    "bpm": "number", "rating": "number", "play_count": "number", "favorite": "boolean",
    "total_play_count": "number", "imported_play_count": "number", "musicbee_play_count": "number",
    "total_last_played": "date", "imported_last_played": "date", "musicbee_last_played": "date",
    "added_at": "date", "last_played": "date",
    "navidrome_play_count": "number", "navidrome_last_played": "date",
}
OPERATORS = {
    "text": {"eq", "ne", "contains", "not_contains", "exists", "missing"},
    "number": {"eq", "ne", "gt", "gte", "lt", "lte", "exists", "missing"},
    "boolean": {"eq", "ne", "exists", "missing"},
    "date": {"older_than_days", "newer_than_days", "exists", "missing"},
}


def normalize(value):
    return unicodedata.normalize("NFKC", str(value)).casefold()


class Rule(BaseModel):
    model_config = ConfigDict(extra="forbid")
    kind: Literal["all", "any", "not", "condition"]
    children: list["Rule"] = Field(default_factory=list)
    field: str | None = None
    op: str | None = None
    value: Any = None

    @model_validator(mode="after")
    def validate_node(self):
        if self.kind == "condition":
            custom = self.field and re.fullmatch(r"user\.[\w-]{1,64}", self.field)
            data_type = "text" if custom else FIELDS.get(self.field)
            if self.children or not data_type or self.op not in OPERATORS[data_type]:
                raise ValueError("지원하지 않는 필드 또는 연산자입니다.")
            if self.op not in {"exists", "missing"}:
                if data_type in {"number", "date"}:
                    if isinstance(self.value, bool) or not isinstance(self.value, (int, float)) or not math.isfinite(self.value):
                        raise ValueError("유한한 숫자를 입력하세요.")
                    if data_type == "date" and self.value < 0:
                        raise ValueError("기간은 0 이상이어야 합니다.")
                elif data_type == "boolean" and not isinstance(self.value, bool):
                    raise ValueError("참/거짓 값이 필요합니다.")
                elif data_type == "text" and (not isinstance(self.value, str) or len(self.value) > 500):
                    raise ValueError("500자 이하의 문자열이 필요합니다.")
        else:
            if self.field is not None or self.op is not None or self.value is not None:
                raise ValueError("그룹에는 조건 필드를 넣을 수 없습니다.")
            if not self.children or (self.kind == "not" and len(self.children) != 1):
                raise ValueError("그룹에는 조건이 필요하며 NOT은 조건 하나만 허용합니다.")
        return self


def validate_tree(rule: Rule, depth=0):
    if depth > 8:
        raise ValueError("규칙은 최대 8단계까지 중첩할 수 있습니다.")
    count = 1 + sum(validate_tree(child, depth + 1) for child in rule.children)
    if count > 100:
        raise ValueError("규칙은 최대 100개 노드까지 허용합니다.")
    return count


def evaluate(rule: Rule, values: dict, at: datetime | None = None) -> bool | None:
    if rule.kind != "condition":
        results = [evaluate(c, values, at) for c in rule.children]
        if rule.kind == "not":
            return None if results[0] is None else not results[0]
        if rule.kind == "all":
            return False if False in results else None if None in results else True
        return True if True in results else None if None in results else False
    raw = values.get(rule.field)
    absent = raw is None or raw == "" or raw == []
    if rule.op == "exists":
        return not absent
    if rule.op == "missing":
        return absent
    if absent:
        return None
    options = raw if isinstance(raw, list) else [raw]
    if rule.op in {"older_than_days", "newer_than_days"}:
        stamp = datetime.fromisoformat(str(raw).replace("Z", "+00:00"))
        if stamp.tzinfo is None:
            stamp = stamp.replace(tzinfo=timezone.utc)
        age = ((at or datetime.now(timezone.utc)) - stamp).total_seconds() / 86400
        return age > rule.value if rule.op == "older_than_days" else age < rule.value
    def compare(x):
        expected = rule.value
        if isinstance(expected, str):
            x, expected = normalize(x), normalize(expected)
        if rule.op in {"eq", "ne"}:
            return x == expected
        if rule.op in {"contains", "not_contains"}:
            return expected in x
        if rule.op == "gt": return x > expected
        if rule.op == "gte": return x >= expected
        if rule.op == "lt": return x < expected
        if rule.op == "lte": return x <= expected
        return False
    matched = any(compare(x) for x in options)
    return not matched if rule.op in {"ne", "not_contains"} else matched
