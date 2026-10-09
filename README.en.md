# Music Core

[한국어](README.md) · [Getting started](docs/getting-started.ko.md) · [Build](docs/development.ko.md) · [Contributing](CONTRIBUTING.md)

A Windows, Linux, Android, and web music player with a self-hosted music server. Manage music folders with Music Core, or connect the player directly to an existing Navidrome/OpenSubsonic server.

![Music Core playback screen](site/dist/assets/player.png)

**Development preview.** [Versioned downloads](https://github.com/kimwoo666/Music-Core/releases) require access to this private repository. Phone verification of the latest Android build for extended background playback, Bluetooth, Android Auto, and offline use is paused at the user's request.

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

## Screenshots

### Signal path

Displays the source file, stream format, player decoding, OS audio, and output device. Values that cannot be observed remain unknown.

![Signal path](site/dist/assets/signal-path.png)

[Quality settings](site/dist/docs/quality.html)

### MusicBee and Navidrome history import

Select a service under Settings → Import history, then run Import. The UI shows the import time and result for each source.

![History import](site/dist/assets/history-import.png)

- Favorites: union of external records; explicit Core values take priority.
- Ratings: highest external value; explicit Core values take priority.
- Play counts: cumulative counts per service plus Core playback records.
- Reimporting: updates the source snapshot without adding its cumulative count again.

MusicBee 10 + Navidrome 3 + Core 2 = 15 plays. Importing the same MusicBee data again still gives 15. Playback events recorded in two different services are not deduplicated across those services.

[Import and merge rules](site/dist/docs/import.html)

### Windows mini player

<img src="site/dist/assets/mini-player.png" alt="Windows mini player" width="310">

Screenshots show actual running apps. Menu details may differ between the captured version and current builds.

## Connections

| Environment | Configuration |
| --- | --- |
| Existing Navidrome/OpenSubsonic server | Register its address and account in the Windows, Linux, or Android player |
| Shared Core library across devices | Music Core server and players |
| Music folders on a Windows or Linux PC | Run the bundled Core or use standalone local-file mode |

```text
Navidrome / OpenSubsonic ─── Windows · Linux · Android players
Music Core server ───────── Windows · Linux · Android · web players
```

Core manages scans, playlists, history, shared queues, and streaming. Each device handles audio output. Direct-server and offline modes use a local player queue.

Windows and Linux local mode runs Core with the app for local folders. The 0.3.91 Linux release includes a native Linux Core executable and does not require a separate Python installation. Players connected to a remote Core do not each need a local Core. No particular NAS or VPN service is required. Transcoding requires a separate FFmpeg executable.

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

## Setup and development

Download [0.4.2 installers](https://github.com/kimwoo666/Music-Core/releases/tag/v0.4.2), Go Core packages, and Android APK from GitHub Releases. Switch an older portable desktop build to the Windows installer or Linux AppImage once; subsequent installer builds support download, verification, replacement, and restart from the app. Android updates the existing app through its system installation confirmation. Settings and saved music are retained, and update prompts can be dismissed. [Installer updates](docs/player-installer-updates.ko.md) · [Version management](docs/releases.ko.md) · [Changelog](CHANGELOG.md). Setup and build documentation is currently in Korean.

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

## Limitations and measurements

The basic equalizer uses Web Audio on web/Windows/Linux and supported Android audio sessions. Track/album ReplayGain is available for tagged music. Advanced DSP, WASAPI exclusive mode, ASIO, standalone audio endpoints, and synchronized multi-output playback are unsupported. Gapless and crossfade are not guaranteed across all platforms. Direct SMB and an independent Android local library are not supported yet. The UI is primarily Korean.

Linux 0.3.91 execution is verified on Ubuntu 24.04 x86_64 / WSLg. Other distributions, native Wayland, Bluetooth, and physical DACs need separate verification. The bundled Core does not include FFmpeg; original streaming and transcoding have different requirements.

Original streaming describes the server-to-player connection. It does not guarantee bit-perfect output after the OS mixer, Bluetooth, or DAC. The default Bluetooth bitrate limit is a user policy, not a measurement of a device's maximum audio quality.

The [performance report and graphs](docs/performance.ko.md) record response times, CPU/memory, I/O, transfer volume, and test conditions. Version improvements and product comparisons are documented there.

## Documentation, contributing, and license

[Documentation](site/dist/docs/index.html) · [Contributing](CONTRIBUTING.md) · [Troubleshooting](site/dist/docs/troubleshooting.html)

[GPL-3.0-or-later](LICENSE). See [THIRD_PARTY.md](THIRD_PARTY.md) for external components.

Public implementations from Navidrome/Feishin and observed behavior from MusicBee/Symfonium are documented in the [implementation reviews](docs/reference-review.ko.md). Music, album artwork, external biographies, and photos retain their respective rights and are not licensed by this project's source-code GPL.
