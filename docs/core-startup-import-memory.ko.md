# Core의 선택 기능 import와 초기 메모리

2026-10-04 소스 프로세스 검사다. 설치된 Windows 실행본·PyInstaller 묶음·음악 재생 중 전체 앱의 절감량으로 해석하지 않는다.

## 실제로 읽은 기준 구현

- FastAPI 0.141.1, MIT, 고정 커밋 `95f8322ee1dcda7ceace7b1c4f6c9915b36d748f`의 [routing.py](https://github.com/fastapi/fastapi/blob/95f8322ee1dcda7ceace7b1c4f6c9915b36d748f/fastapi/routing.py): 라우트마다 dependency·요청 body field·응답 model field를 구성한다. 설치된 같은 버전의 `_compat/v2.py`도 읽어 Pydantic TypeAdapter 초기화를 확인했다. 검증 모델·라우트 생성을 줄이는 변경은 적용하지 않았다.
- Pillow 12.3.0, HPND, 고정 커밋 `bb1d8e8ab8d29048624d96e3ee53cecf7c13d13d`의 [Image.py](https://github.com/python-pillow/Pillow/blob/bb1d8e8ab8d29048624d96e3ee53cecf7c13d13d/src/PIL/Image.py): Image import에서 `_imaging` 확장을 읽으며, 이미지 열기·저장 시 `preinit()`/`init()`가 필요한 형식 드라이버를 읽는다. 기존 라이브러리의 디코더·EXIF·크기 제한을 그대로 사용하고, HTTP 프로세스는 실제 자체 변환이 필요할 때만 Pillow를 import한다. 통상 변환은 기존 재활용 artwork worker에서 수행한다.
- cryptography 49.0.0, Apache-2.0 또는 BSD-3-Clause, 고정 커밋 `e300bbe2f1bec75e5ee7e0ab7b196958831b3db6`의 [fernet.py](https://github.com/pyca/cryptography/blob/e300bbe2f1bec75e5ee7e0ab7b196958831b3db6/src/cryptography/fernet.py): import에서 암호·해시·HMAC 구현을 읽고, Fernet 초기화는 URL-safe base64 키를 디코딩하여 32바이트인지 검사한다. Core의 두 credential 서비스는 시작 때 같은 SHA-256 도메인 분리로 항상 32바이트 키를 만든다. Cipher 생성만 첫 암호화/복호화 시점으로 옮겼다. 등록·갱신 요청은 저장 전에 같은 검증과 암호화를 수행한다. 토큰 형식·키·암호화 알고리즘은 바꾸지 않았다.
- HTTPX 0.28.1, BSD-3-Clause, 고정 커밋 `26d48e0634e6ee9cdc0533996db289ce4b430177`의 [__init__.py](https://github.com/encode/httpx/blob/26d48e0634e6ee9cdc0533996db289ce4b430177/httpx/__init__.py): 패키지 import에서 client·transport·인증·URL 구현을 읽는다. 실제 원격 조회·스트림·오프라인 준비·소개 갱신 함수에서 라이브러리를 import하도록 옮겼다. HTTP 오류 처리·시간 제한·리다이렉트·권한 계약은 그대로 사용한다.

참고 소스는 HTTPS로 메모리에서 읽었다. 외부 소스 복사본이나 코드를 제품에 편입하지 않았다. 새 의존성·동적 module proxy·프레임워크 monkeypatch를 제품에 추가하지 않았다.

## 측정 범위

각 상태마다 새 Python 프로세스 3개를 순서대로 실행했다. 빈 임시 SQLite DB, 동일한 Settings, 전체 `create_app()`와 lifespan을 사용했다. 강제 GC·working-set trim·캐시 비활성화는 사용하지 않았다. 변경 전에는 원격 HTTPX·Pillow·두 credential 서비스의 Fernet가 모두 import되었다. 변경 후에는 세 가지가 로컬 초기화 동안 모두 미로딩 상태였다.

| 빈 Core lifespan | 변경 전 중앙값 | 변경 후 중앙값 | 차이 |
| --- | ---: | ---: | ---: |
| USS | 69.773 MiB | 65.723 MiB | 4.050 MiB |
| RSS | 93.184 MiB | 87.727 MiB | 5.457 MiB |

프로세스 초기화·공유 페이지 상태로 인한 변동이 있으므로 이 수치는 해당 로컬 소스 검사 범위다. 원격 기능을 사용하면 필요한 라이브러리는 정상적으로 로딩되고 계속 사용할 수 있다. 전체 앱 USS 150/140/130 MiB 달성을 이 검사로 주장하지 않는다.

라우트는 전후 108개이며 OpenAPI 스키마는 생성되지 않은 상태였다. FastAPI·SQLAlchemy·ORM 모델이 주요 기본 메모리였고, `create_app()` 단계의 추가 USS는 약 6.5 MiB였다. 별도 tracemalloc 분석은 이 단계의 도달 가능한 Python 할당 약 4.6 MiB를 보였지만, 추적 도구 자체가 물리 메모리를 크게 늘리므로 프로세스 RSS/USS 절감 계산에는 사용하지 않았다. 수십 MiB의 안전한 라우트 삭제 후보는 확인하지 못했다.

원시 반복 측정은 공개 소스와 분리된 로컬 `.local/core-lazy-import-{before,after}.jsonl`에 보관한다. 측정에는 개인 음악·계정·서버 주소·사용자 DB가 포함되지 않는다.

## 기능 검사

`tests/test_core_lazy_imports.py`는 새 프로세스에서 전체 라우트·lifespan·로컬 health/status/catalog 조회 후에도 세 라이브러리가 미로딩인지 확인한다. 두 credential 서비스를 실제로 사용하면 기존 키로 생성한 표준 Fernet가 토큰을 복호화하며 cipher 인스턴스를 재사용하는지도 확인한다.

기존 원격 저장소 검사는 실제 MockTransport 요청, 등록·권한·암호화·큐·원본 Range/HEAD·오프라인 검증·가사·커버·암호화한 재생목록 자동 동기화를 포함한다. 기존 아티스트 정보 성공·실패 검사와 이미지 worker 복구·EXIF·decode 예산 검사도 수행한다. 설치본 메모리와 배포 여부는 별도 확인이 필요하다.
