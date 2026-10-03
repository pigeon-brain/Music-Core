# Core와 독립 플레이어의 스마트 규칙 정합성

2026-10-04, **0.3.89 공통 Controller**. Windows 설치본·Linux 패키지·Android APK·Core 패키지의 동일 13개 파일 해시를 검증했다. 휴대폰 실사용 검증은 보류 상태다.

## 실제 문제와 수정

같은 저장 필터가 Core 연결과 OpenSubsonic/독립 파일 연결에서 다른 곡을 선택할 수 있었다. 기준 계약은 `core/rules.py`의 `evaluate`이며 `core/catalog_sql.py`도 결측 조건을 SQL NULL로 유지한다.

| 같은 규칙·곡 값 | 수정 전 직접 플레이어 | Core와 수정 후 직접 플레이어 |
| --- | --- | --- |
| `NOT(genre = Rock)`, 장르 없음 | 포함 | UNKNOWN, 제외 |
| `last_played newer_than_days 30`, 정확히 30일 전 | 포함 | 제외(엄격한 `< 30일`) |
| `title = strasse`, 제목 `Straße` | 제외 | 포함(전체 casefold) |

- 내부 AND/OR/NOT는 `true / false / null`을 유지하고 최종 predicate만 `=== true`로 변환한다. 실제 IndexedDB 페이지/전체 수·reservoir 선곡 API의 boolean 계약은 유지한다. 그룹의 모든 자식도 Core처럼 평가해 뒤쪽 잘못된 날짜를 앞쪽 결과로 숨기지 않는다.
- 결측은 없는 값·null·빈 문자열·빈 배열이다. `[null, ""]` 같은 값이 있는 배열을 통째로 결측으로 바꾸지 않는다. 다중값의 `ne`/`not_contains`는 전체 `eq`/`contains` 매칭의 부정이며 값 하나만 다르다고 통과하지 않는다.
- 숫자 문자열을 숫자로 강제 변환하지 않는다. Core의 숫자/boolean 동등 비교와 순서 비교·잘못된 형식 오류를 따른다.
- 날짜는 Python ISO calendar/week·basic/extended 형식, timezone 없는 값의 UTC, 명시 offset·최대 microsecond를 처리한다. 정확한 경계는 newer/older 양쪽 모두 제외한다. 잘못된 날짜를 `Date.parse`로 보정하거나 NOT 안에서 통과시키지 않는다.
- 문자 비교는 **Unicode 15.1 NFKC → full non-Turkic casefold**다. locale 소문자 치환이나 독일어/그리스어만 수동 치환하는 근사를 사용하지 않는다. JS ICU가 새 Unicode 문자를 알아도 15.1에 미할당인 문자는 Core처럼 정규화 경계로 남긴다. 실제 선언된 문자열/문자열 배열·숫자/boolean·ISO 날짜 필드와 유효한 규칙을 기준으로 하며 임의 중첩 JSON 객체의 Python `repr` 변환을 제품의 문자 메타데이터 계약으로 추가하지 않는다.

구현: `controller/src/api/localRules.ts`, 생성 데이터 `controller/src/api/ruleUnicodeData.ts`. Core 규칙·DB·원본 음악·계정·큐 소유권은 변경하지 않았다. 기기 저장 스마트 목록은 다음 조회부터 수정된 평가를 사용하며 저장 정의를 임의로 다시 쓰지 않는다.

## 실제 소스 비교와 데이터 출처

Navidrome 고정 커밋 `be10f89c117925fabf10394b8d2962a370108b97`의 [persistence/criteria_sql.go](https://github.com/navidrome/navidrome/blob/be10f89c117925fabf10394b8d2962a370108b97/persistence/criteria_sql.go)를 읽었다(SHA-256 `26661100b19513b82d2d27a1bd069d0ac3c72d7ddc0d8b453d4adc19bf37efea`). `exprSQL`의 AND/OR와 비교 경계, `missingExpr`의 NULL/빈값, `periodExpr`의 명시 NULL 처리·날짜 정책을 확인했다. Navidrome의 일부 부정 조건이 결측을 포함하는 정책을 그대로 이식하지 않고 **기존 Core UNKNOWN 계약**을 유지한다. GPL 소스 직접 편입·Navidrome 호출·새 SQL 엔진/런타임 의존성은 없다.

현재 Core 검사 환경은 Python 3.13.11, `unicodedata.unidata_version = 15.1.0`. [공식 Unicode 15.1](https://www.unicode.org/versions/Unicode15.1.0/)의 [CaseFolding.txt](https://www.unicode.org/Public/15.1.0/ucd/CaseFolding.txt)에서 C/F(full/default)만 사용하고 S(simple)/T(Turkic)는 제외했다. 전 코드 포인트의 Python 실제 casefold와 대조한 뒤 63개 변환 구간·259개 예외와 707개 미할당 구간으로 압축했다.

| 공식 입력 | 고정 SHA-256 |
| --- | --- |
| CaseFolding.txt 15.1 | `4e55acfdc32825a22e87670e9056a3bf94ad7c5400065778e9e10f8314372bcf` |
| NormalizationTest.txt 15.1 | `871238e37e3be0696ec2bd0891119a041b052da1a84485eda05a5438724b223e` |

다운로드한 참고 원문은 메모리에서만 읽었다. 생성기 `controller/tests/generate-rule-unicode.py`는 입력 해시와 Python Unicode 버전이 다르면 중단한다. [Unicode License V3](https://www.unicode.org/license.txt) 전문은 생성 소스와 `controller/public/Unicode-LICENSE.txt`에 유지하며 Vite public 자산으로 배포물에 포함한다. Core의 Unicode 버전을 올릴 때 표·oracle·정규화 검사를 함께 다시 생성해야 한다.

## 변경 경로 검증

변경 전 세 핵심 사례(결측 NOT·독일어 casefold·정확한 날짜 경계)는 모두 실패로 확인했다. 변경 후 **새 검사 221개 + 기존 직접 공급자 15개 = 236개 통과**, TypeScript `tsc --noEmit` 통과. 관련 없는 재생/서버/플랫폼 전체 검사는 반복하지 않았다.

- `controller/tests/generate-rule-parity.py`가 실제 Core `Rule/evaluate`로 218개 oracle을 생성한다. 결측/중첩 진리표·다중값·임의 사용자 태그·숫자/boolean·날짜 경계/offset/naive/잘못된 형식과 German/Greek/Turkish/Cherokee/전각/합성/보충 문자를 포함한다.
- `controller/tests/local-rule-parity.test.mjs`는 그 결과 및 **모든 1,112,064개 Unicode scalar**의 NFKC+casefold SHA-256을 실제 Controller 함수와 대조한다. UTF-16 surrogate는 scalar 범위가 아니므로 별도 문자 입력 계약으로 일반화하지 않는다.
- 공식 정규화 19,074개 입력과 새 문자/결합표시 경계 4개, 합계 **19,078개 문자열**을 Core 결과의 해시와 대조했다. 현재 실행은 Node 24.12.0·Unicode 16.0·ICU 77.1이며 Core의 15.1과 다른 버전도 확인했다.
- 실제 fake-indexeddb `PlayerStore.catalogPage/catalogSample`에서 결측 곡 제외·총수·선곡 boolean 계약을 검사하고 검사 색인을 정리한다. 기존 `direct-provider.test.mjs`는 저장/새로고침/계정 경계·오프라인·재전송/큐 회귀를 확인한다.

새 runtime Unicode 소스는 라이선스 포함 **16,606바이트**다. 규칙 모듈만 esbuild minify/inline license로 메모리에 번들한 비교는 3,854 → 23,578바이트, gzip 1,517 → 9,661바이트다. **증가 19,724바이트, gzip 증가 8,144바이트**이며 전체 제품 RAM/CPU 측정값으로 바꾸어 해석하지 않는다. 84,239바이트 oracle과 133,002바이트 정규화 fixture는 테스트용이며 앱 import에 포함하지 않는다. 새 runtime 의존성·서버·DB 스키마 변화는 없다.

새 Controller 최종 빌드/플랫폼 포함·릴리스 배포·실제 앱과 최신 Android WebView·휴대폰 확인은 부모 작업의 통합 단계에서 별도로 기록한다. 모든 Unicode 버전의 임의 브라우저가 자동으로 동일하다고 주장하지 않는다. 휴대폰 검사 보류와 전체 플랫폼 목표의 남은 경계는 [구현 감사](implementation-audit.ko.md)에 유지한다.
