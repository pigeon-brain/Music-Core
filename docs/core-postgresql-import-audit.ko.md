# SQLite Core의 PostgreSQL 초기 import 검토

2026-10-04. 0.3.89 제품·운영 DB에는 적용하지 않은 격리 후보다. SQLAlchemy 2.0.54의 [TypeDecorator](https://github.com/sqlalchemy/sqlalchemy/blob/bb8a90153888a5ca55576044dcdbcb20cd795afc/lib/sqlalchemy/sql/type_api.py)와 [JSON 구현](https://github.com/sqlalchemy/sqlalchemy/blob/bb8a90153888a5ca55576044dcdbcb20cd795afc/lib/sqlalchemy/sql/sqltypes.py)을 고정 커밋에서 읽고 설치 소스와 일치함을 확인했다.

SQLite 실행에서 사용하지 않는 PostgreSQL dialect의 import를 뒤로 옮길 수 있다. 두 모델의 JSONB variant는 공개 `load_dialect_impl` 확장점으로 선택하고, JSONB cast와 dialect별 insert도 실제 선택 뒤에 가져오는 후보를 만들었다. JSON null·SQL NULL, 인덱스 coercion, PostgreSQL `::JSONB` bind를 보존해야 하며 단순 타입 교체는 동등하지 않았다.

Windows Python의 새 프로세스 before/after 3쌍에서 데이터 삽입·backfill·카탈로그 질의 후 USS 감소는 **1.86MiB**, RSS는 **1.92MiB**였다. 쌍별 차이의 중앙값이다. 공식 frozen 앱·실제 음악 재생 중 결과가 아니며, Core 포함 USS150MiB 목표를 달성하는 큰 절감은 아니다. 강제 GC·working-set trim·사용자 DB를 사용하지 않았다.

SQLite45개와 PostgreSQL13/16 각57개 표현식의 SQL·bind 처리, 전체 모델39개 테이블·27개 인덱스 DDL, JSON ORM null/default와 카탈로그/artist upsert, Alembic 타입 비교가 같았다. 격리 후보에서 관련 요청·권한·재시도 검사3개가 통과하고 SQLite의 PostgreSQL 모듈은0개였다. 실제 PostgreSQL 서버 쓰기·새 migration의 사용자 타입 렌더링·frozen 패키지 적용은 아직 확인하지 않았다.

후보를 검증된 0.3.89 배포에 섞지 않았다. 다음 Core 수정에서 이 작은 효과와 타입/마이그레이션 호환 비용을 함께 검토한다. 현재 전체 재생 수치는 [플레이어 보고서](player-optimization.ko.md)에 기록하며 전체 목표는 진행 중이다.
