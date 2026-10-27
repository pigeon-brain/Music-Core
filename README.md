# Music Core

[한국어](README.ko.md) · [Getting started (Korean)](docs/getting-started.ko.md) · [Build (Korean)](docs/development.ko.md) · [Contributing](CONTRIBUTING.md)

Most linked usage and development guides are currently in Korean.

A Windows, Linux, Android, and web music player with a self-hosted music server. Manage music folders with Music Core, or connect the player directly to an existing Navidrome/OpenSubsonic server.

## What Music Core offers

- **Keep your existing server:** listen through the Windows, Linux, or Android app connected directly to your music server.
- **Keep using your listening records:** bring MusicBee and Navidrome favorites, ratings, and play counts into Core to help choose music.
- **Choose music your way:** use ratings, tags, smart conditions, and mixes, then continue listening with automatic recommendations.
- **Manage your own music folders:** run a Go Core library and inspect the source, stream, decoder, and output information in the signal path.

## Connect the services you already use

### Direct server connections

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

Browse and play from these servers in the Windows, Linux, or Android installed player. A separate Music Core server is not required.

### History import

<table>
<tr>
<td align="center" width="160"><img src="docs/assets/compatibility/musicbee.png" alt="MusicBee" width="32" height="32"><br>MusicBee</td>
<td align="center" width="160"><img src="docs/assets/compatibility/navidrome.png" alt="Navidrome" width="32" height="32"><br>Navidrome</td>
</tr>
</table>

Import favorites, ratings, and play counts into Core. MusicBee integration imports records; it is not a playback-server connection or automatic two-way sync.

### Cloud storage and shared folders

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

Cloud connections use a manually entered valid token for file browsing/playback; OAuth sign-in and automatic renewal are not implemented. WebDAV connects directly; SMB uses a desktop OS-connected folder (no direct Android SMB).

[Connection steps and source-specific scope](docs/player-sources.ko.md) · [Icon sources and licenses](docs/assets/compatibility/README.md)

## Screenshots

![Music Core playback screen](site/dist/assets/player.png)

### Signal path

Displays the source file, stream format, player decoding, OS audio, and output device. Values that cannot be observed remain unknown.

![Signal path](site/dist/assets/signal-path.png)

[Quality settings](site/dist/docs/quality.html)

### MusicBee and Navidrome history import

Select a service under Settings → Import history, then run Import. The UI shows the import time and result for each source.

![History import](site/dist/assets/history-import.png)

Import favorites, ratings, and play counts collected in MusicBee and Navidrome. Importing the same data again does not add those play counts a second time.

[Import steps and merge rules](docs/state-imports.ko.md)

### Windows mini player

<img src="site/dist/assets/mini-player.png" alt="Windows mini player" width="310">

Screenshots show actual running apps. Menu details may differ between the captured version and current builds.

## Install and get started

**Development preview.** With access to this private repository, download [0.4.5 installers](https://github.com/kimwoo666/Music-Core/releases/tag/v0.4.5), Go Core packages, and Android APK from GitHub Releases. Switch an older portable desktop build to the Windows installer or Linux AppImage once; subsequent installer builds support download, verification, replacement, and restart from the app. Android updates the existing app through its system installation confirmation. Settings and saved music are retained, and update prompts can be dismissed. [Installer updates](docs/player-installer-updates.ko.md) · [Version management](docs/releases.ko.md) · [Changelog](CHANGELOG.md). Setup and build documentation is currently in Korean.

- [Getting started](docs/getting-started.ko.md)
- [Development and builds](docs/development.ko.md)
- [Settings backup and updates](site/dist/docs/backup.html)

| Platform | Current scope |
| --- | --- |
| Windows | Electron app, remote servers/local Core, mini player, OS adapters |
| Android 8.0+ | Shared UI, Media3/MediaSession, direct connections, downloads/cache |
| Web | Core connection, library/playlist management, browser playback |
| Linux x86_64 | Core server, Electron player, bundled local Core, remote servers/standalone local files, mini player, PipeWire/PulseAudio output inspection. The 0.3.91 release requires glibc 2.38 or newer. [Run and build](platforms/desktop/linux/README.md) |
| macOS/iOS | Unsupported |

Server: Go and PostgreSQL; the operating server and released desktop Core no longer require a Python server runtime. Shared UI: React, TypeScript, Vite. Desktop: Electron and OS adapters. Android: Kotlin and Media3. Legacy Python code remains for reference and compatibility checks.

## Features

| Area | Features |
| --- | --- |
| Browsing | Albums, artists, tracks, folder tree and directory tracks, random albums, selectable filters, resizable cover grid, lists, disc stacks |
| Album and artist information | Album ratings/favorites, properties and source tags, user tags and manual artwork, artist credits and optional biographies |
| Playback | Repeat, shuffle, play next, drag to reorder the queue, one-step edit undo, select tracks from the current album |
| Lyrics | Synced lyrics, seek by selecting a line, timing offset |
| Controls | 0.5–2× speed, sleep timer, previous-track behavior, basic equalizer on supported outputs |
| History | Favorites, half-star ratings, play counts, MusicBee and Navidrome imports |
| Playlists | Regular and smart playlists, nested AND/OR/NOT conditions, user tags |
| Mixes | AutoDJ, Smart Radio, Playlist Mixer, source weights, artist/album spacing, AudioMuse integration |
| Streaming | Original files or FFmpeg conversion, connection-specific bitrate limits, conversion cache, signal path |
| Android | Media3, MediaSession, downloads/cache, smart-playlist offline updates |
| Windows | Mini player, output-device/OS-format/network inspection, local music folders |
| Linux | x86_64 player, bundled local Core, mini player, standalone local files, PipeWire/PulseAudio output inspection |

Core smart playlists, history merging, and shared playback sessions require Core. Direct connections depend on the external server's APIs and support for ratings, lyrics, and transcoding.

The self-hosted server and bundled desktop Core use Go, PostgreSQL, and the shared React Controller.

## Connections

| Environment | Configuration |
| --- | --- |
| Shared Core library across devices | Music Core server and players |
| Music folders on a Windows or Linux PC | Run the bundled Core or use standalone local-file mode |

```text
Navidrome / OpenSubsonic ─── Windows · Linux · Android players
Music Core server ───────── Windows · Linux · Android · web players
```

Core manages scans, playlists, history, shared queues, and streaming. Each device handles audio output. Direct-server and offline modes use a local player queue.

Windows and Linux local mode runs Core with the app for local folders. The bundled Go Core does not require a separate Python installation. Players connected to a remote Core do not each need a local Core. No particular NAS or VPN service is required. Transcoding requires a separate FFmpeg executable.

Scanning, search, artwork, playback, history, smart playlists, and rule-based mixes for Core's own music folders work without Navidrome. A configured Navidrome remote music source or AudioMuse sonic recommendation source requires its external connection.

[Server connections](site/dist/docs/connect.html) · [Linux server operations](site/dist/docs/server.html)

## External services and APIs

| Service or protocol | Use | Connection requirements |
| --- | --- | --- |
| [Navidrome](https://www.navidrome.org/) / [OpenSubsonic](https://opensubsonic.netlify.app/) | Direct access to an external server's music, artwork, lyrics, playlists, ratings, and listening records. Core also exposes a subset of compatible APIs under `/rest` | User-configured server and credentials; not every extension is supported |
| [AudioMuse-AI](https://github.com/NeptuneHub/AudioMuse-AI) / [Navidrome plugin](https://github.com/NeptuneHub/AudioMuse-AI-NV-plugin) | Optional sonic similarity candidates for mixes | Currently uses Navidrome's `sonicSimilarity` v1 / `getSonicSimilarTracks` and mapped Core track IDs. No direct AudioMuse API adapter or built-in audio analysis |
| [MusicBrainz API](https://musicbrainz.org/doc/MusicBrainz_API) | Artist type, location, lifespan, and external links by explicit MusicBrainz artist ID | Core calls it when an administrator requests an artist biography/photo refresh |
| [Wikidata](https://www.wikidata.org/wiki/Wikidata:Data_access) / [Wikipedia / MediaWiki API](https://www.mediawiki.org/wiki/API:Main_page) | Follow MusicBrainz relationships to article summaries and photo URLs | Used for the requested information refresh. Cached photo URLs may load from Wikimedia image servers when displayed |
| [MusicBee](https://getmusicbee.com/) | Import existing favorites, ratings, and play counts | User-provided data or Windows import tools; not the default playback engine |
| [FFmpeg](https://ffmpeg.org/) | Server/local Core format, sample-rate, and bitrate conversion | External executable required for transcoding, separate from original streaming |
| [Tailscale](https://tailscale.com/) | Optional remote access and trusted-device verification | Local CLI when configured; not required for ordinary Core connections |
| Google web search | Open a search for the current track's artist and title | Opens the browser on explicit request; no search API integration |

Basic artist details and library browsing do not automatically call external biography APIs. Requested information is cached for 24 hours; failed refreshes preserve existing information. Lyrics come from embedded tags, matching LRC/TXT files, or the connected music server.

See [THIRD_PARTY.md](THIRD_PARTY.md) for data attribution and dependencies, [mix documentation](docs/discovery.ko.md) for sonic recommendations, and [OpenSubsonic documentation](docs/opensubsonic.ko.md) for compatibility scope.

## Limitations and measurements

The basic equalizer uses Web Audio on web/Windows/Linux and supported Android audio sessions. Track/album ReplayGain is available for tagged music. Advanced DSP, WASAPI exclusive mode, ASIO, standalone audio endpoints, and synchronized multi-output playback are unsupported. Gapless and crossfade are not guaranteed across all platforms. Direct SMB and an independent Android local library are not supported yet. The UI is primarily Korean.

Linux 0.3.91 execution is verified on Ubuntu 24.04 x86_64 / WSLg. Other distributions, native Wayland, Bluetooth, and physical DACs need separate verification. The bundled Core does not include FFmpeg; original streaming and transcoding have different requirements.

Original streaming describes the server-to-player connection. It does not guarantee bit-perfect output after the OS mixer, Bluetooth, or DAC. The default Bluetooth bitrate limit is a user policy, not a measurement of a device's maximum audio quality.

The [performance report and graphs](docs/performance.ko.md) record response times, CPU/memory, I/O, transfer volume, and test conditions. Version improvements and product comparisons are documented there.

Implementation, deployment, and physical-device checks are distinguished in the [verification record](docs/implementation-audit.ko.md).

## Documentation, contributing, and license

[Documentation](site/dist/docs/index.html) · [Contributing](CONTRIBUTING.md) · [Troubleshooting](site/dist/docs/troubleshooting.html)

[GPL-3.0-or-later](LICENSE). See [THIRD_PARTY.md](THIRD_PARTY.md) for external components.

Public implementations from Navidrome/Feishin and observed behavior from MusicBee/Symfonium are documented in the [implementation reviews](docs/reference-review.ko.md). Music, album artwork, external biographies, and photos retain their respective rights and are not licensed by this project's source-code GPL.
