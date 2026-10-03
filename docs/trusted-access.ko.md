# 토큰 없는 기기 접속

등록된 PC와 Tailscale 인증 기기는 로그인 화면 없이 Core 소유자의 음악 서재로 연결된다. 브라우저에 관리자 토큰을 넣거나 장기 세션 쿠키를 만드는 방식은 사용하지 않는다. 매 요청의 접속 경로와 기기 신원을 확인한다.

## 접속 주소

Core 서버에서 설정한 HTTPS 주소로 접속한다. 이 문서의 `https://music.example.com/`은 예시이며 실제 서버 주소로 바꿔 사용한다.

별도 DNS 단축 주소를 사용한다면 HTTPS 서버 주소로 이동하도록 설정한다. 서버를 옮길 때 DNS와 이동 목적지를 함께 갱신한다. 단축 주소에 연결할 수 없으면 HTTPS 주소로 직접 접속한다.

개발 PC의 `http://127.0.0.1:8780/`은 해당 PC에서 실행한 개발 서버 주소다. 운영 서버 주소는 별도 설정한다.

## 개발 PC

`scripts/dev.py`는 `http://127.0.0.1:8780`, `http://localhost:8780`으로 직접 접속한 로컬 클라이언트를 신뢰한다. 다른 IP, 다른 Host, 전달 헤더가 붙은 요청에는 이 규칙을 적용하지 않는다. 탭을 닫거나 새 브라우저를 열어도 자동 접속한다.

## Tailscale

1. Core가 실행되는 호스트의 기존 Tailscale 로그인/연결을 사용한다.
2. `scripts/configure_access.py`로 `.local/trusted-access.json`을 생성한다. Windows에서는 `--tailscale-cli "C:\Program Files\Tailscale\tailscale.exe"`를 지정할 수 있다.
3. 독립 VM은 `tailscale serve --bg --https=443 http://127.0.0.1:8780`으로 tailnet 전용 HTTPS 프록시를 만든다. 기존 443 서비스가 있으면 먼저 충돌 여부를 확인한다.
4. 브라우저에서 `tailscale serve`가 출력한 HTTPS 주소로 접속한다. Tailscale의 DNS 사용이 활성화된 기기는 해당 주소를 사용할 수 있다.

Core는 다음 조건을 모두 확인한다.

- 실제 TCP 상대가 같은 호스트의 loopback 프록시다.
- 프록시가 전달한 외부 주소가 설정 파일의 `tailscale_origins`와 일치한다.
- `tailscale whois --json`으로 원래 접속 기기의 IP, 사용자 ID, 만료 여부를 확인한다.
- 사용자 ID가 설정된 `tailscale_user_ids`에 포함되어 있다. 다른 사람에게 공유한 기기나 다른 Tailscale 계정에는 자동 소유자 권한을 부여하지 않는다.
- 태그를 사용하는 서버 기기는 `tailscale_node_ids`에 해당 기기의 StableID를 명시해야 한다.
- 같은 호스트에서 자신의 Tailscale 주소를 방문하는 경우에는 `tailscale status --json`의 Running 상태와 Self 정보를 확인한다.

Tailscale IP 범위에 있다는 사실이나 `Tailscale-User-Login` 헤더만으로는 인증하지 않는다. 일반 LAN 접속과 신원 확인에 실패한 프록시 접속은 토큰 인증이 필요하다. 신원 조회 결과는 최대 5초만 캐시한다. Funnel 요청은 자동 인증에서 제외한다.

## 운영 VM 설정

`/etc/music-core/trusted-access.json`에 설정을 두고 `/etc/music-core/core.env`에 다음을 추가한다.

```text
MUSIC_TRUSTED_ACCESS_FILE=/etc/music-core/trusted-access.json
```

JSON 예시의 값은 실제 Tailscale 상태에 맞춰 입력한다. 태그가 붙은 VM에서는 `configure_access.py --owner-user-id <소유자 ID>`로 개인 기기의 사용자 ID를 지정한다.

```json
{
  "local_origins": ["http://127.0.0.1:8780", "http://localhost:8780"],
  "tailscale_origins": ["https://music.example.com"],
  "tailscale_user_ids": ["OWNER_USER_ID"],
  "tailscale_node_ids": [],
  "tailscale_cli": "/usr/bin/tailscale"
}
```

설정 파일 소유자는 root, 그룹은 musiccore, 권한은 640으로 두고 Core 서비스를 재시작한다. Core 서비스 계정으로 `tailscale whois --json <다른 기기 IP>`가 동작하는지 확인한다.

**Uvicorn의 `--no-proxy-headers` 설정을 유지한다.** 자동 인증은 원본 TCP 상대를 검사하므로 미리 X-Forwarded-For로 바뀐 주소를 사용하면 안 된다. Serve는 반드시 Core와 같은 호스트에서 loopback으로 프록시한다.

브라우저 요청은 Origin/Host와 Fetch Metadata를 검사한다. 자동 인증으로 상태를 바꾸는 요청에는 `X-Music-Core-Request: controller` 헤더가 필요하며 Controller가 자동으로 보낸다. 직접 Bearer 토큰을 보낸 경우 해당 토큰의 제한된 권한을 우선한다.

## 해제와 복구

- 운영 VM의 Tailscale 접속 경로만 해제: `tailscale serve --https=443 off`
- 기기/사용자 자동 접속 제외: JSON에서 해당 사용자 ID/StableID 제거 후 Core 재시작
- 전체 자동 접속 해제: JSON의 네 가지 목록을 모두 빈 배열로 바꾼 뒤 재시작
- Core 관리자 토큰은 서버 설정에 남아 있어 API 인증으로 관리할 수 있다.

이 설정은 현재 실행 중인 호스트에 적용된다. Core를 새 VM으로 옮기면 그 VM의 Tailscale DNS 이름과 Serve 설정을 기준으로 다시 구성한다.

## 참고

- [Tailscale Serve와 프록시 신원](https://tailscale.com/docs/features/tailscale-serve)
- [Tailscale CLI / whois](https://tailscale.com/docs/reference/tailscale-cli)
