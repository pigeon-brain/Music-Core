# Linux 로컬 Core 빌드와 격리 검증 / 0.3.89

2026-10-04. Ubuntu 24.04.5 x86_64 / WSL2에서 실제 Linux Core ELF를 만들고 기능을 검사했다. 이 문서의 범위는 Core 실행 파일과 패키징 경계다. Electron 전체 앱의 재생·메모리·설치 결과와 물리 DAC 검증은 별도다.

## 빌드 경계

`build-local-core.py`는 기존 기본값을 유지하면서 `--dist-dir`, `--work-dir`, `--spec-dir`, `--snapshot-dir`를 받는다. snapshot은 프로젝트 `.local`의 새 하위 디렉터리여야 하며 종료 때 삭제된다. Linux와 Windows의 동시 빌드가 서로의 출력·분석 파일·Controller snapshot을 덮어쓰지 않도록 분리했다.

`package.cjs linux --local-core-dir=...`는 별도 Linux ELF 디렉터리를 사용한다. 기존 source `native/core`를 패키징에서 제외하고 검증한 Linux Core 전체를 결과 폴더로 복사한다. Windows Core 디렉터리를 교체하지 않는다. 옵션을 생략한 기존 Linux 독립 플레이어 패키징과 Windows 경로는 유지된다.

빌드에 사용한 Python은 작업 경로에 따로 준비한 CPython 3.13.11이다. `unicodedata` 15.1.0을 확인하여 현재 Windows Core와 같은 문자열 정규화 버전을 사용했다. 기존 Linux Python 3.11의 Unicode 14로 조용히 바꾸지 않았다. apt·전역 pip·운영 서비스·실제 서버·사용자 DB를 변경하지 않았다.

현재 `requirements.lock`과 cryptography 49.0.0, PyInstaller 6.20.0, hooks-contrib 2026.8을 사용했다. 새 venv의 라이브러리는 실제 Linux wheel이며 Windows DLL을 가져오지 않았다. Frozen PYZ의 setuptools/`_distutils_hack` 모듈은 0개이고 setuptools 시작 훅도 없다. CoreServer·Fernet·Pillow worker는 포함한다. [제외 근거와 Windows 측정 경계](frozen-core-packaging-memory.ko.md)를 따른다.

Core source와 공통 Controller의 파일 SHA-256을 빌드 전후·기능 검사 후 비교해 동일함을 확인했다. Controller는 기존 최종 번들을 복사했으며 별도 Linux 화면 구현은 만들지 않았다.

## 실제 ELF의 기능 검사

새 임시 프로필, 생성한 WAV·900×700 PNG, loopback의 가짜 OpenSubsonic HTTP 서버만 사용했다.

- 실제 ELF 시작·health/status·빈 catalog, desktop 폴더 승인 권한, 로컬 스캔과 catalog 조회.
- 로컬 원본 Range 본문 바이트 일치·HEAD, 실제 frozen Pillow 작업자의 커버 변환.
- 실제 HTTP 원격 등록·스캔·원본 Range·커버·가사. SQLite에 저장한 source credential을 같은 도메인 키의 표준 Fernet로 복호화해 확인.
- 사용자 재생목록 preview/copy/link·갱신·소유자 격리. 별도 playlist credential 도메인도 표준 Fernet로 확인.
- SIGTERM 이후 CoreServer 종료, 작업자 종료와 임시 프로필 정리.
- 실제 ELF의 `--artwork-worker`를 기존 Renderer 계약으로 사용해 재사용·강제 종료 후 복구·32개 후 재활용·유휴 종료 확인.

검사 앱·가짜 서버·작업자·분석 프로세스와 임시 DB/음악은 정리했다. 설치된 음악 앱과 실제 서버는 검사 대상으로 사용하지 않았다.

## Native 라이선스와 배포판 제한

사용한 managed Python은 [python-build-standalone 20260127](https://github.com/astral-sh/python-build-standalone/releases/tag/20260127)의 CPython 3.13.11이다. install-only 파일에는 전체 native 고지가 없으므로 같은 release의 `cpython-3.13.11+20260127-x86_64-unknown-linux-gnu-pgo+lto-full.tar.zst`에서 `PYTHON.json`과 native 라이선스 19개를 추출했다. GitHub의 asset SHA-256 `0e811987914ada3cf155ce2a279c7ccf6f095b12c1f684019ae5a73849514999`과 일치함을 확인한 뒤 분석용 전체 archive를 삭제했다. 고정 커밋 `e2fd960277ce9541dea04c17cb4fc2e51165b5d8`의 [배포 구조](https://github.com/astral-sh/python-build-standalone/blob/e2fd960277ce9541dea04c17cb4fc2e51165b5d8/docs/distributions.rst)와 [실행·라이선스 설명](https://github.com/astral-sh/python-build-standalone/blob/e2fd960277ce9541dea04c17cb4fc2e51165b5d8/docs/running.rst)을 읽어 라이브러리별 metadata·license archive 계약을 확인했다.

패키지별 license 파일과 Python LICENSE를 유지하고, 실제 포함한 GNU libgcc/libstdc++·시스템 zlib의 Ubuntu copyright 고지, OS glibc 고지와 참조하는 GPL/LGPL 전문을 함께 보존했다. OS glibc 자체를 번들에 넣지는 않았다.

중복 symlink를 동일 바이트 파일로 펼친 cross-host 패키징용 export는 **252파일·131,117,129bytes**다. 이는 설치 디스크 용량이며 실행 메모리가 아니다. 원본 symlink는 작업 중간 dist에서만 사용했다.

중복 내용을 제외한 실제 ELF 56개를 `readelf --version-info`로 검사했다. 요구 GLIBC 심볼의 최댓값은 **2.38**이며, 제한 파일은 포함된 `libstdc++.so.6`다. Python 자체의 오래된 libc 기준만 근거로 다른 배포판 호환을 주장하지 않는다. 현재 기능 검증 환경은 Ubuntu 24.04.5 / WSL2이며 Ubuntu 22.04·다른 배포판·네이티브 Wayland·물리 DAC는 미검증이다.

현재 WSL에는 외부 `ffmpeg` 실행 파일이 없다. 이 검사는 원본 재생 경로를 확인했으며 Core transcoding·DSP 출력 검사를 완료했다고 표현하지 않는다. 오디오 버퍼·음질·복구 계약을 줄여 메모리 값을 맞추지 않았다.

## 패키징 이후 실제 재생 측정

동일 export 252파일의 목록·크기·SHA-256이 Linux Electron 패키지의 Core와 일치함을 확인했다. 실제 패키지의 원본 재생 중 40초간 측정한 전체 앱 수치는 다음과 같다.

| 범위 | USS | RSS | PSS | 한 코어 기준 CPU |
| --- | ---: | ---: | ---: | ---: |
| [독립 파일 플레이어](measurements/2026-10-04/linux-player-files-89.json) | 272.33MiB | 741.50MiB | 397.90MiB | 3.84% |
| [로컬 Core 포함](measurements/2026-10-04/linux-player-local-89.json) | 355.77MiB | 829.72MiB | 479.58MiB | 4.49% |

환경은 Ubuntu 24.04 WSL2/WSLg의 llvmpipe이며 앱 프로세스만 집계했다. WSLg compositor·오디오 host는 제외한다. 측정 시작과 끝에서 재생을 확인했고 검사 앱과 임시 Pulse sink는 종료·삭제했다. 이 결과를 네이티브 Linux 데스크톱·물리 DAC의 검증값이나 메모리 목표 달성으로 표현하지 않는다.

개인 경로가 들어갈 수 있는 원시 build/function/ELF/PYZ 보고서·export SHA-256 manifest는 Git에서 제외된 `.local/linux-core-89`에 보존한다. export 252파일의 SHA-256과 실행 중인 owned 프로세스가 없음을 확인한 뒤 중복 dist·work·cache·분석 도구와 일회성 진단 스크립트 약 220.94MiB를 정리했다. export·라이선스·보고서·필요한 Python/venv는 유지한다. 정리 보고서는 `.local/linux-core-89/cleanup-report.json`이다.
