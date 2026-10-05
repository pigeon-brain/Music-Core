# Core PostgreSQL dialect 지연 로딩 검토

2026-10-04. 0.3.89 기준 소스의 격리 후보를 실제 PostgreSQL에서 대조한 뒤 작업 소스에 적용했다. 제품 경로의 새 focused test 4개도 통과했다. 당시 Windows/Linux frozen Core와 설치본 검증은 후속 작업으로 남겼으며, 아래에는 0.3.90의 실제 서버 적용 근거를 별도로 기록한다. 기존 migration revision은 변경하지 않았다.

## 적용 범위

배포 개인 경로 확인도 실제90 frozen archive를 읽어 수행했다. Core56개와 startup/runtime hook의 중첩 code object는 Windows1,008개·Linux1,006개였으며 `co_filename`은 모두 상대 경로였다. 절대 경로·개인 workspace 경로는0개였다. PyInstaller6.20의 표준 archive writer가 모듈·진입점 파일명을 상대 경로로 기록하는 경로도 확인했다. 이 검사는 앱 실행·재빌드 없이 수행했고 모든 제삼자 데이터·네이티브 symbol 문자열을 검사했다는 뜻은 아니다. 원시 기록은 ignored `.local/core-code-filename-audit-90.json`에 보존한다.

`FileAsset.tags`와 `ProviderUserState.values`는 `TypeDecorator.load_dialect_impl`로 기존 SQLite JSON / PostgreSQL JSONB 저장 타입을 선택한다. JSON의 None 처리·Python 타입·인덱스와 scalar coercion을 유지하고, JSON 비교값은 PostgreSQL의 `::JSONB` bind cast를 유지한다. catalog 조건·index upsert·artist insert·state-import receipt의 PostgreSQL import도 실제 dialect 선택 뒤에 수행한다. SQLite 시작에는 해당 dialect package가 필요하지 않으며 PostgreSQL 기능은 유지한다.

Alembic은 공개 `render_item` callback으로 이 사용자 타입을 표준 `sa.JSON().with_variant(postgresql.JSONB(astext_type=sa.Text()), 'postgresql')`로 렌더링하고 PostgreSQL import를 추가한다. 새 migration 파일은 제품의 `DialectJSON` 클래스에 의존하지 않는다. 기존 revision·DB 스키마·저장 데이터를 변경하는 migration은 추가하지 않았다.

## 0.3.90 실제 서버 적용

검토한 배포 계획으로 위 Core 5개와 `migrations/env.py`·신규 `migrations/render.py`, 최종 Controller 13개·VERSION을 실제 서버에 적용했고 verified true로 완료했다. 수정 전 Core 전체 56개·migration 27개는 실제 기존 파일 SHA와 일치했으며, 수정 후 Core 56개·migration 28개는 제품 manifest와 일치했다. 기존 revision 25개는 바꾸지 않았고 DB migration/restore는 실행하지 않았다.

실제 PostgreSQL custom dump를 만들고 archive 검증을 통과했다. 활성 lease/scan 0 확인 뒤 정상 stop은 0.123초, inactive/dead·Result success·정상 SIGTERM(code 2/status 15)이었다. 중지 전/후 DB 40개 테이블 전체 fingerprint·스키마·안정된 큐 값이 같았고 파일 교체 중에도 유지됐다. 재시작 뒤 `playback_sessions`의 런타임 복구만 달라졌으며 나머지 39개 테이블·스키마·큐는 그대로다.

설치 의존성·잠금 파일·프로젝트 메타데이터·설정·loaded unit을 보존했고 pip 설치·unit 변경·다른 서비스 중단은 하지 않았다. health와 설치 파일 21개 SHA, 공개 HTML/assets 11개 HTTP 본문 SHA 검증이 통과했다. 이 근거는 운영 서버의 기존 PostgreSQL 경로가 새 코드로 시작되고 상태를 보존한 결과이며, 운영 DB에서 새 autogeneration/upgrade/downgrade를 실행했다는 뜻은 아니다. 실제 서버 메모리는 새로 측정하지 않았다. [서버 적용과 백업·정리 범위](memory-server-deployment.ko.md).

## 실제 PostgreSQL 대조

운영 DB를 사용하지 않았다. 로컬 Docker의 공식 PostgreSQL **16.15** 이미지 `postgres@sha256:efedf3595f1d6f415c08568ba171029bf54052e754cc9f030e3f2412b21f3d67`를 사용했다. 고유 소유 label, loopback 전용 동적 port, tmpfs DB로 실행했고 anonymous volume은 0개였다. 원본과 후보는 별도 복사본·DB에서 실행했다.

- JSON/null/index/path/scalar/JSONB 조건과 update 등 44개 결과, 실제 driver bind 32개 집합이 동일했다.
- 두 JSON 컬럼의 실제 ORM None·JSON.NULL·SQL NULL·생략/default·중첩 Unicode 값이 동일했다.
- 전체 39개 table·27개 index DDL이 동일했다. metadata 생성 후 reflection과 기존 migration 전체를 head까지 실행한 스키마에서 Alembic diff가 모두 0개였다.
- 기존 Core override/source count, durable import receipt와 재시도·사용자 권한, stale preview/다른 사용자 apply 차단의 요청 검사 3개를 실제 PostgreSQL에서 원본과 후보 각각 통과했다.
- 실제 autogeneration → 새 파일 import → PostgreSQL upgrade/downgrade를 실행했다. 원본과 후보의 생성 native 타입 코드와 import가 동일했고, 후보 생성 코드의 SQLite 실행도 통과했다.

검사 후 owned container·새로 받은 image·임시 소스/DB/음악을 제거했다. 원본 Core/migration 파일 SHA-256은 검사 전후 동일했다. 0.3.89 Linux export는 유지했다. 원시 보고서는 Git에서 제외된 `.local/core-pg-execution-report.json`에 보존한다.

## 회귀 검사와 메모리 경계

적용한 제품 경로에서 `python -B -m pytest -q tests/test_dialect_json.py`가 **4 passed**였다. SQLite 시작의 PostgreSQL import 부재, JSON null/SQL NULL/default 구분, PostgreSQL JSONB 비교 bind, 표준 migration import와 SQLite upgrade/downgrade를 검증한다. 격리 PostgreSQL 대규모 대조는 소스 적용 후 반복하지 않았다.

기존 Windows Python의 새 프로세스 3쌍에서 데이터 삽입·backfill·catalog 질의·lifespan 재시작 후 쌍별 USS 감소 중앙값은 **1.86MiB**였다. 강제 GC·working-set trim·운영 DB·오디오 재생은 사용하지 않았다. 이 값은 소스 후보 검사이며 frozen 실행 파일이나 전체 앱의 절감량을 보장하지 않는다. 전체 플레이어 USS 150/140/130MiB 목표를 달성한 결과로 표현하지 않는다.

원시 메모리/SQLite/SQL 컴파일 검사는 `.local/core-pg-deferral-{report,verification}.json`, 최종 소스·migration·test 제안은 `.local/core-pg-deferral-complete.patch`에 보존한다.

## 0.3.90 frozen Core 빌드

Windows/Linux frozen Core의 native 검사를 완료했다. 공식 `build-local-core.py`의 분리된 dist/work/spec/snapshot 옵션을 사용했다. Windows는 기존 `platforms/desktop/native/core`를 덮지 않고 `.local/frozen-core-90/export/MusicCoreLocal`에 빌드했다. Linux는 기존 `.local/linux-core-89/python`·venv·export를 유지하고 `.local/linux-core-90`에서 새 빌드를 수행했다. 두 환경은 Python 3.13.11 / Unicode 15.1.0, PyInstaller 6.20.0과 동일한 pinned Core 의존성을 사용한다.

Windows PowerShell에서 사용한 공식 빌드 명령은 다음과 같다.

```powershell
./.venv/Scripts/python.exe -B platforms/desktop/build-local-core.py --dist-dir .local/frozen-core-90/export --work-dir .local/frozen-core-90/work --spec-dir .local/frozen-core-90/spec --snapshot-dir .local/frozen-core-90/controller-snapshot
```

Linux에서 사용한 공식 빌드 명령은 다음과 같다.

```sh
.local/linux-core-89/venv/bin/python -B platforms/desktop/build-local-core.py --dist-dir .local/linux-core-90/dist --work-dir .local/linux-core-90/work --spec-dir .local/linux-core-90/spec --snapshot-dir .local/linux-core-90/controller-snapshot
```

빌드 중 Controller 데이터 변경을 발견한 첫 시도는 보고서만 보존하고 중간 산출물을 제거했다. 최종 Controller가 고정된 뒤 다시 빌드했으며, 두 export의 `_internal/controller/dist`는 최종 공통 bundle 13개 파일과 목록·SHA-256이 모두 같다. Core와 Controller 원본 SHA-256도 최종 빌드 전후·native 검사 후 동일하다.

| 최종 export | 파일 | 디스크 bytes | 라이선스 파일 |
| --- | ---: | ---: | ---: |
| Windows | 906 | 105,240,788 | 114 |
| Linux | 252 | 131,117,638 | 110 |

export 전체 목록·파일별 SHA는 각 staging의 `export-manifest.json`에 있다. manifest 자체의 SHA-256은 Windows `f31b847726354fcf3e7526745337c41bd8db7ace7c8e71678f10bbfd3785812d`, Linux `300d2accca8283e23063f8c5cc99d8a4bd2491a9f0db2aa979fd33721d03fe73`이다. 위 용량은 설치 디스크 데이터이며 실행 메모리가 아니다.

Linux export는 symlink를 동일 바이트 파일로 펼쳐 cross-host 패키징에 사용한다. 같은 검증된 Python/runtime의 native 고지와 Ubuntu 시스템 라이선스 전문을 유지했고 이전 고지의 SHA와 일치함을 확인했다. 실제 ELF 56개의 GLIBC 요구 최댓값은 계속 **2.38**이며 OS libc는 번들에 포함하지 않는다. [Linux 패키징 환경과 라이선스 범위](linux-local-core-packaging.ko.md)의 Ubuntu 24.04 / WSL2 검증 경계를 따른다.

실제 두 native Core를 새 임시 SQLite 프로필에서 시작해 health·빈 catalog·폴더 승인·스캔·Unicode metadata를 확인했다. MusicBee provider JSON, Core 사용자 override, source count와 import receipt가 재시작 후 유지됨도 확인했다. 변경 없는 전체 cover-worker 검사는 반복하지 않았다.

원본 bootloader·PYZ·native 트리를 사용하는 별도 일회성 진단 archive에서 SQLite 시작 후 PostgreSQL 모듈은 **0개**, 패키지에 보존된 PostgreSQL 모듈은 **18개**였다. 실제 frozen 환경에서 psycopg 3.3.6와 PostgreSQL dialect를 필요 시 로드하고 JSONB 타입·bind cast를 확인했다. 이 진단은 PostgreSQL 서버에 연결하지 않았으며, 실제 서버 요청·쓰기·migration 대조는 위의 격리 PostgreSQL 검사 범위다. 진단 entry나 module을 제품 실행 파일에 추가하지 않았다.

두 snapshot·work/spec·Linux 중복 dist·진단 실행 파일·앱·임시 프로필은 정리했다. 최종 export·라이선스·hash/build/function/ELF/cleanup 보고서와 필요한 이전 Linux Python/venv는 보존한다. 전체 플레이어의 패키징·설치·재생 통합과 메모리 측정은 이 native 검사의 범위에 포함하지 않는다.

### 이후 구버전 실행파일 정리: 2026-10-06

위 보존 목록은 0.3.90 검사 당시의 상태다. 현재 설치본 0.3.107의 검증이 끝난 뒤 남아 있던 `.local/linux-core-90/export`를 정리했다. 이 export는 이후 화면 파일만 0.3.91로 갱신되었으므로 0.3.90 manifest로 삭제를 판단하지 않았다. `native-core-reuse-91.json`의 실제 파일 252개 목록·크기·SHA-256, `linux-package-91.json`의 패키징 검사와 현재 GitHub `v0.3.91` Linux 배포 SHA-256을 대조한 뒤 삭제했다.

삭제 용량은 실행파일 트리 **131,117,638bytes**와 종료된 lint 검사의 임시 파일 **596bytes**, 합계 **125.04MiB**다. Windows 프로세스와 WSL의 실행파일·작업 디렉터리·파일 핸들·메모리 매핑에서 사용 중이지 않음을 확인했다. 현재 Windows 설치 실행파일 SHA-256은 정리 전후 동일하다. 로컬 결과는 `output/local-obsolete-exports-cleanup-2026-10-06.json`에 보존한다.

구버전 소스·실행파일의 보관용 복사본은 GitHub에 배포와 해시 검증이 끝난 뒤 로컬에서 제거한다. 폴더 이름 대신 마지막 실제 빌드·배포 manifest로 확인한다. 현재 실행본, 교체 검증이 끝나지 않은 후보, 사용자 설정·DB·음악 원본, 측정·검증 기록과 필요한 개발 의존성은 보존한다. `.local/linux-core-89/python`과 venv는 Linux 패키징 검사에서 사용하는 빌드 도구이고, 현재 Python Core도 Go 교체 전까지 필요한 실행 경로다.

## 고정 upstream 실제 소스

SQLAlchemy 2.0.54의 고정 commit `bb8a90153888a5ca55576044dcdbcb20cd795afc`에서 [TypeDecorator 확장점](https://github.com/sqlalchemy/sqlalchemy/blob/bb8a90153888a5ca55576044dcdbcb20cd795afc/lib/sqlalchemy/sql/type_api.py), [JSON coercion](https://github.com/sqlalchemy/sqlalchemy/blob/bb8a90153888a5ca55576044dcdbcb20cd795afc/lib/sqlalchemy/sql/sqltypes.py), [PostgreSQL eager import](https://github.com/sqlalchemy/sqlalchemy/blob/bb8a90153888a5ca55576044dcdbcb20cd795afc/lib/sqlalchemy/dialects/postgresql/__init__.py), [JSONB 구현](https://github.com/sqlalchemy/sqlalchemy/blob/bb8a90153888a5ca55576044dcdbcb20cd795afc/lib/sqlalchemy/dialects/postgresql/json.py)을 읽고 설치 파일과 LF 정규화 후 바이트가 일치함을 확인했다. JSON coercion을 단순 위임하면 JSONB bind를 잃는 차이를 후보에서 보완했다.

Alembic 1.20.0의 고정 commit `db53474a48914b6b228ca85d4f9cd160c2821cd5`의 [실제 타입 renderer](https://github.com/sqlalchemy/alembic/blob/db53474a48914b6b228ca85d4f9cd160c2821cd5/alembic/autogenerate/render.py)와 [공개 render API](https://github.com/sqlalchemy/alembic/blob/db53474a48914b6b228ca85d4f9cd160c2821cd5/alembic/autogenerate/api.py)도 설치본과 동일했다. 기본 사용자 타입 출력은 runtime 모듈 이름을 참조하고 import를 자동 추가하지 않으므로, 공개 callback으로 native variant와 명시적 import를 생성했다. private Alembic API나 runtime monkeypatch는 제품에 넣지 않았다. 실제 upstream 검토 보고서는 `.local/core-pg-alembic-upstream-report.json`이다.
