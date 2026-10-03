# Core OpenSubsonic 서버 API

운영 Core와 같은 카탈로그·미디어·사용자 기록을 제공한다. `/rest/{endpoint}.view` 또는 `/rest/{endpoint}`에 GET/HEAD, `application/x-www-form-urlencoded` POST를 사용한다. JSON(`f=json`)과 기본 XML 응답의 프로토콜 버전은 1.16.1이다. Core 확장 API `/api/*`와 별개다.

## 다른 플레이어 연결

서버 주소에 Core의 HTTPS 주소를 등록한다. API 키를 지원하면 Core에서 발급한 접속 키를 사용한다. 비밀번호 방식에서는 사용자 이름과 해당 사용자의 접속 키를 입력한다. 관리자 이름은 `owner`다. 일반 사용자에게는 해당 사용자의 키와 허용 라이브러리 범위를 사용한다. 브라우저 자동 인증은 표준 API에 적용하지 않는다.

- `apiKey`, `u/p`, `u/t/s`를 혼용하지 않는다. API 키의 권한·폐기를 기존 Core 접속 키와 함께 확인한다.
- `u/t/s` MD5 인증은 현재 관리자 `owner`만 지원한다. 일반 사용자의 단방향 저장된 키로 MD5를 복원할 수 없어 거절한다. 일반 사용자에는 API 키 또는 HTTPS 위의 `u/p`를 사용한다.
- 응답의 `status`와 `error`를 검사한다. HTTP 200이어도 표준 오류 봉투가 반환될 수 있다.
- Feishin 1.17에서 실제 운영 Core의 곡·앨범·재생목록 탐색과 원본 재생을 확인했다. 모든 클라이언트·기능의 호환성 검증은 아니다.

## 지원 범위

| 종류 | 엔드포인트·범위 |
|---|---|
| 연결 | `ping`, `getLicense`, `getUser`, `tokenInfo`, `getOpenSubsonicExtensions` |
| 음악 폴더 | `getMusicFolders` |
| 아티스트 | `getArtists`, `getIndexes`, `getArtist`, `getArtistInfo`, `getArtistInfo2` |
| 앨범·곡 | `getAlbum`, `getSong`, `getAlbumList`, `getAlbumList2`, `getGenres` |
| 검색·추천 조회 | `search2`, `search3`, `getRandomSongs`, `getSongsByGenre`, `getStarred`, `getStarred2` |
| 미디어 | `getCoverArt`, `getLyricsBySongId`, `stream`, `download`. 원본은 Range 지원, 변환은 현재 로컬 음원의 MP3 상한 경로 사용 |
| 사용자 기록 | `star`, `unstar`, `setRating`, `scrobble`. 평점 입력은 표준 정수 0~5; Core UI의 0.5점 입력은 확장 API에서 처리 |
| 목록 | `getPlaylists`, `getPlaylist`, `createPlaylist`, `updatePlaylist`, `deletePlaylist`. 일반 목록 쓰기는 소유자만, 최대 5,000곡; 스마트 목록은 조회만 가능 |
| 저장 큐 | `savePlayQueue`, `getPlayQueue`. 사용자별 곡 순서·현재 곡·밀리초 위치를 저장; 최대 5,000곡, 중복 곡 순서 유지 |
| 스캔 | `getScanStatus`: 현재 접근 가능한 곡 개수를 제공하며 표준 응답의 scanning은 현재 false |

## 제한과 기록 정책

- `getNowPlaying`, `getInternetRadioStations`는 현재 빈 목록이다. jukebox, podcast, 공유 링크, 채팅, 자동 다운로드 등의 API는 지원하지 않는다.
- 아티스트 정보 API는 Core가 가진 정보를 제공한다. 외부 프로필 이미지·소개·유사 아티스트를 모두 제공한다고 주장하지 않는다.
- 앨범·아티스트 좋아요 요청은 대응 곡의 Core 좋아요로 적용된다. 독립된 앨범/아티스트 좋아요 저장 모델은 없다.
- `scrobble`은 곡 ID·클라이언트·사용자·전송한 시간으로 기록 ID를 만든다. 재시도 때 같은 `time`을 사용하면 중복되지 않는다. 시간 없이 다시 전송하면 별도 청취로 보일 수 있다. `submission=false`는 기록을 추가하지 않는다.
- 표준 저장 큐는 Core의 공유 재생 세션·출력 임대와 분리한다. 저장만으로 다른 기기의 재생을 시작하거나 중지하지 않는다. 현재 곡 ID는 저장 목록에 있어야 하며 곡 없이 저장하면 큐를 비운다. `indexBasedQueue` 확장은 광고하지 않는다.
- 제한 범위를 넘는 요청, 지원하지 않는 엔드포인트는 오류로 응답한다. 접근 가능한 카탈로그와 Core 권한을 공유한다.

공식 계약: [OpenSubsonic API](https://opensubsonic.netlify.app/docs/opensubsonic-api/). 구현: `core/subsonic.py`; 검증: `tests/test_subsonic.py`.
