# Music Core

[English](README.md) · [시작하기](docs/getting-started.ko.md) · [빌드](docs/development.ko.md) · [기여](CONTRIBUTING.md)

Windows·Linux·Android·웹 음악 플레이어와 자체 음악 서버. Music Core 서버에서 음악 폴더를 관리하거나, 플레이어를 기존 Navidrome·OpenSubsonic 서버에 직접 연결할 수 있습니다.

## Music Core로 할 수 있는 일

- **쓰던 서버를 그대로 사용:** Windows·Linux·Android 앱을 기존 음악 서버에 직접 연결해 듣습니다.
- **쌓아 둔 기록을 이어서 활용:** MusicBee·Navidrome의 좋아요·별점·재생 횟수를 가져와 Core에서 음악을 고릅니다.
- **취향에 맞게 곡 선택:** 별점·태그·스마트 조건과 믹스로 듣고 싶은 곡을 모으고 자동 추천으로 이어 듣습니다.
- **내 음악 폴더를 직접 관리:** 자체 Go Core로 라이브러리를 운영하고 신호 경로에서 원본·전송·디코딩·출력 정보를 확인합니다.

## 쓰던 서비스와 연결하기

### 서버에 직접 연결

<table>
<tr>
<td align="center" width="160"><img src="docs/assets/compatibility/navidrome.png" alt="Navidrome" width="32" height="32"><br>Navidrome</td>
<td align="center" width="160"><img src="controller/src/assets/source-logos/opensubsonic.svg" alt="(Open)Subsonic" width="32" height="32"><br>(Open)Subsonic</td>
<td align="center" width="160"><img src="controller/src/assets/source-logos/plex.svg" alt="Plex" width="32" height="32"><br>Plex</td>
<td align="center" width="160"><img src="controller/src/assets/source-logos/emby.svg" alt="Emby" width="32" height="32"><br>Emby</td>
</tr>
<tr>
<td align="center" width="160"><img src="controller/src/assets/source-logos/jellyfin.svg" alt="Jellyfin" width="32" height="32"><br>Jellyfin</td>
<td align="center" width="160"><img src="controller/src/assets/source-logos/audiobookshelf.png" alt="Audiobookshelf" width="32" height="32"><br>Audiobookshelf</td>
<td align="center" width="160"><img src="controller/src/assets/source-logos/kodi.svg" alt="Kodi" width="32" height="32"><br>Kodi</td>
</tr>
</table>

Windows·Linux·Android 설치형 플레이어에서 연결합니다. Music Core 서버를 따로 설치할 필요 없이 해당 서버의 음악을 탐색하고 재생합니다.

### 기록 가져오기

<table>
<tr>
<td align="center" width="160"><img src="docs/assets/compatibility/musicbee.png" alt="MusicBee" width="32" height="32"><br>MusicBee</td>
<td align="center" width="160"><img src="docs/assets/compatibility/navidrome.png" alt="Navidrome" width="32" height="32"><br>Navidrome</td>
</tr>
</table>

MusicBee·Navidrome의 좋아요·별점·재생 횟수를 Core로 가져옵니다. MusicBee는 재생 서버 연결이나 자동 양방향 동기화가 아닌 기록 가져오기입니다.

### 클라우드·공유 폴더

<table>
<tr>
<td align="center" width="160"><img src="controller/src/assets/source-logos/onedrive.svg" alt="OneDrive" width="32" height="32"><br>OneDrive</td>
<td align="center" width="160"><img src="controller/src/assets/source-logos/google-drive.png" alt="Google Drive" width="32" height="32"><br>Google Drive</td>
<td align="center" width="160"><img src="controller/src/assets/source-logos/dropbox.svg" alt="Dropbox" width="32" height="32"><br>Dropbox</td>
<td align="center" width="160"><img src="controller/src/assets/source-logos/box.svg" alt="Box" width="32" height="32"><br>Box</td>
</tr>
<tr>
<td align="center" width="160"><img src="controller/src/assets/source-logos/pcloud.png" alt="pCloud" width="32" height="32"><br>pCloud</td>
<td align="center" width="160"><img src="docs/assets/compatibility/folder.svg" alt="WebDAV" width="32" height="32"><br>WebDAV</td>
<td align="center" width="160"><img src="docs/assets/compatibility/folder.svg" alt="SMB" width="32" height="32"><br>SMB</td>
</tr>
</table>

클라우드는 유효한 토큰을 직접 입력해 파일을 탐색·재생하며 OAuth 간편 로그인·자동 갱신은 아직 없습니다. WebDAV는 직접 연결, SMB는 데스크톱 OS가 연결한 폴더를 사용합니다(Android 직접 SMB 제외).

[소스별 연결 방법과 지원 범위](docs/player-sources.ko.md) · [아이콘 출처·라이선스](docs/assets/compatibility/README.md)

## 실제 화면

![Music Core 재생 화면](site/dist/assets/player.png)

### 신호 경로

원본 파일, 서버 전송 형식, 플레이어 디코딩, OS 오디오, 출력 기기를 표시합니다. 조회할 수 없는 값은 미확인으로 표시합니다.

![신호 경로](site/dist/assets/signal-path.png)

[전송 품질 설정](site/dist/docs/quality.html)

### MusicBee·Navidrome 기록 가져오기

**설정 → 기록 가져오기**에서 서비스를 선택하고 **불러오기**를 실행합니다. 원본별 가져온 시각과 결과를 확인할 수 있습니다.

![기록 가져오기](site/dist/assets/history-import.png)

MusicBee와 Navidrome에서 쌓은 좋아요·별점·재생 횟수를 가져올 수 있습니다. 같은 자료를 다시 가져와도 재생 횟수가 중복으로 늘지 않습니다.

[가져오기 방법과 병합 규칙](docs/state-imports.ko.md)

### Windows 미니 재생기

<img src="site/dist/assets/mini-player.png" alt="Windows 미니 재생기" width="310">

캡처는 실제 실행 화면이며, 촬영 버전에 따라 현재 메뉴와 차이가 있을 수 있습니다.

## 설치와 시작

**개발 미리보기.** 비공개 저장소에 접근할 수 있는 계정으로 [0.4.5 Release](https://github.com/kimwoo666/Music-Core/releases/tag/v0.4.5)에서 Windows 설치 파일·Linux AppImage·Go Core·기존 서명의 Android APK와 대응 소스를 받습니다. 기존 portable 앱은 설치형으로 한 번 전환하고 이후 앱에서 다운로드·검증·설치 및 재시작으로 파일을 교체합니다. Android는 기존 앱을 삭제하지 않고 시스템 업데이트 설치를 승인합니다. 설정과 저장한 음악을 유지하며 안내는 닫거나 나중으로 미룰 수 있습니다. [설치형 업데이트](docs/player-installer-updates.ko.md) · [버전 관리와 배포](docs/releases.ko.md) · [변경 기록](CHANGELOG.md)

곡 전환 준비와 저장 원본을 사용하는 자동 온라인·오프라인 이어 듣기의 동작·검증 범위는 [플레이어 이어 듣기](docs/player-continuity.ko.md)에 정리했습니다.

- [시작하기](docs/getting-started.ko.md): 구성 선택과 첫 연결
- [개발 환경·빌드](docs/development.ko.md): 의존성 설치, 개발 실행, Windows·Linux·Android 패키징
- [설정 백업·업데이트](site/dist/docs/backup.html): 사용자 데이터 보관 범위

| 플랫폼 | 현재 범위 |
| --- | --- |
| Windows | Electron 앱, 원격 서버·로컬 Core, 미니 재생기, OS 어댑터 |
| Android 8.0+ | 공통 화면, Media3·MediaSession, 직접 서버 연결, 다운로드·캐시 |
| 웹 | Core 연결, 라이브러리·목록 관리, 브라우저 재생 |
| Linux x86_64 | Core 서버, Electron 플레이어·내장 로컬 Core·원격 서버/독립 로컬 파일·미니 재생기·PipeWire/PulseAudio 출력 조회. 0.3.97 배포본은 glibc 2.38 이상 필요. [실행·빌드](platforms/desktop/linux/README.md) |
| macOS·iOS | 미지원 |

서버: Go·PostgreSQL. 공통 화면: React·TypeScript·Vite. 데스크톱: Electron·OS 어댑터. Android: Kotlin·Media3. 기존 Python 코드는 호환성 검사와 참고를 위해 보존하며 현재 운영 서버와 배포한 내장 Core는 Python 서버 런타임을 사용하지 않습니다.

## 기능

| 분야 | 기능 |
| --- | --- |
| 탐색 | 앨범·아티스트·곡, [폴더 트리](docs/folder-browser.ko.md)·현재 폴더의 곡, [랜덤 믹스](docs/discovery.ko.md)(자동 앨범 목록·곡/앨범 전환·선택형 조건), 선택형 필터, 앨범·아티스트의 커버 그리드/목록 아이콘 전환, Ctrl+휠 커버 크기 조절(120–300px), 기본 앨범 보기인 디스크 스택 |
| 앨범·아티스트 정보 | 앨범 평점·좋아요, 속성·원본 태그 조회, 사용자 태그·커버 직접 지정, [개별 참여자 분리와 아티스트 소개·사진 연결](docs/artist-info-resolution.ko.md) |
| 재생 | 반복·셔플, 다음 곡에 추가, 큐 드래그 정렬, 편집 한 단계 되돌리기, 앨범 수록곡 선택 |
| 재생 화면 | [기본형·커버 집중형·스크롤 정보형](docs/player-scenes.ko.md) 아이콘 전환, 옆 재생목록, 실제 메타데이터 기반 정보 카드 |
| 가사 | 동기 가사, 줄 선택으로 재생 위치 이동, 표시 시간 보정 |
| 청취 설정 | 0.5~2배속, 취침 타이머, 이전 곡 버튼 동작 설정, 곡·앨범 ReplayGain, 지원 출력의 기본 이퀄라이저 |
| 기록 | 좋아요, 곡 목록에서 바로 지정하는 0.5점 별점, 청취 횟수, MusicBee·Navidrome 기록 가져오기 |
| 앨범 빠른 작업 | [커버 호버 재생·다음·큐 끝](docs/album-quick-actions.ko.md), 길게 눌러 섞기, 점 3개 메뉴, 선택 후 실행하는 곡 미리보기 |
| 목록 | 일반·스마트 재생목록, AND·OR·NOT 중첩 조건, 사용자 태그 |
| 믹스 | AutoDJ·Smart Radio·Playlist Mixer, 원본 가중치·아티스트·앨범 간격, AudioMuse 연동 |
| 전송 | 원본·FFmpeg 변환, 연결별 비트레이트 상한, 변환 캐시, 신호 경로 |
| Android | Media3·MediaSession, 다운로드·캐시, 스마트 목록 오프라인 갱신 |
| Windows | 미니 재생기, 출력 장치·OS 출력 형식·네트워크 조회, 로컬 음악 폴더 |
| Linux | x86_64 플레이어, 내장 로컬 Core, 미니 재생기, 독립 로컬 파일, PipeWire·PulseAudio 출력 조회 |

Core의 스마트 목록·기록 병합·공유 재생 세션은 자체 서버 기능입니다. 외부 서버 직접 연결에서는 해당 서버의 API와 별점·가사·변환 지원 범위를 따릅니다.

자체 서버와 데스크톱 내장 Core는 Go를 사용하며, PostgreSQL과 공통 React Controller로 라이브러리와 재생 화면을 제공합니다.

## 연결 방식

| 사용할 환경 | 구성 |
| --- | --- |
| PC·휴대폰에서 같은 Core 라이브러리 사용 | Music Core 서버 + 각 기기 플레이어 |
| Windows·Linux의 음악 폴더 재생 | 앱에 포함된 Core를 해당 PC에서 실행하거나 독립 파일 모드 사용 |

```text
Navidrome / OpenSubsonic ─── Windows · Linux · Android 플레이어
Music Core 서버 ─────────── Windows · Linux · Android · 웹 플레이어
```

자체 서버는 라이브러리 스캔, 목록·기록, 공유 큐와 음원 전송을 담당합니다. 소리 출력은 각 기기의 재생 엔진이 담당합니다. 외부 서버 직접 연결과 오프라인에서는 플레이어가 로컬 큐를 관리합니다.

Windows·Linux 로컬 모드는 별도 서버 없이 음악 폴더를 사용할 때 선택합니다. 앱에 포함된 Go Core는 별도 Python 설치가 필요 없습니다. 서버에 연결하는 플레이어마다 로컬 Core를 실행할 필요는 없습니다. 특정 NAS·VPN 서비스는 필수가 아닙니다. 변환 재생에는 별도 FFmpeg 실행 파일이 필요합니다.

자체 음악 폴더의 스캔·검색·커버·재생·기록·스마트 목록·규칙 기반 믹스는 Navidrome 없이 운영할 수 있습니다. Navidrome을 원격 음원 소스로 등록하거나 AudioMuse 음향 추천을 선택한 경우에는 해당 연결이 필요합니다.

[서버·저장소 연결](site/dist/docs/connect.html) · [Linux 서버 운영](site/dist/docs/server.html)

## 외부 서비스와 API

| 서비스·규격 | 사용 범위 | 연결 조건 |
| --- | --- | --- |
| [Navidrome](https://www.navidrome.org/) · [OpenSubsonic](https://opensubsonic.netlify.app/) | 외부 서버의 음악·커버·가사·목록·별점·재생 기록에 직접 연결. Core의 `/rest`에도 일부 호환 API 제공 | 사용자가 등록한 서버와 인증 정보. 모든 확장 API를 지원하는 것은 아님 |
| [Plex](https://www.plex.tv/) · [Emby](https://dev.emby.media/) · [Jellyfin](https://jellyfin.org/) · [Kodi JSON-RPC](https://kodi.wiki/view/JSON-RPC_API/v12) | 서비스의 기본 음악 목록·앨범·아티스트·검색·폴더와 원본 파일 재생 API | 해당 서버 주소와 유효한 인증 정보. 새 연결에서 변경한 좋아요·평점·목록·기록은 기기에 저장 |
| [Audiobookshelf API](https://api.audiobookshelf.org/) | 책·저자·목록·커버 조회와 개별 음원 파일 재생 | 서버 주소와 계정 또는 토큰. 책 전체 진행률·서버 재생 세션 동기화 미구현 |
| OneDrive · Google Drive · Dropbox · Box · pCloud | 공식 파일 API로 폴더·파일 목록 조회와 파일 재생 | 유효한 액세스 토큰 직접 입력. [앱 등록·Client ID 설명](docs/player-sources.ko.md#클라우드-액세스-토큰과-client-id). 공용 OAuth 등록·자동 갱신·음원 내부 태그/커버 스캔 미완료 |
| WebDAV · Samba/SMB | WebDAV PROPFIND·파일 GET, 데스크톱 OS의 공유 폴더 접근 | WebDAV 계정 또는 OS가 연결한 UNC/마운트 폴더. Android 직접 SMB 미지원 |
| [AudioMuse-AI](https://github.com/NeptuneHub/AudioMuse-AI) · [Navidrome 플러그인](https://github.com/NeptuneHub/AudioMuse-AI-NV-plugin) | 믹스의 선택형 음향 유사도 후보 | 현재는 Navidrome의 `sonicSimilarity` v1 / `getSonicSimilarTracks`와 Core 곡 ID 매핑을 사용. AudioMuse 직접 API 연결·자체 음향 분석은 미구현 |
| [MusicBrainz API](https://musicbrainz.org/doc/MusicBrainz_API) | 명시된 MusicBrainz 아티스트 ID로 유형·지역·활동 기간·외부 링크 조회 | 관리자가 아티스트의 소개·사진 가져오기/갱신을 요청할 때 Core에서 호출 |
| [Wikidata](https://www.wikidata.org/wiki/Wikidata:Data_access) · [Wikipedia / MediaWiki API](https://www.mediawiki.org/wiki/API:Main_page) | MusicBrainz 관계를 따라 소개 문서·요약·사진 주소 조회 | 위 정보 조회 때 사용. 캐시된 사진은 화면을 열 때 Wikimedia 이미지 서버에서 로드될 수 있음 |
| [MusicBee](https://getmusicbee.com/) | 기존 좋아요·별점·청취 횟수 가져오기 | 사용자가 제공한 자료 또는 Windows 가져오기 도구. 기본 재생 엔진으로 사용하지 않음 |
| [FFmpeg](https://ffmpeg.org/) | 서버·로컬 Core의 형식·샘플레이트·비트레이트 변환 | 변환 재생에 필요. 외부 실행 도구이며 원본 전송과 구분 |
| [Tailscale](https://tailscale.com/) | 선택형 원격 접속·신뢰 기기 확인 | 해당 접속 방식을 설정했을 때 로컬 CLI 사용. 일반 Core 연결에는 불필요 |
| Google 웹 검색 | 재생 중 곡의 아티스트·제목으로 검색 페이지 열기 | 사용자가 웹 검색을 누를 때 브라우저로 이동. 검색 API 호출은 없음 |

아티스트 기본 정보·라이브러리 목록 조회는 외부 소개 API를 자동 호출하지 않습니다. 소개 조회 결과는 24시간 캐시하며 외부 조회 실패 시 기존 정보를 유지합니다. 기본 가사는 파일 내 태그·같은 이름의 LRC/TXT 또는 연결한 서버에서 읽습니다.

외부 데이터의 출처·라이선스와 포함 라이브러리는 [THIRD_PARTY.md](THIRD_PARTY.md)에 정리했습니다. 음향 추천의 설정·실패 동작은 [믹스 문서](docs/discovery.ko.md), 호환 API 범위는 [OpenSubsonic 문서](docs/opensubsonic.ko.md)를 참고하세요.

## 제한과 검증

기본 이퀄라이저는 웹·Windows·Linux의 Web Audio와 지원되는 Android 오디오 세션에 적용됩니다. 곡·앨범 ReplayGain은 측정 태그가 있는 음악에 적용합니다. 고급 DSP, WASAPI 독점 모드·ASIO, 독립 오디오 Endpoint, 여러 출력의 동기 재생은 지원하지 않습니다. 모든 플랫폼의 gapless·크로스페이드를 보장하지 않습니다. Android 직접 SMB·독립 로컬 라이브러리, 클라우드 태그·커버 스캔과 OAuth 계정 로그인·자동 갱신은 아직 지원하지 않습니다. 새 외부 소스의 실계정 검증은 별도입니다. UI는 한국어 중심입니다.

Linux 0.3.97의 실행 검증 환경은 Ubuntu 24.04 x86_64 / WSLg입니다. 다른 배포판·네이티브 Wayland·Bluetooth·물리 DAC 지원 확인은 별도입니다. 내장 Core에도 FFmpeg를 포함하지 않으며, 원본 전송과 변환 재생의 의존성을 구분합니다.

원본 전송은 서버에서 플레이어까지의 구간을 뜻합니다. OS 믹서·Bluetooth·DAC 이후의 비트 퍼펙트 출력을 보장하지 않습니다. Bluetooth 기본 전송 상한은 사용자 정책이며 기기의 최대 음질 측정값이 아닙니다.

[성능 측정과 그래프](docs/performance.ko.md)에는 응답 시간, CPU·메모리, I/O·전송량과 측정 조건을 기록합니다. 제품 간 비교와 버전별 개선 수치는 해당 보고서에서 확인할 수 있습니다.

[플레이어 메모리 검토](docs/player-optimization.ko.md)는 Windows 독립 재생과 로컬 Core 포함 범위, Linux WSL 검사, Android의 구현·실기기 검증 여부를 구분합니다. USS·RSS 목표와 측정값을 확인할 수 있습니다.

구현·배포·실기기 확인 범위는 [개발 검증 기록](docs/implementation-audit.ko.md)에 구분합니다.

## 문서·기여·라이선스

[사용 문서](site/dist/docs/index.html) · [기여 방법](CONTRIBUTING.md) · [문제 해결](site/dist/docs/troubleshooting.html) · [README 참고 프로젝트](docs/readme-references.ko.md)

[GPL-3.0-or-later](LICENSE). 외부 구성 요소는 [THIRD_PARTY.md](THIRD_PARTY.md)에 정리했습니다.

Navidrome·Feishin 등의 공개 구현과 MusicBee·Symfonium 등의 동작을 참고한 범위는 [구현 참고 분석](docs/reference-review.ko.md)에 기록했습니다. 음악·앨범 커버·외부 소개와 사진에는 각각의 권리가 적용되며 프로젝트 소스의 GPL 라이선스에 포함되지 않습니다.

재생 화면은 [기본형·커버 집중형·가사·정보형](docs/player-scenes.ko.md)의 세 아이콘으로 바꿀 수 있습니다. 긴 이름은 영역 안에서 줄바꿈하며, 소개와 곡 참여 역할을 구분합니다.

앨범·재생 화면의 커버 확대는 필요할 때만 원본을 요청하고 닫으면 자원을 해제합니다. 목록의 작은 커버 캐시는 유지하며 원본은 새로 캐시하지 않습니다. [화면 사용법](docs/player-scenes.ko.md).


### 참여자 출처 확인 (0.3.97)

Core 연결의 아티스트 상세에서 **참여 정보 확인**으로 MusicBrainz 녹음·발매의 실제 참여자 ID와 역할을 검토·적용합니다. 작곡·작사·지휘만 있는 이름은 가수 목록에서 제외합니다. 원본 태그·음악 파일·수동 수정은 보존하며, 불확실한 판본은 자동 연결하지 않습니다. 외부 서버 직접 연결은 해당 서버가 제공한 참여자 관계를 사용합니다. [사용법과 확인 범위](docs/artist-info-resolution.ko.md).

재생 화면의 [자동 추천](docs/automatic-recommendation.ko.md)은 음향 분석을 우선 사용하고, 연결·분석 후보가 없으면 같은 아티스트·장르로 이어 듣습니다. 기존 음향 전용 믹스의 조건은 유지합니다.

[공통 플레이어 배치](docs/player-layout-consistency.ko.md)는 모바일·데스크톱의 재생·음량·가사·출력 순서를 통일하고 작은 화면의 곡 정보·좋아요를 보이게 합니다. 재생목록은 우하단에서 화면 위에 겹쳐 엽니다.
