# TagLib property engine

The unmodified `taglib.wasm` is from `deluan/go-taglib` commit
`1975cb12f59d86048b8d07d04f9d6b4c80623c31`, the replacement used by the reviewed
Navidrome version. Its SHA-256 is
`62f8e3c89867931c89a9d4733ab6ef4db558a8b0d3ad82d5b3348083da4a1023`.
The upstream LGPL-2.1 license is retained in `LICENSE`.

The original bridge C++, CMake configuration, WASM patch and build script are
retained unchanged in `upstream/`. Fetch the exact source and its pinned TagLib
submodule to rebuild (WASI SDK, CMake and Binaryen are required):

The TagLib gitlink is `1b94b93762636ebe5733180c3e825be4621e4c7f`; its required
`3rdparty/utfcpp` gitlink is `63d64de49fd6b829f7c8694df5ab2ee625cb7134`
(Boost Software License 1.0). The Linux candidate companion source archive
contains both nested sources at these pins, original licenses and build recipes.
See `scripts/package_go_linux.py`; it verifies the source archives and embedded
WASM SHA before packaging. Source completeness and actual byte-identical WASM
rebuilding are distinct checks. Both have now been verified for these exact pins.

```sh
git clone https://github.com/deluan/go-taglib.git
cd go-taglib
git checkout 1975cb12f59d86048b8d07d04f9d6b4c80623c31
git submodule update --init --recursive
./build/build.sh /path/to/wasi-sdk
```

## Verified rebuild

The Linux development VM rebuilt the complete upstream source from the companion
source archive on 2026-10-07 UTC, including both nested submodules. It used the
unmodified upstream `build/build.sh`, WASI SDK 27 and Binaryen 124 (the versions
specified by upstream `build/Dockerfile`), with CMake 3.31.6 and GNU Make 4.4.1.
The official Linux tool downloads were checked against their release SHA-256:

| Tool archive | SHA-256 |
|---|---|
| `wasi-sdk-27.0-x86_64-linux.tar.gz` | `b7d4d944c88503e4f21d84af07ac293e3440b1b6210bfd7fe78e0afd92c23bc2` |
| `binaryen-version_124-x86_64-linux.tar.gz` | `0290c3779fedf592b8da0ded3032ff55c41a2b7bfa2d6bf7b7bac6f0e6e28963` |
| `cmake-3.31.6-linux-x86_64.tar.gz` | `5a1133ff103c71eb5120e2cc3de922733e7d8a26a98ae716397e8676adb367bf` |

The rebuilt output is 520,717 bytes and byte-identical to the embedded module,
with SHA-256 `62f8e3c89867931c89a9d4733ab6ef4db558a8b0d3ad82d5b3348083da4a1023`.
The property reader's boundary tests also passed using this rebuilt output:
WAV properties and descriptor offset, invalid MP3 recovery, cancellation and
retry, IO error propagation, memory/read/operation bounds and invalid seeks.
To exercise another rebuilt module without replacing the embedded source file:

```sh
cd server-go
MUSIC_GO_METADATA_TEST_WASM=/path/to/rebuilt/taglib.wasm \
  go test ./internal/metadatalib -run '^TestEmbeddedReaderBoundaries$' -count=1 -v
```

Rebuild logs, tool checksums and comparison results are retained locally. This
verification did not replace the operating binary or change user metadata.

This is source for a migration candidate. Release packaging must include the
complete corresponding source, the license and rebuild materials for the
embedded library, including the pinned TagLib submodule. No candidate executable
is distributed as a release yet.

Music Core's `reader.go` independently implements only this bridge's property
ABI. It uses Wazero 1.12.0 (Apache-2.0), with 1024 maximum WASM memory pages and
close-on-context-cancellation. Compilation is reused in memory; there is no
filesystem mount or disk compilation cache. IO failures and property-call
failures return errors. It does not call the tag writing API or use the original
Go wrapper's silent empty-properties fallback.

The Linux owner passes one validated read-only descriptor over a local Unix
socket, never an original path. The guest uses ReaderAt and a virtual offset, so
the caller's descriptor offset does not change. One worker handles at most 32
requests, exits after five idle seconds and is killed and waited for on timeout
or owner close. WASM linear memory and read limits are not process RSS limits;
the complete owner and worker must be measured together before claiming a
memory improvement.
