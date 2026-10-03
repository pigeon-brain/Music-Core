# 앨범 조작과 Windows 네트워크 판정 (0.3.49)

## 사용

- 가사 제목을 누르면 접거나 펼친다. 재생 화면의 가사 바로가기는 접힌 가사를 펼친다.
- 앨범 카드·상세 커버·재생 화면 커버·확대 사진을 우클릭하면 사진 복사·저장·제거/복원이 나온다.
- 사진 제거는 현재 사용자의 해당 앨범 커버 표시 설정이다. 원본 음원·폴더 사진을 수정하지 않는다. 복원하면 원본 커버를 다시 표시한다.
- 데스크톱 앱의 파일 위치 보기는 파일 관리자를 열고 해당 음원을 선택한다. 원격 Core의 경로는 PC 경로와 다르므로 처음에 PC의 해당 음악 최상위 폴더를 지정한다. NAS의 연결된 드라이브나 UNC 폴더도 사용할 수 있다. 저장소·서버별 연결은 앱 프로필의 `file-locations.json`에 저장한다. 파일 위치 연결 변경으로 다시 지정한다.
- 설정 → 기록 가져오기에서 MusicBee/Navidrome 행을 선택한 뒤 아래 불러오기를 누른다. 선택만으로는 원본을 읽거나 병합하지 않는다. 병합 기준과 모호한 경로 제외 확인은 유지한다.

## 네트워크 처리와 참고 근거

원인은 Windows 앱이 네이티브 출력 정보만 읽고 네트워크 비용은 `navigator.connection.type`에 의존했던 것이다. Chromium 데스크톱에서 이 값이 없으면 unknown으로 보고해 종량제 192 kbps 정책이 적용됐다.

- 실제 [Chromium 124.0.6342.1 소스](https://chromium.googlesource.com/chromium/src/+/refs/tags/124.0.6342.1/net/base/network_change_notifier_win.cc), blob `cc0f4c9b09ef90febce928ab16da8b0a424d6663`의 `UpdateConnectionCostFromCostManager`, `ConnectionCostFromNlmCost`를 추적했다. Windows NLM `INetworkCostManager.GetCost`를 읽고 unknown / unrestricted / 나머지 비용 값을 구분한다.
- 같은 공개 OS API를 C# 네이티브 어댑터에서 호출한다. Windows의 종량제 설정이 근거이며 이더넷이라는 이유만으로 비종량제라고 가정하지 않는다. Tailscale 인터페이스 이름으로도 판단하지 않는다. 별도 관리자 권한을 요청하지 않는다.
- 기존 플레이어 폴링에서 출력 정보와 함께 갱신한다. 조회 실패는 unknown으로 보고하며 수동 네트워크 지정과 미확인 시 종량제 적용을 유지한다. 비종량제 상한이 제한 없음이면 출력 제한이 없는 곡을 원본으로 전송한다.
- 데스크톱 파일/사진 기능은 [Electron shell](https://www.electronjs.org/docs/latest/api/shell), [clipboard](https://www.electronjs.org/docs/latest/api/clipboard), [dialog](https://www.electronjs.org/docs/latest/api/dialog)를 사용한다. 쉘 명령을 조합해 파일을 열지 않는다. 선택된 폴더 안의 실제 파일인지 확인하고 경로 탈출·대체 데이터 스트림·외부 심볼릭 링크를 거부한다.
- 공개 ABI와 분류 방식 참고이며 Chromium 파일을 복사해 편입하지 않았다. Electron/Chromium 라이선스 고지는 배포물에 유지한다.

## 검증 범위

- 앨범별 제거/복원·동시 변경 거부·원본 바이트 보존 API 검사 통과.
- 파일 위치 연결의 재실행 복원·경로 탈출 거부 검사 통과.
- 예제 라이브러리 UI에서 가사 토글, 메뉴 복사/저장 요청, 커버 제거/복원, 확대 사진 안 메뉴, 선택 시 가져오기 0회·버튼 클릭 시 단회 병합, 좁은 화면 검사 통과.
- 이 PC의 네이티브 조회는 Windows 비종량제 설정을 반환했다. Android 네이티브 네트워크 판정은 변경하지 않았다.
- PostgreSQL `b914ed62c305`는 사용자별 앨범 커버 설정 테이블만 추가한다. 롤백 시 이전 코드와 Controller를 복구하고 추가 테이블/마이그레이션 파일을 유지할 수 있다. 기존 기록을 덮어쓰는 DB 전체 복구는 필요하지 않다.

- 실제 Windows 0.3.49에서 자동 모드·자동 네트워크 판정 상태의 원본 전송과 신호 경로의 비종량제 표시를 확인했다. OS 클립보드 사진 복사와 저장 파일의 원본 바이트 일치도 확인했다. 사진 복사는 설치된 Electron 44의 ClipboardItem/clipboard.write API를 사용한다.
