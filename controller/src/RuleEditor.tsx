import type { Rule } from "./types";
import { condition } from "./types";
import { Plus, X } from "lucide-react";
import {kindOf,operators} from "./ruleValidation";
import "./RuleEditor.css";
export const labels: Record<string, string> = {
  title: "곡 이름",
  artist: "아티스트",
  album: "앨범",
  album_artist: "앨범 아티스트",
  genre: "장르",
  composer: "작곡가",
  label: "레이블",
  codec: "파일 형식",
  year: "발매 연도",
  duration: "길이 (초)",
  sample_rate: "샘플레이트 (Hz)",
  bit_depth: "비트 깊이",
  bpm: "BPM",
  rating: "별점",
  total_play_count: "전체 재생 횟수", imported_play_count: "가져온 재생 횟수", musicbee_play_count: "MusicBee 재생 횟수",
  total_last_played: "전체 최근 재생", imported_last_played: "가져온 최근 재생", musicbee_last_played: "MusicBee 최근 재생",
  play_count: "Core 재생 횟수",
  favorite: "좋아요",
  added_at: "등록한 날",
  last_played: "Core 마지막 재생",
};
labels.navidrome_play_count = "Navidrome 재생 횟수";
labels.navidrome_last_played = "Navidrome 마지막 재생";
labels.rating = "별점";
labels.favorite = "좋아요";
const opLabels: Record<string, string> = {
  contains: "포함",
  not_contains: "포함하지 않음",
  eq: "같음",
  ne: "다름",
  gte: "이상",
  lte: "이하",
  gt: "초과",
  lt: "미만",
  exists: "값이 있음",
  missing: "값이 없음",
  newer_than_days: "최근 며칠 이내",
  older_than_days: "며칠 이전",
};
export default function RuleEditor({
  rule,
  onChange,
  depth = 0,
}: {
  rule: Rule;
  onChange: (rule: Rule) => void;
  depth?: number;
}) {
  if (rule.kind === "condition") {
    const custom = rule.field?.startsWith("user.");
    const type = kindOf(rule.field || "") || "text";
    return (
      <div className="condition">
        <select
          aria-label="조건 필드"
          value={custom ? "custom" : rule.field}
          onChange={(e) => {
            const field =
              e.target.value === "custom" ? "user.mood" : e.target.value;
            const type = kindOf(field) || "text";
            onChange({
              kind: "condition",
              field,
              op: operators[type][0],
              value:
                type === "boolean"
                  ? true
                  : type === "number" || type === "date"
                    ? 0
                    : "",
            });
          }}
        >
          {Object.entries(labels).map(([v, l]) => (
            <option key={v} value={v}>
              {l}
            </option>
          ))}
          <option value="custom">사용자 태그</option>
        </select>
        {custom && (
          <input
            aria-label="사용자 태그 이름"
            placeholder="mood"
            value={rule.field?.slice(5)}
            onChange={(e) =>
              onChange({ ...rule, field: `user.${e.target.value}` })
            }
          />
        )}
        <select
          aria-label="조건 연산자"
          value={rule.op}
          onChange={(e) => onChange({ ...rule, op: e.target.value })}
        >
          {operators[type].map((v) => (
            <option key={v} value={v}>
              {opLabels[v]}
            </option>
          ))}
        </select>
        {!["exists", "missing"].includes(rule.op || "") &&
          (type === "boolean" ? (
            <select
              aria-label="조건 값"
              value={String(rule.value)}
              onChange={(e) =>
                onChange({ ...rule, value: e.target.value === "true" })
              }
            >
              <option value="true">예</option>
              <option value="false">아니오</option>
            </select>
          ) : (
            <input
              aria-label="조건 값"
              type={type === "number" || type === "date" ? "number" : "text"}
              placeholder="값 입력"
              value={String(rule.value ?? "")}
              onChange={(e) =>
                onChange({
                  ...rule,
                  value:
                    type === "number" || type === "date"
                      ? Number(e.target.value)
                      : e.target.value,
                })
              }
            />
          ))}
      </div>
    );
  }
  // NOT has exactly one child in the saved rule. Present NOT(ANY(...)) as
  // a list of exclusions while retaining other saved nested groups as groups.
  const excludedGroup = rule.kind === "not" && rule.children?.length === 1 && rule.children[0].kind === "any"
    ? rule.children[0]
    : undefined;
  const children = excludedGroup?.children || rule.children || [];
  const childDepth = depth + (excludedGroup ? 2 : 1);
  function updateChildren(next: Rule[]) {
    onChange({
      ...rule,
      children: rule.kind === "not" && (excludedGroup || next.length > 1)
        ? [{ ...(excludedGroup || { kind: "any" }), children: next }]
        : next,
    });
  }
  function addCondition() {
    const previous = children.at(-1);
    const type = kindOf(previous?.field || "") || "text";
    const next = rule.kind === "not" && previous?.kind === "condition"
      ? { ...previous, value: type === "boolean" ? true : type === "number" || type === "date" ? 0 : "" }
      : condition();
    updateChildren([...children, next]);
  }
  return (
    <fieldset className="rule-group">
      <legend>
        <select
          aria-label="조건 결합"
          value={rule.kind}
          onChange={(e) =>
            onChange({
              kind: e.target.value as Rule["kind"],
              children: e.target.value === "not" && children.length > 1
                ? [{ kind: "any", children }]
                : children,
            })
          }
        >
          <option value="all">모든 조건에 맞는 곡</option>
          <option value="any">하나 이상 조건에 맞는 곡</option>
          <option value="not">조건에 맞는 곡 제외</option>
        </select>
      </legend>
      {rule.kind === "not" && (
        <p className="rule-exclusion-help">아래 조건 중 하나라도 맞는 곡을 제외합니다.</p>
      )}
      {children.map((child, i) => (
        <div className="rule-child" key={i}>
          <RuleEditor
            rule={child}
            depth={childDepth}
            onChange={(next) =>
              updateChildren(children.map((v, j) => (i === j ? next : v)))
            }
          />
          {children.length > 1 && (
            <button
              className="icon-button"
              aria-label="조건 삭제"
              onClick={() =>
                updateChildren(children.filter((_, j) => i !== j))
              }
            >
              <X size={15} />
            </button>
          )}
        </div>
      ))}
      <div className="rule-actions">
        <button onClick={addCondition}>
          <Plus size={14} /> 조건
        </button>
        {depth < 6 && (
          <button
            onClick={() =>
              updateChildren([
                ...children,
                { kind: "any", children: [condition()] },
              ])
            }
          >
            <Plus size={14} /> 그룹
          </button>
        )}
      </div>
    </fieldset>
  );
}
