# Go pilot distribution notices

Retain these files when distributing the experimental Go server, together with
Music Core's GPL-3.0-or-later LICENSE and corresponding source. Current desktop
and Android installers do not include this server.

| Component | Version | Included license |
|---|---|---|
| Go runtime and standard library | 1.27.1 | Go-LICENSE.txt; Go-PATENTS.txt |
| github.com/fernet/fernet-go | v0.0.0-20240119011108-303da6aec611 | fernet-LICENSE.txt (MIT) |
| github.com/jackc/pgx/v5 | v5.11.0 | pgx-LICENSE.txt |
| github.com/jackc/pgpassfile | v1.0.0 | pgpassfile-LICENSE.txt |
| github.com/jackc/pgservicefile | v0.0.0-20240606120523-5a60cdf6a761 | pgservicefile-LICENSE.txt |
| github.com/jackc/puddle/v2 | v2.2.2 | puddle-LICENSE.txt |
| golang.org/x/text | v0.42.0 | text-LICENSE.txt; text-PATENTS.txt |
| golang.org/x/image | v0.46.0 | image-LICENSE.txt; image-PATENTS.txt |
| golang.org/x/sync | v0.23.0 | sync-LICENSE.txt; sync-PATENTS.txt |
| github.com/tetratelabs/wazero | v1.12.0 | wazero-LICENSE.txt; wazero-NOTICE.txt (Apache-2.0) |
| golang.org/x/sys | v0.48.0 | sys-LICENSE.txt; sys-PATENTS.txt |
| Embedded TagLib WASM and bridge | go-taglib 1975cb12f59d86048b8d07d04f9d6b4c80623c31; TagLib 1b94b93762636ebe5733180c3e825be4621e4c7f | ../internal/metadatalib/LICENSE and UPSTREAM.md; complete corresponding sources in the companion source archive |

Original dependency files are copied without changes. Exact module checksums
are in ../go.sum. No Navidrome source is included.

Linux candidate packages include all notices here, Controller production
dependency notices, original logo notices and a companion source archive.
FFmpeg/PostgreSQL/Tailscale are external tools, not bundled executables or
libraries. The native FFmpeg artwork worker is not bundled by this package.
