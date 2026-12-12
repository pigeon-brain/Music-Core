# Music Core

[English](README.md) · [0.7.8 다운로드](https://github.com/pigeon-brain/Music-Core/releases/tag/v0.7.8) · [기여하기](CONTRIBUTING.md)

Windows·Linux·Android에서 내 음악을 듣습니다. 쓰던 음악 서버에 바로 연결하거나, Music Core로 음악 폴더를 관리하고 웹에서도 재생할 수 있습니다.

## Music Core로 할 수 있는 일

- **쓰던 서버를 그대로 이용하세요.** 설치형 앱에서 서버에 직접 연결하고 지원하는 곡은 오프라인으로 보관하세요.
- **쌓아 둔 기록을 활용하세요.** 좋아요와 별점으로 다시 듣고 싶은 곡을 고르세요.
- **취향에 맞는 믹스를 만드세요.** 태그와 별점으로 곡을 모아 스마트 재생목록을 만들거나 자동 추천으로 이어 들으세요.
- **재생 경로를 확인하세요.** 원본 음원부터 전송 형식, 디코딩, 출력 기기까지 각 플랫폼이 제공하는 정보를 확인할 수 있습니다.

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

## 데스크톱과 모바일 화면

<p><img src="docs/assets/desktop.png" width="74%" alt="Music Core desktop"><img src="docs/assets/mobile.png" width="22%" alt="Music Core mobile"></p>

## 설치와 시작

**0.7.8 미리보기 다운로드** · [Windows x64](https://github.com/pigeon-brain/Music-Core/releases/download/v0.7.8/MusicCore-0.7.8-Setup-x64-unsigned.exe) · [Linux x64](https://github.com/pigeon-brain/Music-Core/releases/download/v0.7.8/MusicCore-0.7.8-x64.AppImage) · [Android](https://github.com/pigeon-brain/Music-Core/releases/download/v0.7.8/MusicCore-0.7.8-dev.apk)

1. Windows는 미서명 설치 파일을 실행하고, Linux는 AppImage에 실행 권한을 부여하세요. Android는 개발 서명 APK를 설치하세요.
2. 첫 실행 시 소스를 선택하세요. 다른 소스는 **설정 → 저장소 → 소스 추가**에서 연결합니다.
3. 서버 주소와 로그인 정보를 입력하고 연결을 확인한 뒤 원하는 앨범을 선택하세요.

**자체 서버 사용** · [Linux용 Core](https://github.com/pigeon-brain/Music-Core/releases/download/v0.7.8/MusicCore-0.7.8-Core-linux-amd64.tar.gz) 또는 [Windows용 Core](https://github.com/pigeon-brain/Music-Core/releases/download/v0.7.8/MusicCore-0.7.8-Core-windows-amd64.zip)를 내려받으세요. PostgreSQL을 준비하고 음악 폴더를 등록해 스캔한 뒤 앱이나 웹 플레이어로 접속하세요.

[시작하기](docs/getting-started.ko.md) · [Linux 설치](deploy/go-linux/README.ko.md) · [Windows 설치](deploy/go-windows/README.ko.md) · [빌드](docs/development.ko.md) · [버전별 검증 상태](docs/releases.ko.md)

[라이선스](LICENSE) · [외부 구성 요소](THIRD_PARTY.md)
