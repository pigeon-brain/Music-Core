# Core의 SSE 정상 종료

확인일: 2026-10-04. 소스·격리 테스트 이후 0.3.88 운영 서버와 Windows 내장 Core에도 적용했다. 운영 서버에서 활성 SSE를 유지한 systemd stop 검사는 아직 하지 않았다.

## 원인과 upstream 비교

현재 프로젝트 venv와 운영 서버의 버전은 Uvicorn 0.54.0, Starlette 1.7.0, FastAPI 0.141.1이었다. 다음 고정 커밋의 실제 소스를 읽었다. 세 프로젝트의 라이선스는 BSD-3-Clause다. 공개 소스는 메모리에서 읽었으며 참고용 소스 복사본을 남기지 않았다.

| 구현 | 고정 커밋·파일 | 확인한 계약 |
| --- | --- | --- |
| Uvicorn 0.54.0 | [`3eb9a9ab9af69005c687728097461c1fd2a95db9`, `uvicorn/server.py`](https://github.com/Kludex/uvicorn/blob/3eb9a9ab9af69005c687728097461c1fd2a95db9/uvicorn/server.py) | 종료 시 새 연결을 막고 기존 응답·task 완료를 기다린 다음 lifespan shutdown을 전달한다. |
| Uvicorn HTTP h11 | [같은 커밋, `uvicorn/protocols/http/h11_impl.py`](https://github.com/Kludex/uvicorn/blob/3eb9a9ab9af69005c687728097461c1fd2a95db9/uvicorn/protocols/http/h11_impl.py) | 진행 중 응답에는 keep_alive를 끄며, 이를 즉시 http.disconnect로 바꾸지 않는다. |
| Starlette 1.7.0 | [`2269e9a08c1edd3dfdea865710f40f84c857b623`, `starlette/responses.py`](https://github.com/Kludex/starlette/blob/2269e9a08c1edd3dfdea865710f40f84c857b623/starlette/responses.py) | iterator가 끝나면 마지막 HTTP body를 보낸다. ASGI 2.3은 disconnect listener로 취소하고 2.4 이상은 send의 OSError를 ClientDisconnect로 바꾼다. |
| sse-starlette 3.3.3 | [`5f845398db25a50889ef7a0f8214aa931aed7ac0`, `sse_starlette/sse.py`](https://github.com/sysid/sse-starlette/blob/5f845398db25a50889ef7a0f8214aa931aed7ac0/sse_starlette/sse.py) | SSE에는 별도 조기 종료 알림이 필요하다. Uvicorn 종료 핸들러 교체와 should_exit 감지 watcher로 종료를 알린다. |

이전 버전 Uvicorn 0.41.0(`9283c0f15cfa82307f57daba4d1b1880902adfb2`)과 Starlette 0.52.1(`e5b8a5d200504a2608bed11fe6f66b1d20b9ae2c`)도 같은 관련 경로를 읽어 종료 순서와 StreamingResponse 계약을 비교했다. 최종 검증 기준은 현재 프로젝트와 운영 서버의 버전이다.

Core의 `/api/playback/events`는 사용자가 음악을 재생하지 않아도 계속 열려 있다. 기존 구현은 queue를 15초 기다린 뒤 heartbeat를 보내고 다시 기다린다. SIGTERM을 받은 Uvicorn은 이 응답의 자연 종료를 기다리지만, SSE에는 끝이 없다. 앱 lifespan finally에 종료 처리를 넣어도 그 finally에 도달하기 전에 연결 대기에서 막힌다.

이전 운영 종료 journal에서는 연결 종료 대기와 systemd의 stop-sigterm timeout을 90.20초 뒤 확인했다. 이번 격리 재현에서는 SSE 하나만 열어 같은 대기가 발생함을 확인했다. 이것으로 종료 계약의 결함은 확인했으며, 이전 운영 연결 각각의 종류를 식별했다고 표현하지 않는다.

## 수정

- `core/server.py`의 CoreServer는 Uvicorn의 shutdown에 들어갈 때 PlaybackEvents.close를 먼저 호출하고 기존 shutdown을 그대로 실행한다. 전역 signal handler 교체·monkeypatch·주기 watcher는 추가하지 않았다.
- PlaybackEvents.close는 앱별 종료 상태를 표시하고 구독자의 최대 1개 queue에 종료 sentinel을 보낸다. 기다리는 generator가 즉시 끝나 마지막 HTTP body를 보낼 수 있다. 종료 전에 예약된 publish가 sentinel을 덮어쓰지 못하도록 했다.
- SSE 응답 finally에서 generator를 명시적으로 aclose해 disconnect나 send 실패 때도 subscriber 제거가 GC 시점에 의존하지 않는다. 종료 후 신규 알림 요청은 인증을 거친 뒤 503과 Retry-After를 받는다.
- ready/changed/heartbeat 형식, 사용자별 알림 범위, 최신 알림 1개, 15초 주기 인증 재검사와 heartbeat는 유지한다.
- 정상 음원·Range·변환 응답에는 이 조기 종료 알림을 적용하지 않는다. 이 응답은 기존 Uvicorn 완료 대기와 앱 lifespan 정리를 따른다. DB 복구·queue·lease를 종료 알림에서 변경하지 않는다.

sse-starlette가 제공하는 조기 종료 계약을 참고했다. 라이브러리 전체를 추가하면 기존 이벤트 wire 형식·인증·heartbeat와 별도로 핸들러 교체 및 watcher가 들어오므로 기존 서버 진입점에서 명시적으로 알리는 작은 어댑터를 선택했다. 공개 코드는 직접 편입하지 않았다.

## 실행 방법 변경

관리하는 서버 실행은 다음 공통 진입점을 사용한다.

```sh
python -m core.server --host 127.0.0.1 --port 8780 --no-access-log --no-proxy-headers
```

지원 옵션은 host, port, access-log, proxy-headers, forwarded-allow-ips, log-level, timeout-graceful-shutdown이다. 프록시 헤더는 기본 false, trusted forwarded IP는 기본 loopback이다. graceful timeout 기본값 None은 Uvicorn과 동일하며 이번 변경으로 임의의 음원 전송 제한을 만들지 않았다. 이 옵션을 지정할 경우 기존 Uvicorn처럼 제한을 넘는 task가 취소될 수 있다.

tracked `deploy/music-core.service`의 실행 명령, Desktop local_core의 Server 생성, `scripts/dev.py`를 CoreServer로 연결했다. 설계 검토 당시 운영 서버는 기존 plain Uvicorn 경로였다. 부모 배포 작업에서 0.3.88을 적용하면서 기존 실제 unit의 다른 설정을 보존하고 `core.server`로 교체했다. daemon-reload·재시작 후 health·파일 해시·DB 보존을 확인했다. [실제 적용 기록](memory-server-deployment.ko.md).

직접 `python -m uvicorn core.main:app` 또는 외부 코드의 `uvicorn.run(app)`를 사용하면 조기 SSE 종료 알림이 연결되지 않으므로 같은 종료 대기 한계가 남는다. 공통 CoreServer를 사용하는 실행 경로가 필요하다. 이번 변경은 정상 종료를 보장하는 새 CLI를 제공하며 Uvicorn 전체 CLI의 reload/workers 등은 복제하지 않는다.

## 격리 검증

Windows의 프로젝트 venv에서 별도 subprocess·임시 SQLite DB·합성 무음 WAV를 사용했다. 테스트 child의 제어 thread가 signal.raise_signal(SIGTERM)을 호출한다. Windows에서 부모의 terminate가 즉시 프로세스를 끝내는 경로와 구분해 실제 등록된 Uvicorn signal handler를 통과시켰다. child가 만든 PID만 테스트 정리 범위에 포함한다. psutil은 테스트의 파일 descriptor 확인에만 사용하며 제품 의존성으로 추가하지 않았다.

`tests/test_core_graceful_shutdown.py`의 검증 항목:

- 일반 Uvicorn에 SSE를 열고 SIGTERM을 보냈을 때 연결 대기가 남으며, 클라이언트를 닫으면 종료되는 기존 동작을 재현한다.
- 유휴 output lease와 SSE가 있는 CoreServer는 클라이언트를 먼저 닫지 않아도 SSE body를 정상 완료하고 5초 안에 앱 종료 완료에 도달한다. 강제 graceful timeout 취소는 발생하지 않는다.
- 실제 인증 음원 endpoint의 무권한 401·HEAD·Range를 확인한다. 취소한 음원 요청의 열린 파일이 0개로 돌아온다.
- 실제 FileResponse를 느리게 전송하는 도중 SIGTERM을 보낸다. SSE만 끝나고 음원은 전체 바이트를 전달한 뒤 종료한다. 전체 바이트와 SHA-256이 합성 원본과 같다.
- 종료 직전·직후 모든 SQLite 테이블의 정렬된 전체 row fingerprint가 같다. 음원 파일 SHA-256도 같다. 이는 격리 테스트 DB의 보존 검증이며 사용자 DB 검증으로 표현하지 않는다.
- ASGI 2.3 disconnect, ASGI 2.4 send 실패 때 subscriber가 제거된다. 정상 사용자별 최신 알림 전달과 종료/publish 경합을 검증한다.

새 집중 테스트 6개, 기존 stream cache·stream quality·access·원격 원본 Range/HEAD/ticket 관련 23개가 통과했다. `python -m core.server --help`도 확인했다. 기존 TestClient의 httpx deprecation warning은 이번 변경과 무관하다.

## 남은 확인

운영 서버 적용과 frozen Desktop 재패키징은 완료했다. 운영 서버의 새 버전에서 활성 SSE를 유지한 systemd stop 검사는 아직 별도 범위다. 종료를 끝내지 못하는 모든 외부 연결을 무조건 끊는 변경은 하지 않았으므로, 매우 느리거나 멈춘 음원 소비자는 기존 graceful timeout 정책을 따른다. 이번 개선의 검증 범위는 무한 SSE가 만든 대기 제거와 정상 유한 음원 응답의 보존이다.


## 0.3.89 운영 종료 관찰

기존CoreServer unit와 지속TCP 연결1개를 유지한 정상 systemctl stop은0.171초·Resultsuccess로 끝났다. 중지 전/후40개 테이블·스키마·큐가 같았다. 요청 URL은 식별하지 않았으므로 특정SSE를 직접 연 검증으로 대체하지 않는다. [실제 적용과 도우미 검사 수정](memory-server-deployment.ko.md).
