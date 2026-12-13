# Music Core

[한국어](README.ko.md) · [Download 0.7.8](https://github.com/pigeon-brain/Music-Core/releases/tag/v0.7.8) · [Contributing](CONTRIBUTING.md) · [Screenshots](#player-views) · [Features](#features) · [Benchmarks](#benchmarks)

Music Core is a music player for Windows, Linux and Android with an optional self-hosted server. Connect to your existing library, or run the Go server to share your music, playlists and listening history across devices and the web.

<img src="docs/assets/desktop.png" alt="Now Playing with the cover of Lee Sang-eun’s second album and the track list" width="100%">

## What you can do

- **Keep your listening history.** Bring over MusicBee and Navidrome ratings, favorites and play counts. Find a favorite you haven’t played in months.
- **Pick one song or keep listening.** Select a search result to play just that track. Turn on automatic recommendations in the queue to keep music going after your picks.
- **Build a mix that changes with your library.** Combine genres, tags and half-star ratings in a smart playlist. Set artist spacing to avoid back-to-back repeats.
- **Check the audio path.** See when Core converts a file and which audio format the operating system reports.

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

## Player views

### Mobile and desktop mini player

The mobile player keeps the cover, rating and playback controls together. On desktop, switch to a floating mini player and pin it above other windows.

<p align="center"><img src="docs/assets/mobile.png" alt="Mobile player" width="36%"> &nbsp; <img src="docs/assets/mini-player.png" alt="Desktop mini player" width="46%"></p>

All three layouts show **이상은 – 사랑할꺼야** at 2:53. These are captures of the shared interface with sample data. The mobile view uses a phone-sized window. Album artwork belongs to its respective rights holders.

### Signal path

In this example, Core converts a 44.1 kHz FLAC file to 192 kbps MP3 for a metered connection. Expand a stage to see the conversion reason or the output format. Original streaming describes delivery to the player. The OS mixer, Bluetooth or DAC can still change the signal.

<p align="center"><img src="docs/assets/signal-path.png" alt="Example FLAC to MP3 conversion and output stages" width="670"></p>

### MusicBee and Navidrome history

Scan the same music in Core first. In **Settings → Import history**, select the source and review unmatched tracks. Ratings and favorites you set in Core take priority. Play counts are tracked per source, so the same play recorded by two services can count twice.

<img src="docs/assets/history-import.png" alt="MusicBee and Navidrome import choices and last import status" width="100%">

## Get started

**Download the 0.7.8 preview** · [Windows x64](https://github.com/pigeon-brain/Music-Core/releases/download/v0.7.8/MusicCore-0.7.8-Setup-x64-unsigned.exe) · [Linux x64](https://github.com/pigeon-brain/Music-Core/releases/download/v0.7.8/MusicCore-0.7.8-x64.AppImage) · [Android](https://github.com/pigeon-brain/Music-Core/releases/download/v0.7.8/MusicCore-0.7.8-dev.apk)

1. Run the unsigned Windows installer, make the Linux AppImage executable, or install the Android development APK. The interface is primarily in Korean.
2. On first launch, choose your source. To add another, open Settings → Storage → Add source (설정 → 저장소 → 소스 추가).
3. Enter the server address and credentials, confirm the connection and choose an album.

**Host your own library** · Download [Core for Linux](https://github.com/pigeon-brain/Music-Core/releases/download/v0.7.8/MusicCore-0.7.8-Core-linux-amd64.tar.gz) or [Core for Windows](https://github.com/pigeon-brain/Music-Core/releases/download/v0.7.8/MusicCore-0.7.8-Core-windows-amd64.zip). Set up PostgreSQL, add a music folder and run a scan. Then connect an app or open the web player.

### Choose a setup

| Platform | How to listen |
| --- | --- |
| Windows x64 | Play local files, run the bundled Core or connect to a server. Use the mini player while you work. |
| Linux x64 | Use the AppImage with local files, bundled Core or a remote server. Inspect PipeWire or PulseAudio output where available. |
| Android 8.0+ | Connect to a server, save music for offline use and control playback through Media3 and the system media session. |
| Web | Open your Core server in a browser to browse, manage playlists and play music. |

There are no native macOS or iOS builds in this release.

## Features

| Area | What’s available |
| --- | --- |
| Library | Albums, artists, songs, folder navigation, sortable lists, adjustable cover grids and disc stacks |
| Metadata | Separate artist credits, album ratings, custom artwork, user tags and source tags |
| Playback | Shuffle, repeat, play next, queue reordering, undo and configurable previous-track behavior |
| Now Playing | Standard, cover-focused and lyrics layouts, timed lyrics, line seeking and timing adjustment |
| Audio | Track or album ReplayGain, equalizer on supported outputs, playback speed and sleep timer |
| Playlists | Manual lists, nested AND / OR / NOT rules and smart playlists |
| Discovery | AutoDJ, Smart Radio, playlist mixing, source weighting and artist or album spacing |
| Offline | Saved tracks and playlists on supported sources, resumable desktop downloads when the source is unchanged |
| Streaming | Original files, per-connection limits and optional FFmpeg conversion |

## Connections and APIs

Core uses Go and PostgreSQL. It manages scanning, shared playback sessions and history. Direct connections and offline playback use a local queue. Ratings, lyrics and playlist editing depend on the connected service.

| Integration | Purpose |
| --- | --- |
| OpenSubsonic | Connect a compatible third-party player to Core using the supported REST endpoints. Music Core apps also use Core’s extended API. |
| AudioMuse | Add optional sound-based recommendations. The queue shows when artist or genre matching was used instead. |
| MusicBrainz and Wikidata | Look up artist information using linked identifiers. |
| FFmpeg | Convert formats or limit bitrate on Core. Install it separately for transcoding. |

## Benchmarks

[Historical measurements](docs/benchmarks.md) cover Windows playback memory and CPU, server response times against Navidrome and Go thumbnail generation. The results identify the versions tested and predate 0.7.8.

## Guides and project

[Getting started](docs/getting-started.ko.md) · [Recommendations](docs/recommendations.ko.md) · [OpenSubsonic](docs/opensubsonic.ko.md) · [Changelog](CHANGELOG.md) (Korean)

Guides in Korean · [Linux](deploy/go-linux/README.ko.md) · [Windows](deploy/go-windows/README.ko.md) · [Build from source](docs/development.ko.md) · [Release status](docs/releases.ko.md)

[License](LICENSE) · [Third-party notices](THIRD_PARTY.md)
