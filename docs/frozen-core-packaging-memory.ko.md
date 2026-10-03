# frozen Core의 빌드 도구 시작 import 제거

2026-10-04. 아래 격리 검사로 확인한 제외 옵션을 정식 0.3.89 Windows Core 빌드와 설치본에 적용했고, 같은 옵션으로 Linux Core ELF도 빌드했다. 격리 검사의 절감량과 설치된 전체 앱의 실제 재생 측정은 구분한다.

## 확인한 코드와 적용

PyInstaller 6.20.0, 고정 커밋 `8a6172796b56aa428980c3628663ba08e77ad81e`의 실제 소스를 읽었다.

- [pyimod01_archive.py](https://github.com/pyinstaller/pyinstaller/blob/8a6172796b56aa428980c3628663ba08e77ad81e/PyInstaller/loader/pyimod01_archive.py): PYZ의 모듈 목록은 시작 때 읽지만 코드 본문은 해당 import마다 압축을 풀고 읽는다. 모듈을 패키지에 수집했다는 이유로 모두 실행되는 것은 아니다. 0.3.88 설치본 PYZ는 1,828개 항목이며 Python 객체로 계산한 TOC 크기는 약 0.42MiB다. 이 목록만 줄여 수십 MiB를 절감한다고 주장할 근거는 없었다.
- [pyimod02_importers.py](https://github.com/pyinstaller/pyinstaller/blob/8a6172796b56aa428980c3628663ba08e77ad81e/PyInstaller/loader/pyimod02_importers.py): 모듈별 loader와 filesystem fallback을 제공한다. 이 동작을 바꾸거나 제품에 monkeypatch를 넣지 않았다.
- [pyi_rth_setuptools.py](https://github.com/pyinstaller/pyinstaller/blob/8a6172796b56aa428980c3628663ba08e77ad81e/PyInstaller/hooks/rthooks/pyi_rth_setuptools.py): distutils 호환을 위해 시작 때 `setuptools`를 import한다. 설치된 훅의 SHA-256은 고정 커밋 원본과 같다. Core와 실제 사용하는 HTTPX·Pillow·Mutagen·cryptography·psycopg 코드에서 setuptools 의존 호출을 찾지 못했다. SQLAlchemy의 `PluginLoader`는 `importlib.metadata.entry_points()`를 사용한다.

Uvicorn 0.54.0, 고정 커밋 `3eb9a9ab9af69005c687728097461c1fd2a95db9`의 [HTTP 선택](https://github.com/Kludex/uvicorn/blob/3eb9a9ab9af69005c687728097461c1fd2a95db9/uvicorn/protocols/http/auto.py)과 [WebSocket 선택](https://github.com/Kludex/uvicorn/blob/3eb9a9ab9af69005c687728097461c1fd2a95db9/uvicorn/protocols/websockets/auto.py)도 확인했다. 현재 환경은 h11·WebSocket 없음으로 선택되며, 프로토콜 기능이나 자동 선택을 바꿔 얻는 큰 절감 근거는 없었다.

`platforms/desktop/build-local-core.py`에 `setuptools`와 `_distutils_hack`의 PyInstaller 제외만 추가했다. Python/DB/HTTP 프레임워크, cryptography/OpenSSL·Pillow decoder, 오디오 버퍼·음질·기능·복구 정책은 유지한다. 라이선스 수집은 빌드 환경의 기존 metadata를 계속 읽는다. 새 의존성이나 외부 코드를 제품에 편입하지 않았다.

## 격리 측정

사용자 DB·음악·서버 연결을 사용하지 않았다. 각 모드는 새 프로세스 3개, 빈 임시 desktop Core 프로필, 실제 health·status·catalog HTTP 요청 후 5초 대기와 5개 메모리 표본을 사용했다. 강제 GC·working-set trim은 사용하지 않았다. CPU·음악 재생은 이 검사의 범위가 아니다.

| 범위 | USS 중앙값 | RSS 중앙값 |
| --- | ---: | ---: |
| 소스 desktop Core | 67.520MiB | 89.855MiB |
| 0.3.88 설치본 frozen Core | 73.004MiB | 95.977MiB |
| 같은 설치본을 재구성한 대조 실행본 | 72.910MiB | 95.879MiB |
| setuptools 시작 훅·조회 항목을 제거한 임시 실행본 | 68.621MiB | 91.566MiB |

재구성 대조군 대비 **USS 4.289MiB·RSS 4.313MiB 감소**다. 원래 exe의 bootloader와 모듈 payload를 사용했고 두 임시 실행본은 같은 읽기 전용 DLL 트리를 공유했다. 후보에서는 setuptools 시작 훅과 setuptools/`_distutils_hack` 151개 PYZ 조회 항목을 제거했다. 새 전체 앱이나 배포 패키지를 빌드하지 않았다. 압축 payload의 미사용 데이터 자체는 남아 있으므로 디스크 크기 절감 검사도 아니다.

소스와 frozen의 차이 전체를 로더 낭비로 단정하지 않는다. DLL 경로·공유 페이지·번들 환경의 차이가 남는다.

## 정식 0.3.89 적용과 실제 재생 측정

설치된 Windows 0.3.89의 실제 원본 재생을 30초 예열 후 40초간 측정했다. 마지막 Core 자식 프로세스의 USS는 **76.20MiB**로, 0.3.88의 **80.75MiB**보다 약 **4.55MiB** 작았다. 이는 해당 표본의 관찰값이며 모든 실행에서 같은 절감량을 보장하지 않는다.

전체 Core 포함 앱은 USS **194.85MiB**, RSS **705.57MiB**, 한 코어 기준 CPU **3.78%**였다. 0.3.88의 USS 195.38MiB·RSS 703.85MiB와 전체 규모는 거의 같았고 다른 프로세스의 변동도 포함한다. Core 자식의 감소를 전체 앱의 4.55MiB 감소로 표현하지 않는다. [설치본 전체 측정](measurements/2026-10-04/player-installed-local-89.json)과 [플레이어 최적화 현황](player-optimization.ko.md)에 측정 범위를 남겼다.

정식 Windows PYZ와 Linux PYZ 모두 setuptools/`_distutils_hack` 항목과 setuptools 시작 훅이 없다. Linux ELF의 실제 HTTP·암호화·Pillow 작업자 검사는 통과했다. [Linux 빌드·라이선스·glibc 범위](linux-local-core-packaging.ko.md)를 따른다.

## 기능과 빌드 경계 확인

후보 frozen archive에서 setuptools 모듈과 filesystem fallback을 모두 사용할 수 없게 한 뒤 기존 검사의 요청·응답·저장·실패 동작을 실행했다. Core 모듈은 frozen 디렉터리에서 읽었고 소스의 PYTHONPATH를 제공하지 않았다. 진단에만 `wave`, FastAPI·Starlette의 TestClient 3개 모듈을 추가했다. 제품 모듈은 기존 설치본 것을 사용했다.

- 빈 Core health·status·catalog 응답.
- 원격 등록·스캔·암호화 저장·계정별 상태 격리.
- 원격 재생목록 preview/copy의 순서·소유자·중복 요청 처리.
- 별도 playlist credential 암호화, 자동 pull·로컬 수정 충돌·중지·연결 해제.
- 원격 커버·가사·ETag 캐시·비활성화·권한 오류.
- 실제 frozen Pillow 작업자의 변환·재사용·강제 종료 후 복구·32개 후 재활용·유휴 종료.

같은 hidden import와 제외 옵션으로 **PyInstaller Analysis만** 수행했다. 수집된 setuptools/`_distutils_hack` 모듈은 0개이며 `pyi_rth_setuptools`도 없었다. inspect·pkgutil·multiprocessing·cryptography OpenSSL 훅은 유지된다. 분석 중간 파일과 owned 프로세스·임시 프로필·실행본은 정리했다.

원시 격리 결과는 Git에서 제외된 `.local/frozen-core-{audit,setuptools,functional,build-analysis,upstream}-89.json`에 보관한다. 이 변경으로 전체 앱 USS 150/140/130MiB 또는 RSS 목표를 달성했다고 표현하지 않는다.
