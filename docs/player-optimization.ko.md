# Windows·Linux·Android 플레이어 최적화

## 2026-10-04 · 0.3.90 실제 재생과 목표

| 재생 범위 | USS / RSS 합계 / 한 코어 CPU |
|---|---:|
| Windows 독립 파일·오디오 엔진, 실제 설치본 40초 | **110.81 / 598.94MiB / 3.06%** |
| Windows 앱 + frozen 로컬 Core, 실제 설치본 40초 | **189.23 / 697.76MiB / 4.07%** |
| Linux 독립 파일·오디오 엔진, WSLg 패키지 40초 | **257.11 / 769.08MiB / 3.62%** |
| Linux 앱 + frozen 로컬 Core, WSLg 패키지 40초 | **348.50 / 862.38MiB / 4.74%** |
| Android 0.3.90-dev | 휴대폰 측정 보류 |

Windows 독립 재생은 이번 40초 관측에서 USS150/140/130MiB와 RSS600MiB를 충족했다. USS100MiB·RSS550/400/300MiB, 로컬 Core 포함150/600 및 Linux 목표는 미달이다. 이전0.3.89의 독립110.56/601.69/3.09, Core 포함194.85/705.57/3.78과 비교하면 독립 USS는 약간 늘고 RSS는 약간 줄었다. Core 포함 USS/RSS는5.62/7.80MiB 낮았고 CPU는 약간 높았다. 실행 간 변동과 공유 페이지 상주를 고려해 이 차이를 코드의 개선율로 확정하지 않는다. Core 자식의 마지막 USS74.17MiB도 전체 앱 목표와 구분한다. CPU 표는 평균이며 Windows의1초 표본 최댓값은 독립15.31%·Core 포함15.22%였다. 평균6% 미만을 항상6% 미만이라는 보장으로 쓰지 않는다.

동일180초 96kHz/24bit stereo FLAC·960px 커버·일반 창·모든 곡 화면, 30초 이상 예열 후40초, 각 모드1회다. 메모리는 전체 앱/자식 프로세스 합의 중앙값, CPU는 한 코어=100% 평균이다. CDP와 빌드 작업을 측정에서 분리하고 시작·끝 실제 비무음 출력·재생 위치 증가·오류 없음을 확인했다. Windows 첫 도구 격리 실행은 AppContainer 시작 제약으로 표본을 만들지 못했고, 일반 사용자 환경에서 앱 샌드박스·ACL 변경 없이 새 프로필로 측정했다.

Linux는 Ubuntu24.04 WSLg의 llvmpipe 소프트웨어 GPU 환경이며 물리 GPU/DAC 결과가 아니다. WSLg 호스트·컴포지터는 합계에서 제외했고 RSS 합계는 공유 페이지를 중복 센다. 소스96kHz와 임시 Pulse 출력44.1kHz를 구분한다. 샌드박스를 유지하며 nonce·실행 경로·UID·커널 시작 틱으로 전용 프로세스를 검증하고 정리했다. 초기 두 준비 실패는 각각0표본이며, 긴 전후 스냅샷 간격에서 재생 진행과 시각 차이 검증에 실패한 독립 재생40표본도 최종 수치에서 제외했다. 실패 원시 기록을 보존하고 새 프로필의 유효 실행을 사용했다. Linux 독립 재생의 이전0.3.89 USS272.33/RSS741.50MiB와 비교해 USS는 낮지만 RSS는 높았으며, RSS 절감으로 표현하지 않는다.

공통 화면은 동일 참조1,000회 보고의 메타데이터·품질·AutoDJ 직렬화를6,000→0회로 줄였다. 누적 문자열8,424,000bytes는 동시 메모리나 USS 감소량이 아니다. 직접 공급자의 선호도 캐시는 조회·수정 모두512개로 제한하고 기기 저장소에서 복원한다. SQLite Core의 PostgreSQL 지연 import는 격리3쌍에서 USS1.86MiB/RSS1.92MiB 감소를 확인했으나 전체 앱의5.62MiB 차이를 이 코드가 모두 줄였다고 주장하지 않는다. 효과가 불안정한 LocalFiles 초기화 후보는 제품에 적용하지 않았다.

Android는 실제 Media3 서비스 검사에서 종료 후5,000곡 큐 참조를 비우고 최종 위치·전체 큐·모드·이력을 새 서비스로 복원했다. 저장곡500ms 상태 보고의 고정 메타데이터 인코딩은101→1회다. 한 곡의 문자열 캐시를 보유하므로 이를 휴대폰 USS 감소로 환산하지 않는다. 집중2개 검사와 APK90 빌드·서명·Controller13개 파일 일치를 확인했으며 휴대폰 설치·메모리·CPU는 보류다.

Windows90 설치본의 기존 연결2개·설정 해시 보존과 실제 서버90의 DB40표·안정된 큐·설정·서비스 보존을 확인했다. 기존 DB migration revision은 바꾸지 않았고 의존성 설치도 없었다. 코드·패키지·설치·WSLg 확인과 Android/물리 DAC 보류를 구분하며 전체 목표는 계속 진행 중이다.

[Windows 독립 표본](measurements/2026-10-04/player-installed-files-90.json) · [Windows Core 포함](measurements/2026-10-04/player-installed-local-90.json) · [Linux 독립](measurements/2026-10-04/linux-player-files-90.json) · [Linux Core 포함](measurements/2026-10-04/linux-player-local-90.json) · [공통 경로](controller-runtime-retention.ko.md) · [Android 종료](android-core-offline-release.ko.md) · [Android 상태](android-offline-status-serialization.ko.md) · [Core DB 경계](core-postgresql-import-audit.ko.md) · [서버 적용](memory-server-deployment.ko.md).

아래 타 제품 비교표와 과거 측정은 당시의 기록으로 보존한다.

## 2026-10-04 · 0.3.89 실제 재생과 목표

| 재생 범위 | USS / RSS 합계 / 한 코어 CPU |
|---|---:|
| Windows 독립 파일·오디오 엔진, 실제 설치본 40초 | **110.56 / 601.69MiB / 3.09%** |
| Windows 앱 + frozen 로컬 Core, 실제 설치본 40초 | **194.85 / 705.57MiB / 3.78%** |
| Linux 독립 파일·오디오 엔진, WSLg 패키지 40초 | **272.33 / 741.50MiB / 3.84%** |
| Linux 앱 + frozen 로컬 Core, WSLg 패키지 40초 | **355.77 / 829.72MiB / 4.49%** |
| Android 0.3.89-dev | 휴대폰 측정 보류 |

Windows 독립 재생은 USS150/140/130MiB에 들어왔지만 RSS600MiB는 1.69MiB 초과했다. USS100MiB와 RSS550/400/300MiB, Core 포함 USS150MiB/RSS600MiB는 미달이다. 0.3.88의 독립109.97/597.71/3.13, Core 포함195.38/703.85/4.39와 비교하면 전체 메모리는 거의 같다. CPU는 한 번의 관측이며 개선율로 확정하지 않는다. 목표가 불가능하다고 단정하거나 기능을 제거하지 않았다.

동일180초 96kHz/24bit stereo FLAC·960px 커버·일반 창·모든 곡 화면에서 30초 이상 예열 후40초를 측정했다. 메모리는 전체 앱/자식 프로세스 합의 중앙값, CPU는 한 코어=100% 평균이다. 빌드 작업과 CDP를 측정에서 분리하고 시작·끝 실제 비무음 출력 및 재생 진행을 확인했다. Windows 각 모드1회, Linux 각 모드1회다. Windows 첫 독립 시도는 준비 지연으로 곡이 끝나 종료 신호 검증에 실패하여 제외했고, 새 프로필에서 다시 측정했다. Linux PID 검사는 WSL의 변동하는 부팅 시각 대신 커널 시작 틱을 사용한다.

Linux는 Ubuntu24.04 WSLg의 llvmpipe 환경이다. WSLg 호스트·컴포지터 메모리는 제외했으며 RSS 합계는 공유 페이지를 중복 센다. Pulse 임시 null sink가 협상한 실제 출력은44.1kHz였다. 96kHz 음원을 재생했으나 물리 DAC96kHz 출력이나 네이티브 Linux GPU 결과로 해석하지 않는다. 기존0.3.87 Linux 단일 시점과 새40초 측정은 조건이 달라 개선율로 비교하지 않는다. 새 패키지는 Linux native Core를 포함하며 glibc2.38 이상이 필요하다.

이번 절감은 범위를 나누어 확인했다. frozen Core의 불필요한 setuptools 시작 훅 제외는 동일 격리3쌍에서 USS4.29/RSS4.31MiB를 줄였다. 실제 Windows 재생 Core 자식은 이전80.75에서76.20MiB였으나 전체 앱 감소량으로 보장하지 않는다. 독립 공급자의 앨범 페이지를 먼저 자르면2000앨범 격리2쌍에서 USS87.74→21.89/RSS117.18→48.40MiB였다. 이 값은 대형 목록 처리 결과이며 위 한 곡 재생 전체 앱의 절감량이 아니다.

Android는 연결 해제/종료 후5000곡 큐 참조를 해제하고 저장 위치가 빈 콜백으로 덮이는 문제를 고쳤다. 실제 Media3 서비스의 큐·위치·반복·이력 복구 검사가 통과했고 APK89-dev를 빌드했다. 휴대폰 USS/RSS·CPU·물리 재생은 보류 상태다. 전체 플랫폼 목표는 계속 진행 중이다.

[Windows 독립 표본](measurements/2026-10-04/player-installed-files-89.json) · [Windows Core 포함](measurements/2026-10-04/player-installed-local-89.json) · [Linux 독립](measurements/2026-10-04/linux-player-files-89.json) · [Linux Core 포함](measurements/2026-10-04/linux-player-local-89.json) · [앨범 페이지](local-album-paging-memory.ko.md) · [frozen Core](frozen-core-packaging-memory.ko.md) · [Linux 패키지](linux-local-core-packaging.ko.md) · [Android 복구](android-direct-retention.ko.md).

아래 타 제품 비교표와 과거 측정은 당시의 기록으로 보존한다.

## 2026-10-04 · 0.3.88 실제 설치본·플랫폼 경계

| 재생 범위 | USS / RSS 합계 / 한 코어 CPU |
|---|---:|
| Windows 독립 파일·오디오 엔진, 실제 설치본 40초 | **109.97 / 597.71MiB / 3.13%** |
| Windows 앱 + frozen 로컬 Core, 실제 설치본 40초 | **195.38 / 703.85MiB / 4.39%** |
| Linux 0.3.87 WSLg 기본 정책, 재생 중 한 시점 | 257.65 / 769.64MiB / 새 CPU 미측정 |
| Android 0.3.88-dev | 휴대폰 미측정 |

Windows는 같은 180초 96kHz/24bit stereo FLAC·960px 커버·1240×822 일반 창·모든 곡 화면, 30초 워밍업 후 40초 중앙값이다. CPU는 한 코어=100% 평균이며 디버거·빌드 작업을 분리하고 시작·끝 비무음 출력을 확인했다. 원본 SHA는 이전 측정과 같다. 이번 두 모드는 각 한 번이며 정상 독립 재생은 USS150/140/130MiB·RSS600MiB에 들어왔다. USS100MiB와 RSS550/400/300MiB는 미달이며 Core 포함·Linux 목표도 미달이다. 휴대폰 목표 달성은 주장하지 않는다.

0.3.87 실제 설치본 독립 재생은 USS112.49/RSS600.43/CPU2.98였다. 이번 변화는 작고 CPU는 조금 높아졌다. 공유 working set·프로세스 실행·상주 페이지의 변동을 고려해 몇 MiB 차이를 커버 제한 코드의 절감률로 확정하지 않는다. 이전 별도 경로의 후보 RSS494.56MiB도 현재 설치본으로 사용하지 않는다. RSS 합계는 공유 페이지를 중복 센다. Linux는 30초 중앙값이 아닌 스냅샷이고 실제 드라이버가 llvmpipe라 네이티브 GPU와 구분한다.

이번 구현은 Android의 전체 큐 재직렬화·중복 커버 작업·종료 후 큐와 검색 참조를 제거했고, 공통 커버 응답을 수신 중 제한하며, Core의 알림 종료 순서를 수정했다. Android39개·Core29개·Controller 커버13개 관련 검사를 통과했다. Core·Windows·Linux·Android 패키지가 동일 Controller12개 파일을 포함한다. Windows 설치/기존 연결2개와 실제 서버 CoreServer 적용·health·40개 테이블 스키마/안정된 큐 보존을 확인했다. 새 Linux0.3.88 물리 DAC·Android 휴대폰·큰 실제 라이브러리/장시간 측정·운영 새 SSE를 유지한 systemd stop은 별도 미완료다.

[독립 설치본 표본](measurements/2026-10-04/player-installed-files-88.json) · [Core 포함 설치본 표본](measurements/2026-10-04/player-installed-local-88.json) · [Android](android-player-retention.ko.md) · [Linux 원인 분해](linux-renderer-memory.ko.md) · [커버](artwork-response-memory.ko.md) · [서버 적용](memory-server-deployment.ko.md).

## 2026-10-04 · 0.3.87 메모리 검토

**0.3.87 Windows 설치본 독립 재생: USS112.49MiB / RSS 합계600.43MiB / CPU2.98%.** USS150/140/130MiB는 충족하지만 RSS600MiB는 엄밀히0.43MiB 초과하며 RSS550/400/300MiB는 미달이다. 아래 후보의 RSS494.56MiB를 설치본 결과로 사용하지 않는다. 같은 설치 경로의 기존 독립 재생 USS112.95/RSS603.58/CPU3.49와 비교하면 USS·RSS 변화는 작다. 큰 라이브러리·장시간 결과로 일반화하지 않는다.

| 실제 재생 범위 | 수정 전 USS / RSS 합계 / CPU | 0.3.87 후보 USS / RSS 합계 / CPU |
|---|---:|---:|
| Windows 독립 파일·오디오 엔진 포함, 2회 | 112.95 / 603.58MiB / 3.49% | 111.06 / 494.56MiB / 2.79% |
| Windows 앱 + frozen 로컬 Core, 1회 | 197.01 / 714.08MiB / 4.18% | 200.58 / 607.25MiB / 3.62% |
| Linux 0.3.86 기본 합성, WSLg null sink | 비교 기준 없음 | 243.31 / 627.06MiB / 3.92% |
| Android 0.3.87 | 실기기 미측정 | 실기기 미측정 |

메모리는 MiB, CPU는 한 코어=100%다. 독립 재생도 엔진을 포함하며 Core가 중복으로 실행되는 모드와 구분한다. 후보 독립 재생은 USS 150/140/130MiB 및 RSS 600/550MiB 안에 들어왔다. USS 100MiB·RSS 400/300MiB는 미달이다. 로컬 Core 포함 USS 150MiB·RSS 600MiB와 Linux 목표는 미달이다. Android 목표를 달성했다고 보고하지 않는다.

Windows는 생성한 동일 180초 96kHz/24bit FLAC·960px 커버·1240×822 일반 창·모든 곡 화면에서 30초 워밍업 후 40초 측정했다. 메모리는 전체 자식 프로세스 합의 중앙값, CPU는 평균이며 CDP를 분리하고 시작·종료에 실제 비무음 출력 신호를 확인했다. 독립 재생은 기존 설치본 두 번과 별도 경로의 후보본 두 번, Core 포함은 각각 한 번이다. 후보 독립 실행별 USS 111.20/110.49MiB, RSS 495.63/491.56MiB, CPU 2.22/3.36%다. 이 차이를 숨기거나 가장 좋은 실행만 최종값으로 선택하지 않는다.

RSS 합계는 공유 DLL/Chromium 페이지를 여러 프로세스에서 중복 센다. 후보 실행의 main·GPU·network 공유 working set이 기존본보다 작지만 USS 차이는 작다. 별도 설치 경로·OS 페이지 상주·워밍업에 따른 변동을 코드 절감과 분리할 수 없어 RSS 약108MiB 차이를 이번 코드가 독점적으로 줄였다고 주장하지 않는다. CPU의 실행 간 편차도 남아 있다. 설치 후 재생과 큰 실제 라이브러리·장시간 메모리는 별도 범위다.

### 실제 설치본 확인

표준 설치 절차로 Windows0.3.87을 적용하고 기존 연결2개·설정 파일 해시·정상 연결을 확인했다. 설치본과 후보 전체 파일 해시가 같으며 구버전/중복빌드1.77GB를 정리했다. 실제 설치 경로의 추가40초 측정은 **USS 112.49MiB / RSS 합계 600.43MiB / CPU 2.98%**였다. 동일96kHz/24bit 생성 음원·일반 창·모든 곡 화면·30초 워밍업·디버거 분리·비무음 출력 신호 조건이다. [설치본 표본](measurements/2026-10-04/player-installed-files-87.json).

설치 후보의 RSS 수치를 실제 설치 경로와 구분한다. 공유 working set과 실행 간 변동으로 후보에서 관측한 RSS 감소폭을 설치 후 보장값으로 해석하지 않는다. 큰 실제 라이브러리·장시간 측정은 미완료다.

0.3.87 배포 당시 서버는 적용 전 종료 timeout으로 중단 후 원래 코드로 복구했다. 0.3.88에서는 새 종료 경로와 최적화를 적용했으며 [서버 검증 기록](memory-server-deployment.ko.md)에 원인 범위와 복구를 기록한다. 네 플랫폼0.3.87 배포물과 최신코드 준비는 서버 적용과 별도다.

### 이번에 바꾼 부분

- 공통 Controller: 미니 창에서 큰 앨범 목록·상세·가사 구성과 구독을 해제한다. 펼칠 때 다시 연결하며 가사 팝업은 열었을 때만 읽는다. 기본/커버/스크롤 세 장면 전환은 기존 DOM과 요청을 유지한다.
- Windows·Linux 외부 서버: 전체 raw 응답 사본을 피하는 점진 UTF-8 디코딩, 기존 문자 제한과 byte 상한·취소·reader 해제를 유지한다.
- Android: 최대16MiB JSON 응답의 불필요한 전체 byte 사본을 제거하고, 오프라인 알림 이미지는 최대8MiB 원본을 메모리에 통째로 올리지 않고 같은 읽기 전용 descriptor에서 샘플링한다. 512px/JPEG256KiB 커버·4MiB 오디오 버퍼·gapless·큐/이력 복구 계약은 유지한다.
- Core: HTTPX·Pillow·Fernet는 실제 기능 첫 사용 때 읽는다. 빈 소스 Core 3회에서 USS 4.05MiB·RSS 5.46MiB 감소했으나 전체 앱 절감량으로 바꾸어 해석하지 않는다. frozen Core 마지막 snapshot USS는 약83.91→80.03MiB였고 전체 Core 모드 중앙값은 오히려 늘었다.

Windows 소프트웨어 합성·네이티브 파일 로더·Ajv 사전 컴파일·Android4MiB 버퍼는 이전0.3.76 변경이다. 이번 수정의 새 효과로 다시 계산하지 않는다. Linux 소프트웨어 합성은 RSS가 약113MiB 늘어 기본값 변경을 적용하지 않았다. 강제 GC·working-set trim·샌드박스 해제·음질 축소·기능 삭제를 하지 않았다.

### 검증 경계

Controller TypeScript/빌드와 lifecycle browser fixture, 실제 Windows 세 배치·미니 구성 해제·큐 패널·일시정지/재개/탐색을 확인했다. Desktop 응답8개 및 연결/인증7개, Android JVM/Robolectric23개와 APK 빌드, Core 관련39개 검사 통과. 실제 Linux 바이너리0.3.86은 비무음 PCM·재생 진행·탐색·일시정지/재개를 확인했지만 WSLg 임시 null sink이므로 물리 DAC 검증이 아니다. 새 Linux0.3.87은 공통 번들/패키지 해시 검증이며 RSS/USS 재측정과 실기기 검증은 아직 아니다. Android 휴대폰·알림 전달·절전·DAC·장시간 재생 검증은 보류 상태다. 전체 플랫폼 목표는 계속 진행 중이다.

[개인정보를 제거한 수치와 표본](measurements/2026-10-04/player-summary-87.json) · [참고 코드와 적용 이유](reference-review.ko.md) · [Android](android-memory-allocations.ko.md) · [Linux](linux-memory-audit.ko.md) · [Core import](core-startup-import-memory.ko.md).

## Windows 플레이어 · 0.3.76

| 실제 재생 범위 | USS 0.3.75 → 0.3.76 | CPU 전 → 후 | USS 변화 |
|---|---:|---:|---:|
| 독립 파일 재생: 목록·태그·오디오 엔진 포함 | 198.59 → **116.33MiB** | 2.63 → **2.37%** | **41.4% 감소** |
| 앱 + 로컬 Core 서버 전체 | 284.71 → **196.01MiB** | 3.95 → **3.89%** | **31.2% 감소** |

**독립 파일 재생도 엔진을 포함한 전체 합계**다. 로컬 Core 모드는 Python HTTP 서버·DB 기능을 추가로 실행한다. MusicBee의 기존 **78.06MiB / 3.21%**에는 아직 못 미친다. 100MiB 미만은 미달이며, 로컬 Core를 포함한 전체 150MiB 목표도 미달이다.

96kHz/24bit 스테레오 FLAC 1곡(180초, 63,932,737bytes)·960px 커버·같은 일반 창(1240×822)·모든 곡 화면. 격리된 프로필에서 30초 재생 후 40초 측정, 디버거 분리. 독립 재생 최종본은 실행 간 편차 확인을 위해 2회(80표본), 나머지는 1회(40표본)다. 최종 독립 재생의 실행별 USS는 **122.32/108.76MiB**, CPU **1.99/2.75%**다. 메모리는 전체 자식 프로세스 합의 중앙값, CPU는 **1코어=100% 평균**. 측정 시작·종료에 실제 출력 신호를 확인했다. 외부 서버는 포함하지 않으며 로컬 Core 행은 서버 프로세스도 포함한다.

이번 전후는 같은 파일·같은 조건이다. 과거 199.99/291.56MiB와 MusicBee 등 타 제품 값은 다른 파일·측정 구간의 기록이므로 이번 CPU 개선율에 섞지 않는다. Android 실기기 USS·CPU는 연결된 기기가 없어 미측정이다.

### 무엇을 줄였나

- Windows GPU 프로세스 USS 약 **101→15MiB**: 소프트웨어 화면 합성 적용. 오디오 디코딩·샘플레이트·비트 깊이는 유지한다.
- 연결 설정의 Ajv 검증기를 빌드 때 생성해 실행 중 스키마 컴파일러를 제거. 원자적 저장·백업 복구·암호화 필드는 유지한다.
- 태그·내장 커버 파서는 작업 중에만 단일 Worker로 실행하고 1초 유휴 후 종료한다.
- 파일 Range와 길이 헤더 누락을 수정했다. 음원을 JavaScript로 중계하지 않는 네이티브 파일 로더에 206 응답을 붙여 탐색이 0초로 돌아가던 문제를 해결했다.
- Android Core/직접 재생의 압축 오디오 target을 **12.5→4MiB**, 최대 버퍼 시간을 **50→15초**로 변경했다. 앱 전체 4MiB라는 의미는 아니다.

### 검사와 한계

연결 저장·복구/파서 수명 12개, 파일 Range·취소·오프라인 캐시·계정 경계 4개 검사 통과. 실제 Windows 창에서 일시정지·재개, 90초 탐색, 100곡 스크롤, 커버 확대·닫기와 Range 본문 바이트 일치를 확인했다. 이퀄라이저를 켠 실제 출력 신호도 확인했다. Android는 실제 Media3 allocator로 파일/HTTP 버퍼 상한을 검사하고 APK를 빌드했다. 휴대폰 재생·배터리는 검증하지 않았다.

저메모리 Chromium 모드는 추가 실험에서 개선이 재현되지 않아 제외했다. 단일 프로세스 모드·샌드박스 해제·강제 working-set 비우기는 사용하지 않았다. 이 수치는 한 곡 재생 구간이며 대형 라이브러리나 장시간 최대치가 아니다.

[전 파일 재생](measurements/2026-10-03/player-before-files-75.json) · [후 파일 재생 합산](measurements/2026-10-03/player-final-files-summary-76.json) · [후 1회](measurements/2026-10-03/player-final-files-76.json) · [후 2회](measurements/2026-10-03/player-final-repeat-files-76.json) · [전 로컬 Core](measurements/2026-10-03/player-before-local-75.json) · [후 로컬 Core](measurements/2026-10-03/player-final-local-76.json) · [화면 검사](measurements/2026-10-03/player-ui-76.json) · [이전 0.3.74](measurements/2026-10-03/player-remeasure-0.3.74.json).

## 이전 0.3.74 수정 기록


2026-10-03. Windows 설치·시작·기존 연결 2개 보존 확인. Android 0.3.74-dev APK 빌드 완료, 휴대폰 설치·실제 재생 검증은 보류 상태다.

## 원인과 수정

| 범위 | 확인한 낭비 | 적용 |
|---|---|---|
| 공통 화면 | 재생 위치 보고가 루트 상태를 바꿔 음악 목록까지 갱신 | 위치는 작은 재생 시계에서 읽고 곡·큐·재생 상태·출력 변경만 루트에 전달 |
| 직접 연결 | 명령 결과 128개가 각각 전체 큐를 붙잡음 | 작은 명령 receipt만 보관. 재시도는 최신 큐와 기존 처리 결과 반환 |
| 직접 연결 | 100곡의 좋아요·별점·태그·청취 정보 조회에 IndexedDB 트랜잭션 최대 300개 | 계정 범위를 유지한 한 트랜잭션으로 묶음 |
| 커버 | 이미지마다 관찰 객체를 만들고 사용이 끝난 이미지가 다음 요청까지 남음 | 관찰 객체 공유, 숨긴 화면의 참조 해제, 유휴 20초 후 퇴출 |
| Windows 파일 재생 | 같은 폴더 커버를 곡마다 다시 디코딩 | 파일 변경 정보·크기별 작은 JPEG 재사용. 32개/4MiB 상한, 원본 Bitmap 보관 안 함 |
| Android 직접 연결 | 재생·일시정지에도 전체 큐 JSON 전송 | 네이티브에서 적용을 확인한 큐 버전만 재사용. 서비스 재시작·실패·큐 변경 때 전체 재전송 |
| Android 직접 연결 | 진행 위치 저장 때 전체 큐 반복 직렬화 | 큐/제어 변경 때 전체 저장, 진행 중에는 10초 간격 위치만 저장 |
| Android Media3 | 500ms마다 컨트롤 상태 갱신, getState에서 전체 UID 검사·타임라인 재생성 | 이벤트로 컨트롤 갱신, 큐가 바뀔 때만 타임라인 생성, UID 인덱스 재사용 |
| 화면 비활성 | 숨긴 화면의 진행 시계와 Android UI 상태 조회 계속 실행 | 숨김/최소화 중 화면 작업 중지, 복귀 즉시 갱신. 오디오 서비스와 연결 만료 감시는 유지 |

공통 커버 캐시의 비활성 이미지 한도: 압축 바이트 **8→4MiB**, RGBA 추정 **24→8MiB**, 항목 **64→32개**. 표시 중인 커버는 보호하므로 앱 전체 메모리 상한이 아니다. 음원 버퍼·디코더·샘플레이트·비트 깊이는 바꾸지 않았다.

## 변경 경로 확인

- 5,000곡 테스트 큐: Android 전체 JSON **1,467,530bytes**, 같은 큐의 재생 명령 **864bytes**. 약 **99.94% 감소**이며 실제 통신 지연/전체 CPU 측정은 아니다.
- 재생 중 연속 위치 보고는 목록 표시 변경으로 판단하지 않음. 곡·seek·정지·큐·메타데이터와 일시정지 위치 보정은 갱신.
- 5,000곡 Media3 상태를 100회 만들 때 같은 Timeline 객체 유지. 선택 곡 메타데이터와 순서 변경은 반영.
- 같은 커버 20회 요청 시 디코딩 1회. 원본 크기·화면 비율, 용량 제한 검사 통과.
- 큐 삭제 후 과거 명령 재시도가 삭제 전 큐를 되살리지 않는 검사 통과. 전송 중 최신 명령 합치기·실패 후 전체 재전송·빈 큐 전달 검사 통과.

관련 검사: 공통 플레이어/직접 연결/캐시/되돌리기/기존 재생 검사 통과, TypeScript·Vite 성공. Windows 커버·작업표시줄 검사 5개, Android 타임라인·큐 동기화·저널 검사 7개 통과. Windows 설치 기록은 `output/windows-release-0.3.74-installed.json`, Android 결과는 `platforms/android/app/build/test-results/testDebugUnitTest/`에 있다.

## 배포와 측정 구분

- Windows: **0.3.74 설치 완료**, 시작 연결 확인. 구버전·중복 패키지 약 1.13GB 정리, 오류 0. 설치 크기는 563,738,900bytes로 Chromium 런타임은 동일하다.
- Android: **0.3.74-dev / versionCode 74** APK 빌드. `platforms/android/app/build/outputs/apk/debug/app-debug.apk`.
- Windows 실제 재생 재측정: 앱+로컬 Core **USS 280.38MiB / RSS 857.73MiB / CPU 5.28%**, 독립 파일 재생 **USS 201.24MiB / RSS 758.37MiB / CPU 4.85%**. 이전 USS는 291.56/199.99MiB, CPU는 3.99/2.74%였다. 로컬 모드 USS만 3.8% 줄었고 독립 재생 메모리는 거의 같으며 CPU는 증가했다. [전체 표본](measurements/2026-10-03/player-remeasure-0.3.74.json).
- 이전과 해시가 같은 96kHz/24bit FLAC·일반 창·모든 곡 화면에서 10초 예열, 모드별 20초×2회. 전체 80표본 오디오 신호 확인. 메모리 중앙값·CPU 평균(1코어=100%). 큐/커버의 구현 검사 수치를 전체 RAM 절감으로 해석하지 않는다. Android 휴대폰은 미측정.

[성능 비교](performance.ko.md) · [참고한 실제 구현](reference-review.ko.md)
