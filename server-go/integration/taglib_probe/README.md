# Synthetic TagLib comparison

This separate module is a development probe. The production `server-go/go.mod`
does not depend on TagLib, and local scan jobs do not invoke this program.

It uses the exact Navidrome fork reviewed in `docs/reference-review.ko.md`:
`go.senan.xyz/taglib v0.11.1`, replaced by `deluan/go-taglib`
`1975cb12f59d86048b8d07d04f9d6b4c80623c31` (LGPL-2.1).
Module source, including its license and embedded WASM, is fetched by normal Go
module tooling. No Navidrome GPL source was copied into this probe.
Wazero v1.12.0 is Apache-2.0; golang.org/x/sys v0.46.0 is BSD-3-Clause.

## Reproduce

1. Use the Core Python environment to run `integration/local_metadata_fixture.py`
   with an empty disposable directory whose basename starts with
   `local-metadata-corpus`, an explicit FFmpeg path, and an output manifest path.
   The generator uses real `core.scanner.extract` and records versions and SHA.
2. Create a probe input JSON array with `filename` and `sha256` from every
   manifest `cases` item with a nonempty filename. Retain the full oracle manifest
   for comparison. Unavailable encoders remain explicitly untested.
3. Build this module. Set TMP/TEMP/TMPDIR to an owned temporary directory before
   running, to keep the library's compilation cache disposable. Run with
   `-directory <owned corpus> -manifest <probe array>` and save stdout as JSON.
   Apply an external process timeout: the upstream WASM call uses Background
   context and this probe is not a production resource containment worker.
4. Run `integration/local_metadata_compare.py --fixture <oracle manifest>
   --observations <saved stdout JSON> --output <comparison JSON>`.
5. Keep the manifest, observations and comparison. Remove the owned synthetic
   audio directory, executable and compilation cache after use.

The probe opens regular files read only, checks the expected SHA before reading,
closes each TagLib handle and checks the SHA afterwards. This is evidence for
these synthetic cases, not a general claim of metadata fidelity or safety for
arbitrary malformed music. Case-folded raw equality is a diagnostic only;
normalized metadata, units, invalid-input handling and value preservation need
their own adapter. Results and limitations: `docs/go-local-scan-boundary.ko.md`.
