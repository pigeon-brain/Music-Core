# 커버 복구와 모바일 설정 수정

2026-10-09 후속 배포: 아래 수정을 재생 복구와 함께 [0.4.1](https://github.com/kimwoo666/Music-Core/releases/tag/v0.4.1)로 게시했다. 운영 웹·업데이트 안내도 반영했다. 앱 설치는 사용자 선택이며 기존 0.4.0 파일은 유지한다. [플랫폼별 배포와 검증 범위](releases.ko.md).

앨범 목록의 Artwork는 한 번의 fetch 실패 뒤 빈 결과를 유지했고, 다시 마운트할 때만 요청했다. 그래서 앨범 상세에 들어갔다 나오면 정상 커버가 나타날 수 있었다. 화면 안의 일시적인 네트워크·timeout·408·429·5xx 실패와 이미지 decode 실패에 한해 0.5·2·5초 간격으로 최대 세 번 다시 시도한다. 다시 온라인이 되거나 창에 돌아오면 실패한 커버만 새 시도를 시작한다. 화면 이탈·마운트 해제 시 재시도 timer를 정리한다. 204·401·403·404와 형식/크기 제한 위반에는 자동 반복하지 않는다. 기존 동시 4요청·우선순위·계정별 캐시·용량 제한은 유지한다.

모바일 기록 불러오기 버튼의 nowrap과 flex 최소 너비로 긴 완료 기록이 넘쳤다. 실제 텍스트를 줄바꿈하고 최소 너비를 해제했다. 다른 저장소·파일에서 불러오기는 처음에 닫히며 사용자가 펼친 상태는 화면 내 원본 선택 변경으로 강제로 바꾸지 않는다. 미디어 서버·클라우드 버튼은 아이콘을 같은 왼쪽 위치와 28px 영역에 둔다.

Android ControllerResources의 정적 파일 allowlist가 JS·CSS·SVG만 허용해 실제 별도 파일인 Audiobookshelf PNG가 제공되지 않았다. 패키지의 단일 assets 파일명에 한해 PNG·JPEG·WebP MIME을 추가했으며 binary에 문자 encoding을 붙이지 않는다. 경로 이동·하위 경로는 계속 거부한다. 원래 upstream 로고와 라이선스는 변경하지 않는다.

전송 품질의 요청된 두 안내 블록과 기본 ‘저장된 설정’ 문구를 삭제했다. 저장·실패·미저장 상태는 유지한다. 이전 버튼 기준 시간은 공통 Controller 설정이며 기본 3초, 선택 범위는 정수 1~30초다. Core/직접 연결의 공통 버튼과 Android 저장곡 화면에 적용한다. 기존 설정은 3초로 보완하며 백업 v3에 포함한다. Android 문서 저장의 기존 v3 누락도 이 계약에 맞췄다. 알림·헤드셋 Media3 명령은 이번 변경 범위에 포함하지 않는다.

확인: 실제 React Firefox에서 상세 화면 진입 없이 5xx·네트워크·decode 실패 복구, 최대 재시도, 204/403 비재시도, 화면 해제 취소, 재연결 복구를 통과했다. 320·360·390·412px에서 완료 기록 넘침 없음, 기본 접힘·사용자 펼침 보존, 아이콘 왼쪽 정렬, 5초 저장과 꺼짐 연동, 삭제 문구 부재를 확인했다. 기존 빠른 여섯 화면 스크롤·최근 커버 재요청 없음·사용자 분리도 통과했다. 관련 캐시·취소·응답·재생 설정·백업 검사 및 TypeScript/Vite 빌드를 통과했다. 고정 lint 네 규칙은 기존 경고 14개와 오류 0개다. VM Node의 TypeScript loader 부재는 임시 esbuild loader로 원래 규칙 코드를 변환해 검사했으며 규칙·설정 파일은 변경하지 않았다.

소스 `866f0e52017c4bdb03d99ddacc1c7359f2452213`의 [Android·Linux CI](https://github.com/kimwoo666/Music-Core/actions/runs/37882419638)가 통과했다. Android assembleRelease와 ControllerArtworkRequestTest·PlaylistDocumentsTest, Linux 후보 패키지를 확인했다. [Windows 후보 CI](https://github.com/kimwoo666/Music-Core/actions/runs/37882419615)도 패키징과 실제 Electron 재생·설정 보존 검사를 통과했다. CI 후보는 새 정식 설치 파일 배포와 구분한다.

운영 환경  운영 웹에 적용해 제공 파일 38개 SHA와 서비스 상태를 확인했다. 기존 v0.4.0 업데이트 피드는 유지했다. 로컬 운영 문서 운영 설명서와 `Music Core 소개와 비교.md`도 갱신했다. 소개 문서의 이전 Python 성능 비교는 날짜·버전을 붙인 과거 기록으로 보존했다. 기존 설치 앱·휴대폰 물리 조작 검증은 이번에 적용하거나 완료 처리하지 않았으며 게시된 v0.4.0 파일은 덮어쓰지 않는다.

참고: Navidrome 고정 커밋 `be10f89c117925fabf10394b8d2962a370108b97`의 [useImageUrl.js](https://github.com/navidrome/navidrome/blob/be10f89c117925fabf10394b8d2962a370108b97/ui/src/common/useImageUrl.js) 요청·캐시·취소·실패 처리를 다시 읽었다. 오류를 캐시에 남기는 방식은 일시 장애 뒤 화면 복구 요구를 만족하지 않아 채택하지 않았다. 기존 Music Core 캐시와 공통 컴포넌트의 제한 재시도로 수정했다. GPL 코드를 편입하지 않았다.
