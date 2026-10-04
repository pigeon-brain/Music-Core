# 0.3.91 패키지와 적용 검증

2026-10-04. Android 네이티브 Core 큐의 장기 보유와 Desktop의 과대 가사 파일 읽기를 줄인 변경이다. [Android 분석과19개 검사](android-active-retention-audit.ko.md), [가사 읽기와 실제 런타임 검사](bounded-local-lyrics.ko.md)를 먼저 확인했다.

## 빌드와 코드 경계

- VERSION/Desktop0.3.91, Android versionCode91/versionName0.3.91-dev. 공통 Controller13파일의 bytes/SHA가 Core·Windows·Linux·Android에서 일치한다.
- 공통 TypeScript 검사는 통과했다. 호스트 Node24.12 빌드 프로세스가 Windows fastfail로 종료되어, 같은 Vite 소스를 앱 내장 Node24.21/Electron44.5.1에서 정상 빌드했다. 새 의존성이나 제품 실행 플래그는 추가하지 않았다. 패키징 도구에서만 ASAR 가상 파일 처리를 비활성화했다.
- native Core의 실행 코드와 의존성은0.3.90과 동일하다. Windows893파일·Linux239파일의 bytes/SHA를 보존하며 외부 Controller 데이터13파일만 갱신했다. 이미 통과한 PostgreSQL·JSONB·migration 검사를 반복하거나 새 Core 메모리 절감으로 표현하지 않는다.

## 플랫폼 확인

| 범위 | 확인한 내용 |
|---|---|
| Windows | 실제 설치 경로 유지, 런타임 동일, 기존 연결2개 및 설정 해시 보존, 새 앱의 실제 서버 연결 |
| Windows 격리 native Core | health/status 정상, 제공Controller HTTP11파일 및 디스크13파일 해시 일치, 소유콘솔 CTRL_BREAK 뒤 SSE 정상 EOF와 프로세스/포트 해제, SQLite 무결성·독점 잠금 |
| Linux Ubuntu24.04/WSLg | UID65534, renderer NoNewPrivs1/Seccomp2, 공통 화면 시작, local Core health/status와 HTTP11파일 해시 일치, 실제 패키지 Electron에서 가사4/4·skip0, Browser.close 후 전용 프로세스/임시 프로필 해제 |
| Android | 개발 서명 APK 빌드, manifest·DEX 버전91/빈 기본 Core URL, 이전 APK와 동일 개발 서명, Controller13파일 해시 일치 |
| 실제 서버 | Core/migration/의존성/서비스/설정 보존, 백업 검증 뒤 VERSION+Controller14파일만 적용, 정상 종료 약0.22초, DB40표·안정된 큐 보존, 제공HTTP11파일 해시 일치 |

Core는 루트 LICENSE2파일을 URL로 제공하지 않는다. 그2개는 패키지 파일로 확인하며 HTTP는 index/connect 및 assets9개만 검사한다. Windows native의 기존 error 로그 설정 때문에 INFO 종료 로그는 없었다. SSE drain 행동을 별도로 확인했고 종료코드3을 그대로 보존했다. 이 격리 native 종료 검사를 Desktop의 모든 종료·재시작 경로 검사로 확대하지 않는다.

초기 Windows 콘솔 신호 관측과 Linux 상대asset경로/종료 관측의 도구 실패는 원시 보고서에 보존했다. 새 격리 실행이 유효한 결과이며 실패 기록을 제품의 성공 표본으로 합치지 않았다. 테스트가 소유한 DB/프로필/음원/프로세스는 정리했다.

## 메모리 목표와 남은 확인

이번 일반 재생 USS/RSS·CPU는 새로 측정하지 않았다. 마지막 전체 앱 실측은 [0.3.90 성능표](performance.ko.md)이며 Windows 독립110.81/598.94MiB, Core 포함189.23/697.76MiB다. Linux WSLg 독립257.11/769.08MiB, Core 포함348.50/862.38MiB이며 물리 GPU/DAC와 구분한다. 일반 fixture에 과대 가사가 없으므로 가사 조기 제한을 해당 수치의 절감으로 계산하지 않는다.

Android의5,000곡 예제 직렬화 크기는 Java heap·USS 절감량이 아니다. 휴대폰 설치·음질·백그라운드·USS/RSS·CPU는 사용자 보류 상태다. 물리 Linux GPU/DAC도 미검증이다. Core 포함150/600과 더 낮은140/130·550/400/300 목표 및 전체 플랫폼 계획은 계속 진행 중이다. 강제GC/메모리트리밍·음질/버퍼/샌드박스 축소는 사용하지 않았다.
