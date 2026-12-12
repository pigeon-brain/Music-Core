# Core OpenSubsonic 서버 API

운영 Core와 같은 카탈로그·미디어·사용자 기록을 제공한다. `/rest/{endpoint}.view` 또는 `/rest/{endpoint}`에 GET/HEAD, `application/x-www-form-urlencoded` POST를 사용한다. JSON(`f=json`)과 기본 XML 응답의 프로토콜 버전은 1.16.1이다. Core 확장 API `/api/*`와 별개다.

## 다른 플레이어 연결

서버 주소에 Core의 HTTPS 주소를 등록한다. API 키를 지원하면 Core에서 발급한 접속 키를 사용한다. 비밀번호 방식에서는 사용자 이름과 해당 사용자의 접속 키를 입력한다. 관리자 이름은 `owner`다. 일반 사용자에게는 해당 사용자의 키와 허용 라이브러리 범위를 사용한다. 브라우저 자동 인증은 표준 API에 적용하지 않는다.

- `apiKey`, `u/p`, `u/t/s`를 혼용하지 않는다. API 키의 권한·폐기를 기존 Core 접속 키와 함께 확인한다.
- `u/t/s` MD5 인증은 현재 관리자 `owner`만 지원한다. 일반 사용자의 단방향 저장된 키로 MD5를 복원할 수 없어 거절한다. 일반 사용자에는 API 키 또는 HTTPS 위의 `u/p`를 사용한다.
- 응답의 `status`와 `error`를 검사한다. HTTP 200이어도 표준 오류 봉투가 반환될 수 있다.
- Feishin 1.17에서 일반 사용자로 연결할 때는 서버 유형을 **OpenSubsonic**으로 선택한다. 사용자 이름과 Core 접속 키를 입력하고 **Enable legacy authentication**을 켠다. 키를 교체한 뒤에는 저장된 서버 프로필을 선택하고 같은 사용자 이름과 새 키를 입력한다. [Feishin 연결 설정](https://github.com/jeffvli/feishin#configuration)
- Music Assistant의 OpenSubsonic 공급자도 일반 사용자 이름과 Core 접속 키를 비밀번호 필드에 지정하고 legacy 인증을 켜야 한다. 다른 서버에서 이전할 때는 기존 공급자의 주소만 덮어쓰지 않는다. 서버별 곡 ID가 다르므로 Core를 별도 공급자로 연결하고 동기화·재생·기존 목록과 기록의 보존을 검증한 뒤 이전 공급자를 정리한다. 이 설정 안내는 실제 Music Assistant 이전 완료를 뜻하지 않는다.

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

[OpenSubsonic API](https://opensubsonic.netlify.app/docs/opensubsonic-api/)와 [Go 구현](../server-go/subsonic.go), [PostgreSQL 통합 테스트](../server-go/subsonic_test.go)를 참고한다.

## AudioMuse 직접 연결

AudioMuse에 Music Core를 음악 공급자로 추가하면 Core의 곡 ID로 음원을 읽고 분석할 수 있다. AudioMuse의 OpenSubsonic 어댑터는 공급자 유형 이름으로 `navidrome`을 사용한다. 공급자 주소에는 Music Core 주소를 지정하고, `api_key`에는 허용 라이브러리가 지정된 Core 접속 키를 사용한다.

AudioMuse의 음악 폴더 필터에는 폴더 ID가 아닌 이름을 입력한다. 필터를 비워 두면 접속 키에 허용된 라이브러리를 사용한다. 공급자 연결 시험이 성공하더라도 잘못된 폴더 필터 때문에 정합성 작업이 0곡으로 끝날 수 있으므로 실제 연결된 곡 수를 확인한다.

Core의 음향 추천 공급자는 다음 서버 설정으로 AudioMuse에 직접 연결한다.

| 설정 | 값 |
|---|---|
| `MUSIC_AUDIOMUSE_URL` | AudioMuse의 기본 주소 |
| `MUSIC_AUDIOMUSE_TOKEN` | AudioMuse의 서버 간 API 토큰 |
| `MUSIC_AUDIOMUSE_SERVER` | AudioMuse에 등록한 Music Core 공급자의 ID 또는 고유 이름 |

세 설정을 지정한 뒤 Core를 다시 시작한다. 직접 연결을 설정하면 음향 추천은 AudioMuse의 `/api/similar_tracks`를 호출한다. 반환된 Core 곡 ID에는 현재 사용자의 라이브러리 권한, 곡 가용성, 믹스 제외 조건을 다시 적용한다. 거리는 `1 / (1 + distance)`로 변환해 가까운 곡이 높은 점수를 받는다.

기존 AudioMuse 분석을 사용하는 경우 공급자 정합성 작업으로 Core 곡과 분석 결과를 연결한 뒤 결과 수와 매칭 상태를 확인한다. 신규 곡의 음원 다운로드와 분석도 Core 공급자로 검증한다. 이전 공급자의 서비스 종료 전에는 해당 서비스를 중지한 상태에서 추천 조회와 신규 분석을 각각 검증한다.
