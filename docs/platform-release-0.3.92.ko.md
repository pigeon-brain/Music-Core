# 0.3.92 패키지와 적용 검증

2026-10-04. [앨범 집계·응답 및 공통 화면 로딩 최적화](performance-optimization-92.ko.md)를 포함한다.
Core·Controller 소스 수정, 패키지 검증, 실제 설치와 메모리 측정을 구분한다.

## 코드와 검증

- 앨범·디스크·선호도·권한 관련 Core 31개 검사, 실제 PostgreSQL read-only snapshot 86개
  응답 일치, 격리 HTTP A/B 각 240회를 확인했다. DB migration·의존성 변경은 없다.
- TypeScript 및 production 빌드를 통과했다. React 화면 내부의 로딩/오류 경계를
  실제 음원 재생 중 검증했다. 설정·믹스 진입과 chunk 실패 중에도 audio DOM이 유지된다.
- VERSION/Desktop 0.3.92, Android versionCode 92 / versionName 0.3.92-dev다.
  최종 Controller 24파일이 모든 패키지와 내장 Core에서 일치한다.
- Windows/Linux 내장 Core는 변경된 Python 소스로 다시 빌드했다. 91의 바이너리를
  새 버전 코드로 간주하지 않았다. 설치 의존성·Electron 런타임·sandbox 설정은 유지했다.

## 플랫폼

| 범위 | 확인 |
| --- | --- |
| Windows 설치 | 기존 설치 경로, 연결 2개·설정 해시 유지, 새 서버 연결 확인 |
| Windows 내장 Core | 임시 SQLite·생성 FLAC 등록/스캔·앨범 및 별점 정렬 API, Controller HTTP 22파일 일치 |
| Windows 종료 | 소유 콘솔 CTRL_BREAK 후 SSE 정상 EOF, 프로세스·포트 해제, SQLite integrity/독점 잠금 확인 |
| Linux Ubuntu24.04/WSLg | UID65534, renderer NoNewPrivs1/Seccomp2, 정상 창/Core 시작·HTTP 22파일, 패키지 가사 4검사, Browser.close 후 임시 프로필·프로세스 정리 |
| Android APK | 같은 개발 서명, 실제 DEX 버전92, 기본 Core URL 비어 있음, Controller 24파일 바이트 일치 |
| 운영 Core | 검증된 3개 Core 파일·VERSION·Controller만 교체. DB 40표·안정된 큐·설정·unit·의존성·migration 유지, 정상 종료·재시작·HTTP 해시 확인 |

Linux는 glibc2.38 이상이 필요하며 별도 FFmpeg를 포함하지 않는다. 이전부터 네이티브 Core가
포함된다는 안내의 Linux 패키지 README는 0.3.91 도입 버전을 유지한다. 버전 식별은 package.json과
manifest를 사용한다. Android는 휴대폰에 설치하지 않았으며 휴대폰 USS/RSS·음질·백그라운드
실기기 검증은 보류다. Linux 물리 GPU·DAC와 다른 배포판도 미검증이다.

## 성능 해석과 정리

실제 운영 92의 loopback 앨범 응답은 40회 중앙값8.48/p9510.06ms다. 서버 USS96.86/RSS110.05MiB는
재시작 직후 앨범만 예열한 20초 관측으로, 이전 장시간 운영 값과 개선율을 계산하지 않는다.
전체 재생 수치는 [성능 비교](performance.ko.md)의 버전·플랫폼·표본 범위를 따른다.

설치 확인 후 이전 Windows 앱과 동일한 중복 배포 폴더를 해시로 대조해 정리했다.
서버는 성공한 배포의 임시 stage·업로드 압축·백업과 같은 이전 Controller만 정리했고
DB 백업은 보존한다. 원시 측정 자료와 현재 실행본·사용자 설정·음악은 보존한다.
전체 플랫폼 목표가 완료됐다는 뜻은 아니다.
