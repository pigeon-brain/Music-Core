# MusicBee 직접 읽기와 Windows 프로필 복원

## 공개 구현 검토

MusicBee의 [공식 API 설명](https://wiki.getmusicbee.com/help/api/)과 mbrc-plugin 고정 커밋 `eb70961d3262c753389fa36f49df6a318672ba2e`의 다음 파일을 메모리에서 읽었다. [소스](https://github.com/musicbeeremote/mbrc-plugin/tree/eb70961d3262c753389fa36f49df6a318672ba2e).

- packages/plugin/MusicBeeInterface.cs: 플러그인 진입점·버전·공개 delegate 슬롯/필드 번호.
- Plugin.cs: 초기화 오류를 호스트 종료로 전파하지 않는 경계.
- Providers/LibraryDataProvider.cs: Library_QueryFiles(null) → QueryGetNextFile 라이브러리 조회.
- Providers/TrackDataProvider.cs: 좋아요의 L / lfm / Llfm 표현.
- LICENSE: GPL 및 MusicBee linking 예외, MusicBeeInterface.cs 적용 제외.

## 재사용과 라이선스

MusicBee 비공개 .mbl 해석을 새로 만들지 않고 설치된 MusicBee의 공개 API를 사용한다. 기존 표준 CSV/plist 파서와 Core 미리보기·CAS·적용 영수증·사용자 우선순위를 재사용한다. 원본 쓰기·전체 MusicBee Remote 서버를 가져오지 않는다.

라이선스 적용에서 제외된 SDK 파일을 통째로 복사하지 않았다. 필요한 공개 ABI 선언과 로컬 읽기 수송만 독립 작성해 platforms/musicbee에 MIT 고지를 넣었다. Core는 기존 GPL이다. 참고 소스를 파일로 보관하지 않았으며 기존 MusicBee 음악 라이브러리에는 쓰지 않았다. 도우미 설치를 위해 플러그인 설정 한 항목만 정상 종료 후 백업·등록한다.

## 실제 호스트에서 확인한 차이

API 포인터에서 CLR이 원래의 관리형 delegate를 반환해 사용자 선언 타입으로 강제 캐스팅하면 실패했다. 원래 delegate와 enum 타입을 사용해 공개 API를 호출한다. Electron 수송은 종료 이벤트만 기다리는 방식에서 응답 바이트 길이를 확인하는 방식으로 바꿨다. 현재 사용자 pipe ACL, 한 요청의 크기·시간 제한, 중도 종료 오류를 유지한다. 실제 MusicBee 라이브러리 조회와 실제 Electron IPC까지 확인했다.

## Windows 프로필 참고

Feishin 고정 커밋 `4d3b7d68b16103047996e9f6c47c679847e46f91`의 src/main/index.ts에서 개발 -dev 프로필 분리와 제품 single-instance 경로를 확인했다. [소스](https://github.com/jeffvli/feishin/blob/4d3b7d68b16103047996e9f6c47c679847e46f91/src/main/index.ts).

코드 복사 없이 릴리스의 고정 userData 폴더, 명시적 CLI 테스트 프로필 분리, 이전 연결/로컬 Core 복원, 완료 연결 파일 백업에 반영했다. 재등록 신고의 최초 원인은 확정하지 못했으며 실제 저장 프로필로 새 Windows 패키지를 두 번 실행해 복원한 범위만 기록한다.

현재 동작과 한계는 [기록 가져오기](state-imports.ko.md)에 정리했다.
