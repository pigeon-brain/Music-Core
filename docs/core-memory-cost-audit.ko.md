# Core 시작 메모리 비용 조사

2026-10-04, 0.3.90 소스와 Windows native frozen Core의 비재생 진단이다. 제품 코드·설치 앱·사용자 DB를 변경하지 않았다. 각 상태는 새 프로세스 3개를 순서대로 실행하고 단계마다 외부 psutil로 실제 USS/RSS 표본 3개를 읽었다. 빈 임시 SQLite와 별도 캐시 경로를 사용했다. 강제 GC·working set trim·tracemalloc·오디오·실제 HTTP 서버는 사용하지 않았다.

Frozen 진단은 원본 bootloader·PYZ·runtime hooks·DLL을 유지하고 entrypoint만 진단으로 교체했다. health/status/catalog는 같은 ASGI 앱에 직접 요청했다. source와 frozen 모두 108개 라우트이며 OpenAPI schema는 미생성 상태다. 설치 앱의 재생 메모리나 전체 앱 절감량을 이 결과로 주장하지 않는다.

| 단계 | 소스 USS | frozen USS |
| --- | ---: | ---: |
| Python 기준 | 5.535 MiB | 11.762 MiB |
| Pydantic core + package | 9.809 MiB | 13.707 MiB |
| FastAPI | 25.289 MiB | 28.977 MiB |
| SQLAlchemy SQL Core | 37.883 MiB | 40.922 MiB |
| SQLAlchemy ORM | 43.293 MiB | 46.191 MiB |
| Core ORM 모델 | 45.539 MiB | 48.387 MiB |
| Core API 기능 import | 50.340 MiB | 54.445 MiB |
| DB·서비스·라우트 생성 | 57.887 MiB | 60.500 MiB |
| Uvicorn | 61.062 MiB | 63.367 MiB |
| lifespan, 빈 라이브러리 | 62.680 MiB | 65.004 MiB |
| health/status/catalog 요청 | 63.902 MiB | 65.812 MiB |

마지막 RSS는 소스 85.777 MiB, frozen 88.680 MiB다. import 순서를 분해하지 않고 `core.api`를 바로 읽은 별도 3회도 frozen 마지막 USS 65.711/RSS 88.582 MiB로 비슷했다.

큰 기본 비용은 FastAPI 추가 **15.270 MiB**, SQLAlchemy SQL Core+ORM 추가 **17.214 MiB**다. Core 모델 정의는 2.196 MiB, 자체 기능 import는 6.058 MiB, DB·서비스·라우트 생성은 6.055 MiB였다. SQLAlchemy는 패키지 import에서 엔진·스키마·mapper·session·loader를 읽으므로 import 이름만 바꿔 이를 제거할 수 없다. 제품의 검증·저장·실패 처리 계약을 유지하며 즉시 제거할 10 MiB 이상 후보는 확인하지 못했다.

앨범·아티스트·이미지·변환 서비스 캐시는 시작 시 비어 있거나 작은 관리 컨테이너다. 설정된 캐시 예산이 그만큼 메모리를 선할당한다는 뜻은 아니다. 이 조사는 큰 라이브러리를 사용한 뒤의 캐시 점유량을 측정하지 않았다. dict/schema의 별도 Python allocation tracing은 추가 측정이 보류되어 수행하지 않았다.

`httpx`, `PIL.Image`, `cryptography.fernet`는 로컬 요청 후에도 미로딩이었다. 반면 stdlib SSL과 OpenSSL DLL은 사용된다. memory map의 DLL RSS는 공유 페이지를 포함해 USS와 같지 않으며 암호화·TLS를 유지한 채 삭제 가능한 비용으로 해석하지 않는다.

## 실제 upstream 코드와 계약

관련 12개 파일은 설치된 소스와 LF 정규화 후 바이트가 모두 일치했다. 공개 코드는 메모리에서 읽었으며 제품에 편입하지 않았다. 각 파일 URL·SHA-256·검토한 실패 계약은 로컬 `upstream-review.json`에 보존한다.

- FastAPI 0.141.1, MIT, 고정 commit `95f8322ee1dcda7ceace7b1c4f6c9915b36d748f`: [_compat/shared.py](https://github.com/fastapi/fastapi/blob/95f8322ee1dcda7ceace7b1c4f6c9915b36d748f/fastapi/_compat/shared.py), [_compat/v2.py](https://github.com/fastapi/fastapi/blob/95f8322ee1dcda7ceace7b1c4f6c9915b36d748f/fastapi/_compat/v2.py), [dependencies/utils.py](https://github.com/fastapi/fastapi/blob/95f8322ee1dcda7ceace7b1c4f6c9915b36d748f/fastapi/dependencies/utils.py). 라우트별 TypeAdapter와 dependency graph, body/query/header 검증, generator dependency의 종료 처리를 유지한다. 검증·캐시 monkeypatch는 적용하지 않았다.
- SQLAlchemy 2.0.54, MIT, 고정 commit `bb8a90153888a5ca55576044dcdbcb20cd795afc`: [__init__.py](https://github.com/sqlalchemy/sqlalchemy/blob/bb8a90153888a5ca55576044dcdbcb20cd795afc/lib/sqlalchemy/__init__.py), [orm/__init__.py](https://github.com/sqlalchemy/sqlalchemy/blob/bb8a90153888a5ca55576044dcdbcb20cd795afc/lib/sqlalchemy/orm/__init__.py), [orm/session.py](https://github.com/sqlalchemy/sqlalchemy/blob/bb8a90153888a5ca55576044dcdbcb20cd795afc/lib/sqlalchemy/orm/session.py). flush 예외 시 rollback, 실패한 session의 명시적 복구, session 종료 계약이 있다. ORM 교체는 이 계약과 기존 저장 로직을 다시 구현하는 큰 범위이므로 적용하지 않았다.
- Pydantic 2.13.5, MIT, 고정 commit `001dea020e0809844e5b17666432c9135a976f46`: [_model_construction.py](https://github.com/pydantic/pydantic/blob/001dea020e0809844e5b17666432c9135a976f46/pydantic/_internal/_model_construction.py), [type_adapter.py](https://github.com/pydantic/pydantic/blob/001dea020e0809844e5b17666432c9135a976f46/pydantic/type_adapter.py). defer_build는 validator/serializer를 지연 mock으로 바꾸며 첫 사용 시 schema를 완성한다. FastAPI는 별도 TypeAdapter도 생성하므로 전체 import 비용이 사라지는 옵션으로 해석하지 않는다. 제품 모델 설정은 변경하지 않았다.
- PyInstaller 6.20.0 archive reader/writer API를 진단 도구에서 사용했다. 기존 [고정 소스·라이선스 검토](frozen-core-packaging-memory.ko.md)를 따른다.

## 시험한 작은 후보와 기각

같은 frozen PYZ payload에서 `pydantic.v1`의 조회 항목 26개만 제외한 임시 실행본을 대조군과 각각 새 프로세스 3개로 검사했다. 다른 모듈·hooks·DLL은 유지하고 source fallback을 제공하지 않았다. 후보는 108개 라우트 생성·lifespan·로컬 요청 후에도 v1 모듈이 0개였다. FastAPI의 v1 class/instance detection은 공식적으로 ImportError를 처리한다.

| 빈 frozen Core 로컬 요청 후 | 대조 | v1 제외 후보 |
| --- | ---: | ---: |
| USS 중앙값 | 65.734 MiB | 64.125 MiB |
| RSS 중앙값 | 88.613 MiB | 87.016 MiB |

USS 1.609/RSS 1.597 MiB 차이로 규모가 작다. baseline에는 약 0.38 MiB 차이도 있어 모든 실행의 보장 절감으로 표현하지 않는다. Pydantic [_generate_schema.py:946](https://github.com/pydantic/pydantic/blob/001dea020e0809844e5b17666432c9135a976f46/pydantic/_internal/_generate_schema.py#L946)에는 legacy custom `__get_validators__` 타입에서 v1을 보호 없이 import하는 경로가 있고 [_migration.py](https://github.com/pydantic/pydantic/blob/001dea020e0809844e5b17666432c9135a976f46/pydantic/_migration.py)에는 옛 `pydantic.utils` API를 v1으로 넘기는 경로가 있다. 같은 고정 FastAPI [utils.py](https://github.com/fastapi/fastapi/blob/95f8322ee1dcda7ceace7b1c4f6c9915b36d748f/fastapi/utils.py)와 [encoders.py](https://github.com/fastapi/fastapi/blob/95f8322ee1dcda7ceace7b1c4f6c9915b36d748f/fastapi/encoders.py)는 v1 모델을 거절하고 v2의 field/응답 인코딩을 사용한다. Core에서 legacy 확장 경계 호출은 발견하지 못했지만, 작은 효과를 위해 이 검증 경계를 줄이는 후보는 **제품에 적용하지 않았다**. 전체 기능 regression이나 정식 packaging Analysis도 수행하지 않았다.

`-OO`/`--optimize 2`는 docstring뿐 아니라 assert도 제거한다. desktop token 길이 guard와 라이브러리의 불변식 검사가 달라져 측정 전에 기각했다. [Python 3.13 옵션 계약](https://docs.python.org/3.13/using/cmdline.html#cmdoption-OO), [PyInstaller 6.20 빌드 옵션](https://pyinstaller.org/en/v6.20.0/usage.html#cmdoption-optimize)을 확인했다.

## 보존과 정리

Git에서 제외된 `.local/core-memory-cost-91/`에 source/frozen/v1 대조 원시 JSON과 `worker.py`, `run.py`, `review_upstream.py`를 보존한다. 결과에는 사용자 DB·음악·서버·계정이 없으며 토큰 nonce도 저장하지 않았다. 기록된 소유 PID/starttime의 종료를 확인하고 임시 프로필·DB·실행본·DLL junction을 정리했다. 원본 native DLL과 현재 제품·사용자 데이터는 보존했다.
