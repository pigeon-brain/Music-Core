# Music Core

[English](README.md) · [0.7.8 다운로드](https://github.com/pigeon-brain/Music-Core/releases/tag/v0.7.8) · [기여하기](CONTRIBUTING.md) · [화면 보기](#재생-화면) · [기능](#기능) · [성능 비교](#성능-비교)

Music Core는 Windows·Linux·Android에서 쓰는 음악 플레이어입니다. 기존 음악 서버에 바로 연결하거나, Go 서버에 음악 폴더를 등록해 여러 기기와 웹에서 재생목록과 청취 기록을 공유할 수 있습니다.

<img src="docs/assets/desktop.png" alt="이상은 2집 사랑할꺼야의 앨범 커버와 수록곡을 보여 주는 데스크톱 재생 화면" width="100%">

## Music Core로 할 수 있는 일

- **예전에 즐겨 듣던 곡 찾기** — MusicBee와 Navidrome에서 쌓은 좋아요·별점·재생 횟수를 가져와 한동안 듣지 않은 곡을 다시 찾을 수 있습니다.
- **한 곡만 듣거나 계속 이어 듣기** — 검색 결과에서 곡을 누르면 그 곡만 재생됩니다. 큐에서 자동 추천을 켜면 직접 고른 곡이 끝난 뒤 추천곡이 이어집니다.
- **취향에 맞는 믹스 만들기** — 장르·태그·반점 단위 별점을 조합해 스마트 재생목록을 만듭니다. 믹스에서는 같은 아티스트가 연달아 나오지 않도록 간격을 정할 수 있습니다.
- **음질 확인하기** — 원본이 전송 중에 변환됐는지, 운영체제가 어떤 형식으로 출력하는지 신호 경로에서 확인합니다.

## 호환 서비스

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

설치형 앱에서 서버를 선택하고 로그인하면 별도 Music Core 서버 없이 들을 수 있습니다.

### Core로 기록 가져오기

<table>
<tr>
<td align="center" width="160"><img src="docs/assets/compatibility/musicbee.png" alt="MusicBee" width="32" height="32"><br>MusicBee</td>
<td align="center" width="160"><img src="docs/assets/compatibility/navidrome.png" alt="Navidrome" width="32" height="32"><br>Navidrome</td>
</tr>
</table>

MusicBee와 Navidrome에서 쌓은 좋아요·별점·재생 횟수를 가져올 수 있습니다. 같은 자료를 다시 가져와도 재생 횟수가 중복으로 늘지 않습니다. MusicBee 기록은 가져오기를 실행할 때 반영됩니다.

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

클라우드는 유효한 토큰을 직접 입력해 파일을 탐색하고 재생합니다. OAuth 로그인과 자동 갱신은 지원하지 않습니다. WebDAV는 직접 연결하며 SMB는 Windows·Linux에 연결한 공유 폴더로 이용합니다.

[소스별 연결 안내](docs/player-sources.ko.md) · [아이콘 출처](docs/assets/compatibility/README.md)

## 재생 화면

### 모바일과 데스크톱 미니 재생기

모바일에서는 커버 아래에서 좋아요와 별점을 바로 바꿀 수 있습니다. 데스크톱에서는 미니 재생기로 전환해 다른 창 위에 고정할 수 있습니다.

<p align="center"><img src="docs/assets/mobile.png" alt="모바일 재생 화면" width="36%"> &nbsp; <img src="docs/assets/mini-player.png" alt="데스크톱 미니 재생기" width="46%"></p>

세 화면 모두 **이상은 2집 〈사랑할꺼야〉**의 2분 53초 지점입니다. 공통 플레이어에 예시 데이터를 넣어 캡처했고, 모바일은 휴대폰 크기의 창에서 촬영했습니다. 앨범 커버의 저작권은 원 권리자에게 있습니다.

### 신호 경로

아래 예시는 종량제 연결에서 44.1kHz FLAC을 192kbps MP3로 변환한 경우입니다. 각 단계를 누르면 변환 이유와 출력 형식을 볼 수 있습니다. 원본 전송은 서버에서 플레이어까지의 구간을 뜻하며 OS 믹서·Bluetooth·DAC에서 신호가 달라질 수 있습니다.

<p align="center"><img src="docs/assets/signal-path.png" alt="FLAC에서 MP3로 변환한 뒤 출력까지의 경로 예시" width="670"></p>

### MusicBee와 Navidrome 기록 가져오기

먼저 같은 음악을 Core에서 스캔합니다. **설정 → 기록 가져오기**에서 원본을 선택하고 연결되지 않은 곡을 확인하세요. Core에서 직접 지정한 별점과 좋아요가 우선합니다. 재생 횟수는 서비스별로 합산하므로 두 서비스에 모두 기록된 재생은 두 번 집계될 수 있습니다.

<img src="docs/assets/history-import.png" alt="MusicBee와 Navidrome 선택 및 최근 기록 가져오기 상태" width="100%">

## 설치와 시작

**0.7.8 미리보기 다운로드** · [Windows x64](https://github.com/pigeon-brain/Music-Core/releases/download/v0.7.8/MusicCore-0.7.8-Setup-x64-unsigned.exe) · [Linux x64](https://github.com/pigeon-brain/Music-Core/releases/download/v0.7.8/MusicCore-0.7.8-x64.AppImage) · [Android](https://github.com/pigeon-brain/Music-Core/releases/download/v0.7.8/MusicCore-0.7.8-dev.apk)

1. Windows는 미서명 설치 파일을 실행하고, Linux는 AppImage에 실행 권한을 부여하세요. Android는 개발 서명 APK를 설치하세요.
2. 첫 실행 시 소스를 선택하세요. 다른 소스는 **설정 → 저장소 → 소스 추가**에서 연결합니다.
3. 서버 주소와 로그인 정보를 입력하고 연결을 확인한 뒤 원하는 앨범을 선택하세요.

**자체 서버 사용** · [Linux용 Core](https://github.com/pigeon-brain/Music-Core/releases/download/v0.7.8/MusicCore-0.7.8-Core-linux-amd64.tar.gz) 또는 [Windows용 Core](https://github.com/pigeon-brain/Music-Core/releases/download/v0.7.8/MusicCore-0.7.8-Core-windows-amd64.zip)를 내려받으세요. PostgreSQL을 준비하고 음악 폴더를 등록해 스캔한 뒤 앱이나 웹 플레이어로 접속하세요.

### 환경별 사용 방법

| 플랫폼 | 사용 방법 |
| --- | --- |
| Windows x64 | 로컬 파일을 재생하거나 내장 Core 또는 원격 서버를 사용합니다. 작업 중에는 미니 재생기를 쓸 수 있습니다. |
| Linux x64 | AppImage에서 로컬 파일·내장 Core·원격 서버를 사용합니다. 지원 환경에서 PipeWire 또는 PulseAudio 출력 정보를 확인합니다. |
| Android 8.0 이상 | 서버에 연결하고 음악을 오프라인으로 보관합니다. Media3와 시스템 미디어 세션으로 재생을 제어합니다. |
| 웹 | 브라우저에서 Core에 접속해 음악을 탐색하고 재생목록을 관리하거나 곡을 재생합니다. |

이번 버전에는 macOS와 iOS 전용 앱이 없습니다.

## 기능

| 분야 | 지원 기능 |
| --- | --- |
| 라이브러리 | 앨범·아티스트·곡·폴더 탐색, 목록 정렬, 커버 크기 조절, 디스크 스택 |
| 음악 정보 | 참여 아티스트 구분, 앨범 별점, 커버 직접 지정, 사용자 태그와 원본 태그 |
| 재생 | 셔플·반복, 다음 곡에 추가, 큐 순서 변경과 되돌리기, 이전 곡 버튼 동작 설정 |
| 재생 화면 | 기본형·커버 집중형·가사 정보형, 동기 가사, 가사 줄 선택으로 이동, 표시 시간 보정 |
| 오디오 | 곡·앨범 ReplayGain, 지원 출력에서 이퀄라이저, 배속, 취침 타이머 |
| 재생목록 | 일반 목록, AND·OR·NOT 중첩 조건, 스마트 재생목록 |
| 음악 탐색과 추천 | AutoDJ, 스마트 라디오, 재생목록 믹스, 소스 가중치, 아티스트·앨범 간격 |
| 오프라인 | 지원 소스의 곡·목록 저장, 원본이 같을 때 데스크톱 다운로드 이어받기 |
| 스트리밍 | 원본 전송, 연결별 상한, FFmpeg 변환 |

## 연결과 API

Go와 PostgreSQL을 사용하는 Core가 스캔·공유 재생 세션·청취 기록을 관리합니다. 외부 서버 직접 연결과 오프라인 재생에서는 기기별 큐를 사용합니다. 별점·가사·재생목록 편집은 연결한 서비스에 따라 달라집니다.

| 연동 | 용도 |
| --- | --- |
| OpenSubsonic | 호환 플레이어에서 Core가 지원하는 REST API로 접속합니다. Music Core 앱은 자체 확장 API도 사용합니다. |
| AudioMuse | 음향 기반 추천을 선택할 수 있습니다. 아티스트·장르로 대신 선정한 경우 큐에서 확인할 수 있습니다. |
| MusicBrainz·Wikidata | 연결된 식별자로 아티스트 정보를 조회합니다. |
| FFmpeg | Core에서 형식을 변환하거나 비트레이트를 제한할 때 별도로 설치합니다. |

## 성능 비교

[버전별 측정 자료](docs/benchmarks.ko.md)에서 Windows 재생 중 메모리와 CPU 사용량, Navidrome과의 서버 응답 시간 비교, Go 썸네일 생성 시간을 확인할 수 있습니다. 모두 0.7.8 이전 버전의 결과입니다.

## 가이드와 프로젝트

[추천 이어 듣기](docs/recommendations.ko.md) · [OpenSubsonic](docs/opensubsonic.ko.md) · [변경 기록](CHANGELOG.md)

[시작하기](docs/getting-started.ko.md) · [Linux 설치](deploy/go-linux/README.ko.md) · [Windows 설치](deploy/go-windows/README.ko.md) · [빌드](docs/development.ko.md) · [버전별 검증 상태](docs/releases.ko.md)

[라이선스](LICENSE) · [외부 구성 요소](THIRD_PARTY.md)
