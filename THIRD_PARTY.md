# Third-party components, services, and data

Music Core's original source is provided under GNU GPL version 3 or any later version; see [LICENSE](LICENSE). The MusicBee bridge has its own [MIT license](platforms/musicbee/LICENSE). Dependencies and retrieved data retain their respective licenses.

## Libraries and runtimes

This table lists the main components. It is not an exhaustive inventory of transitive libraries, native codecs, or each platform runtime's third-party code. The installed package license files and the exact distributed build's notices remain authoritative. The Python audio metadata library is **quodlibet/Mutagen**.

| Component | Use | License | Upstream |
|---|---|---|---|
| Mutagen | Audio tags, embedded artwork and lyrics | GPL-2.0-or-later | [quodlibet/mutagen](https://github.com/quodlibet/mutagen) |
| FastAPI, Pydantic | Core API and data validation | MIT | [FastAPI](https://github.com/fastapi/fastapi), [Pydantic](https://github.com/pydantic/pydantic) |
| SQLAlchemy, Alembic | Database access and migrations | MIT | [SQLAlchemy](https://github.com/sqlalchemy/sqlalchemy), [Alembic](https://github.com/sqlalchemy/alembic) |
| Uvicorn, Starlette, HTTPX | HTTP server and client | BSD-3-Clause | [Uvicorn](https://github.com/encode/uvicorn), [Starlette](https://github.com/encode/starlette), [HTTPX](https://github.com/encode/httpx) |
| Psycopg / psycopg-binary | PostgreSQL driver | LGPL-3.0-only | [psycopg/psycopg](https://github.com/psycopg/psycopg) |
| Pillow | Cover processing | MIT-CMU; bundled native libraries have additional licenses | [python-pillow/Pillow](https://github.com/python-pillow/Pillow) |
| cryptography | Backup encryption | Apache-2.0 OR BSD-3-Clause | [pyca/cryptography](https://github.com/pyca/cryptography) |
| React, React DOM, TypeScript, Vite | Shared Controller UI and build tools | MIT | [React](https://github.com/facebook/react), [TypeScript](https://github.com/microsoft/TypeScript), [Vite](https://github.com/vitejs/vite) |
| dnd-kit | Queue drag and drop | MIT | [clauderic/dnd-kit](https://github.com/clauderic/dnd-kit) |
| idb | Browser IndexedDB access | ISC | [jakearchibald/idb](https://github.com/jakearchibald/idb) |
| Lucide React | UI icons | ISC, with MIT notices for Feather-derived portions | [lucide-icons/lucide](https://github.com/lucide-icons/lucide) |
| Electron, Chromium, Node.js | Windows/Linux shell and browser runtime | Electron and Node.js: MIT; Chromium and bundled third parties: multiple licenses | [Electron](https://github.com/electron/electron), [Chromium](https://chromium.googlesource.com/chromium/src/), [Node.js](https://github.com/nodejs/node) |
| music-metadata 11.12.3 | Desktop standalone audio metadata | MIT | [Borewit/music-metadata, reviewed source](https://github.com/Borewit/music-metadata/tree/894a9e83668aedd85a430f3a5ef4e025e107645d) |
| atomically, Ajv | Desktop settings writes and validation | MIT | [atomically](https://github.com/fabiospampinato/atomically), [Ajv](https://github.com/ajv-validator/ajv) |
| .NET runtime, NAudio.Wasapi | Windows output device probe | MIT, plus .NET third-party notices | [.NET](https://github.com/dotnet/runtime), [NAudio](https://github.com/naudio/NAudio) |
| AndroidX Core, WebKit, WorkManager, Media3 | Android shell, background work and playback | Apache-2.0 | [AndroidX](https://android.googlesource.com/platform/frameworks/support/), [Media3 license](https://github.com/androidx/media/blob/1.10.1/LICENSE) |
| Kotlin coroutines, OkHttp | Android asynchronous work and HTTP transport | Apache-2.0 | [Coroutines](https://github.com/Kotlin/kotlinx.coroutines), [OkHttp](https://github.com/square/okhttp) |
| Tink Android | Verification of the publisher signature on player update feeds | Apache-2.0 | [Tink Java](https://github.com/tink-crypto/tink-java/tree/v1.24.0) |
| Python | Core runtime | PSF license and included third-party licenses | [Python license](https://docs.python.org/3/license.html) |
| Go 1.27.1 | Experimental server runtime and standard library | BSD-3-Clause, plus bundled third-party notices | [Go source](https://go.dev/dl/), [included notices](server-go/licenses/Go-LICENSE.txt) |
| fernet-go 20240119011108-303da6aec611 | Experimental Go server reads existing encrypted remote-source credentials | MIT | [fernet/fernet-go](https://github.com/fernet/fernet-go/tree/303da6aec611527ea06a4f2aeff243625e6ccba5), [included license](server-go/licenses/fernet-LICENSE.txt) |
| pgx v5.11.0, pgpassfile v1.0.0, pgservicefile 20240606120523, puddle v2.2.2 | Experimental server PostgreSQL protocol and pool | MIT | [jackc/pgx](https://github.com/jackc/pgx), [included license texts](server-go/licenses/README.md) |
| golang.org/x/text v0.42.0, x/sync v0.23.0 | Unicode normalization and pool synchronization | BSD-3-Clause with patent grant | [Go subrepositories](https://go.googlesource.com/), [included notices](server-go/licenses/README.md) |
| golang.org/x/image v0.46.0 | Experimental Go artwork WebP header parsing; tests decode synthetic thumbnail fixtures | BSD-3-Clause with patent grant | [Go image source](https://go.googlesource.com/image/), [included license](server-go/licenses/image-LICENSE.txt), [patent grant](server-go/licenses/image-PATENTS.txt) |
| PyInstaller | Frozen Core packaging | GPL with bootloader exception | [PyInstaller license](https://pyinstaller.org/en/stable/license.html) |
| Unicode 15.1 data | Shared smart-rule normalization and full case folding | Unicode License V3 | [Unicode data and verification](docs/local-rule-parity.ko.md), [included license](controller/public/Unicode-LICENSE.txt) |

Dependency declarations and version records:

- Core: [pyproject.toml](pyproject.toml), [requirements.lock](requirements.lock).
- Experimental Go server: [go.mod](server-go/go.mod), [go.sum](server-go/go.sum). Not bundled in current OS installers.
- Controller: [package.json](controller/package.json), [package-lock.json](controller/package-lock.json).
- Desktop: [package.json](platforms/desktop/package.json), [package-lock.json](platforms/desktop/package-lock.json), [OutputProbe.csproj](platforms/desktop/native/windows/OutputProbe.csproj).
- Android: [app/build.gradle.kts](platforms/android/app/build.gradle.kts).

Notices already kept in the source tree include:

- [dnd-kit notice](controller/public/assets/third-party-notices.txt) and [idb notice](controller/public/THIRD_PARTY_NOTICES.txt).
- [.NET license](platforms/desktop/Dotnet-LICENSE.txt) and [.NET third-party notices](platforms/desktop/Dotnet-THIRD-PARTY-NOTICES.txt).
- [NAudio license](platforms/desktop/NAudio-LICENSE.txt) and [Node.js license and notices](platforms/desktop/native/taskbar/include/LICENSE-Node.txt).

Distributions must retain the license texts and notices of the components actually included, and provide corresponding source where their licenses require it. This overview and its upstream links do not replace those distribution obligations or the license files supplied by Electron, Python, .NET, and native dependencies.

## External services and protocols

### Bundled source logos

The shared connection chooser uses existing product logos. Original files are kept in `controller/src/assets/source-logos`; [source URLs, SHA-256 hashes and authors](controller/public/assets/source-logos/provenance.json) and [distribution notices](controller/public/assets/source-logos/NOTICE.txt) are included with the Controller. They are bundled locally, with no runtime logo CDN requests. Original asset bytes are unchanged; monochrome SVGs use CSS masks in the brand color.

| Logos | Asset source | License / rights |
|---|---|---|
| Plex, Emby, Box, Dropbox, Kodi | Simple Icons, fixed commit in the provenance record | CC0-1.0; brand trademarks retained |
| Jellyfin | Jellyfin UX repository | CC BY-SA 4.0; attribution and full license included |
| OpenSubsonic | OpenSubsonic API repository | Apache-2.0; full license included |
| Audiobookshelf | Audiobookshelf repository | GPL-3.0; original asset source and full license included |
| Google Drive, OneDrive, pCloud | Respective official product sites/CDNs | Vendor copyrights and trademarks retained; no GPL relicensing or endorsement claimed |

Generic folder, local Core, WebDAV and SMB icons continue to use Lucide. README compatibility grids reuse these source logos and add the official Navidrome/MusicBee icons and a generic Lucide folder; see [README icon sources and rights](docs/assets/compatibility/README.md).


| Service or tool | Current integration | Licensing / source |
|---|---|---|
| Navidrome / OpenSubsonic | Optional remote music source. The player can connect directly; Core also exposes a supported subset of `/rest` endpoints. | Navidrome is a separate GPL-3.0 server, not bundled: [Navidrome](https://github.com/navidrome/navidrome). Protocol: [OpenSubsonic](https://opensubsonic.netlify.app/). |
| AudioMuse-AI and its Navidrome plugin | Optional acoustic recommendations through Navidrome's `sonicSimilarity` extension and `getSonicSimilarTracks`, with remote IDs mapped to Core tracks. A direct AudioMuse API adapter is not implemented. | Separate AGPL-3.0 projects: [AudioMuse-AI](https://github.com/NeptuneHub/AudioMuse-AI), [NV plugin](https://github.com/NeptuneHub/AudioMuse-AI-NV-plugin). See [Navidrome integration documentation](https://www.navidrome.org/docs/usage/integration/audiomuse/). |
| MusicBee | Optional data import and Windows bridge. | Proprietary application, installed separately: [MusicBee](https://getmusicbee.com/). The Music Core bridge license is linked above. |
| FFmpeg | Configured external executable for Core transcoding; the undeployed Go artwork worker candidate also dynamically links system libavcodec/libavutil/libswscale and uses its libwebp encoder. Original-file streaming does not require transcoding. | LGPL/GPL terms depend on the exact build: [FFmpeg legal information](https://ffmpeg.org/legal.html). No system FFmpeg library binary is bundled with the candidate source. Electron also includes its own media components, including `ffmpeg.dll`, covered by that runtime's notices. |
| Tailscale | Optional CLI-assisted remote access and trusted-device identification. | Installed separately: [Tailscale](https://github.com/tailscale/tailscale). Normal local Core operation does not require it. |
| Google web search | Opens a browser search for the selected track and artist. | No Google Search API or SDK is used. |

Core's local library scan, covers, search, playback records, smart lists, and rule-based mixes can operate without Navidrome. A configured remote source or AudioMuse via the Navidrome plugin still requires that service. Direct integrations with Snapcast, Last.fm, Genius, and LRCLIB are not currently implemented; a connected remote server may use additional services itself.

## Retrieved metadata, text, and images

Artist information refresh can use the following public sources. It is explicitly requested by an administrator; normal artist list/detail reads do not trigger these metadata API requests. Results are cached for 24 hours, MusicBrainz requests are spaced at least 1.05 seconds apart, and a failed refresh preserves previously cached information. These metadata requests do not upload audio files.

| Source | Retrieved information | Data and attribution terms |
|---|---|---|
| MusicBrainz / MetaBrainz | Artist identity, aliases, recording/release ordered credits and composer/lyricist/remixer/conductor relationships using actual source IDs | Most core data is CC0; supplementary data has separate terms, including CC BY-NC-SA 3.0. Do not assume every returned field is CC0. See [About MusicBrainz](https://musicbrainz.org/doc/About), [data licenses](https://musicbrainz.org/doc/About/Data_License), and [API documentation](https://musicbrainz.org/doc/MusicBrainz_API). |
| Wikidata | Structured links to Wikipedia articles | Structured data is CC0: [Wikidata licensing](https://www.wikidata.org/wiki/Wikidata:Licensing). |
| Wikipedia / MediaWiki API | Artist biography extract, article URL and thumbnail URL | Text is generally CC BY-SA 4.0, subject to the source page's exceptions. Preserve attribution, a license link, and applicable modification notices when reusing it. See [Wikimedia Terms of Use, section 7](https://foundation.wikimedia.org/wiki/Policy:Terms_of_Use#7._Licensing_of_Content) and [MediaWiki API](https://www.mediawiki.org/wiki/API:Main_page). |

The artist UI links to the source article and labels Wikipedia text with its license. Images have **file-specific licenses**: a Wikipedia text license does not establish an image's license. Check the original file page, author, and license before redistributing an image. Cached thumbnail URLs may cause the artist screen to load images from `upload.wikimedia.org` when viewed. Music Core's source license does not grant rights to external biographies or photos.

Lyrics currently come from embedded tags, matching local `.lrc` / `.txt` files, or a connected server. Audio, album artwork, lyrics, and screenshots containing such media retain their own rights; the repository's GPL license does not license that content.

## Implementation references

### Linux standalone Go candidate

The native Linux server embeds the TagLib WASM property engine from
`deluan/go-taglib` commit `1975cb12f59d86048b8d07d04f9d6b4c80623c31` (LGPL-2.1),
with its exact TagLib submodule `1b94b93762636ebe5733180c3e825be4621e4c7f`.
TagLib's nested UTF-8 C++ dependency is `nemtrif/utfcpp` commit
`63d64de49fd6b829f7c8694df5ab2ee625cb7134` (Boost Software License 1.0);
that source and license also accompany the package.
The original bridge, patch, build script and full TagLib source accompany the
candidate in its source archive. The embedded WASM SHA-256 is
`62f8e3c89867931c89a9d4733ab6ef4db558a8b0d3ad82d5b3348083da4a1023`.
TagLib's upstream LGPL/MPL notices are retained in that source; the bridge's
LGPL license and rebuilding/replacing instructions are included with the runtime.
See [the upstream record](server-go/internal/metadatalib/UPSTREAM.md).

The Go1.27.1 runtime/stdlib and vendored pgx, Fernet, x/image, x/text, x/sys,
x/sync dependencies retain their original licenses/patent notices.
Wazero1.12.0's Apache-2.0 LICENSE and NOTICE are included. Exact versions and
module checksums are in server-go/go.mod/go.sum; runtime notice inventory is in
[server-go/licenses](server-go/licenses/README.md). The source archive contains
the Go runtime/standard library source and `go mod vendor` output used by the build.
Controller production/transitive dependency licenses and original logo notices
are included with the runtime. Node/Electron/Python/PostgreSQL/FFmpeg binaries
and the optional native FFmpeg artwork worker are not bundled by this package.
An externally selected FFmpeg build retains its own build-dependent LGPL/GPL
terms; see [FFmpeg's licensing page](https://ffmpeg.org/legal.html).

These are development candidate artifacts, not a claim of operating replacement
or a0.4.0 release. Full source/recipe packaging is verified separately from
byte-identical WASM rebuilding and actual service/OS deployment. The pinned
TagLib WASM has now been rebuilt from the complete nested source and verified
byte-identical; tool versions, checksums and reader checks are recorded in
[UPSTREAM.md](server-go/internal/metadatalib/UPSTREAM.md).

### Development-only local metadata probe

`server-go/integration/taglib_probe` is an isolated synthetic comparison module,
not a production server dependency. It uses `go.senan.xyz/taglib v0.11.1`, replaced
by [deluan/go-taglib](https://github.com/deluan/go-taglib/tree/1975cb12f59d86048b8d07d04f9d6b4c80623c31)
commit `1975cb12f59d86048b8d07d04f9d6b4c80623c31`, under LGPL-2.1, with embedded
TagLib WASM. Source and license are obtained through the Go module cache; the
probe executable is not included in releases. Wazero v1.12.0 is Apache-2.0 and
golang.org/x/sys v0.46.0 is BSD-3-Clause. Production adoption or distribution
requires its own license/source/rebuild packaging. See the module README and
`docs/go-local-scan-boundary.ko.md` for the observed incompatibilities.

### Development-only lint tooling

`controller/tools/oxlint/anti-slop/` includes three selected rules and one shared
helper from [dmmulroy/anti-slop](https://github.com/dmmulroy/anti-slop), commit
`c44ef22ca116d0ba62a3ff663a0bd13a3f3fa40b`, under MIT. The original notice is
preserved in [LICENSE](controller/tools/oxlint/anti-slop/LICENSE); the selected
scope and modifications are recorded in [UPSTREAM.md](controller/tools/oxlint/anti-slop/UPSTREAM.md).
Oxlint and `@oxlint/plugins` 1.86.0 are MIT development dependencies. This tooling
runs explicitly during development and is not part of playback execution.

Public source from projects such as Navidrome and Feishin, and observed behavior in products such as MusicBee and Symfonium, are documented in [the implementation review](docs/reference-review.ko.md). A design reference is not automatically a runtime dependency. Any incorporated source must retain its applicable upstream license and notices.

Product names and trademarks belong to their respective owners. These references do not imply affiliation or endorsement.


Recording/release correction is a separate explicit administrator action. It searches public track/album titles and durations, retrieves verified participant IDs, and shows a review before applying derived credits. It does not upload audio or private file paths. Lookup responses are transient; applied evidence and source links persist alongside the derived artist index. Preview tokens expire after 15 minutes and are bounded to eight previews/2MiB in total; requests share the MusicBrainz rate limit (at least 1.1 seconds apart). This feature does not bulk download MusicBrainz or automatically rewrite tags.
