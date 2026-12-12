# Music Core

[한국어](README.ko.md) · [Download 0.7.8](https://github.com/pigeon-brain/Music-Core/releases/tag/v0.7.8) · [Contributing](CONTRIBUTING.md)

Listen to your own music on Windows, Linux and Android. Connect to a server you already use, or host your music folders with Music Core and listen in a browser too.

## What you can do

- **Keep your library where it is.** Connect the installed player directly to your existing server and save supported tracks for offline listening.
- **Bring your listening history along.** Use the ratings and favorites you’ve already collected to choose what to play.
- **Build a mix.** Filter by tags and ratings, save smart playlists or let recommendations continue the queue.
- **See what you hear.** Follow a track from its original format through streaming and decoding to the output device, where the platform reports it.

## Compatible services

### Connect directly to a server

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

Choose a server in the installed app and sign in. You can listen without running a separate Music Core server.

### Import listening history into Core

<table>
<tr>
<td align="center" width="160"><img src="docs/assets/compatibility/musicbee.png" alt="MusicBee" width="32" height="32"><br>MusicBee</td>
<td align="center" width="160"><img src="docs/assets/compatibility/navidrome.png" alt="Navidrome" width="32" height="32"><br>Navidrome</td>
</tr>
</table>

Import favorites, ratings and play counts from MusicBee and Navidrome. Importing the same data again leaves play counts unchanged. MusicBee imports run on demand.

### Browse cloud storage and shared folders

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

Cloud drives require a current token entered manually. OAuth sign-in and automatic renewal are unavailable. WebDAV connects directly. SMB requires a share mounted on Windows or Linux.

[Connection guide (Korean)](docs/player-sources.ko.md) · [Icon credits](docs/assets/compatibility/README.md)

## Desktop and mobile

<p><img src="docs/assets/desktop.png" width="74%" alt="Music Core desktop"><img src="docs/assets/mobile.png" width="22%" alt="Music Core mobile"></p>

## Get started

**Download the 0.7.8 preview** · [Windows x64](https://github.com/pigeon-brain/Music-Core/releases/download/v0.7.8/MusicCore-0.7.8-Setup-x64-unsigned.exe) · [Linux x64](https://github.com/pigeon-brain/Music-Core/releases/download/v0.7.8/MusicCore-0.7.8-x64.AppImage) · [Android](https://github.com/pigeon-brain/Music-Core/releases/download/v0.7.8/MusicCore-0.7.8-dev.apk)

1. Run the unsigned Windows installer, make the Linux AppImage executable, or install the Android development APK. The interface is primarily in Korean.
2. On first launch, choose your source. To add another, open Settings → Storage → Add source (설정 → 저장소 → 소스 추가).
3. Enter the server address and credentials, confirm the connection and choose an album.

**Host your own library** · Download [Core for Linux](https://github.com/pigeon-brain/Music-Core/releases/download/v0.7.8/MusicCore-0.7.8-Core-linux-amd64.tar.gz) or [Core for Windows](https://github.com/pigeon-brain/Music-Core/releases/download/v0.7.8/MusicCore-0.7.8-Core-windows-amd64.zip). Set up PostgreSQL, add a music folder and run a scan. Then connect an app or open the web player.

Guides in Korean · [Linux](deploy/go-linux/README.ko.md) · [Windows](deploy/go-windows/README.ko.md) · [Build from source](docs/development.ko.md) · [Release status](docs/releases.ko.md)

[License](LICENSE) · [Third-party notices](THIRD_PARTY.md)
