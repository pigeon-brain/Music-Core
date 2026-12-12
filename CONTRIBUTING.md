# Contributing to Music Core

Music Core is a development preview. Contributions may include bug reproductions, documentation, platform testing, or code changes. The app UI and most development documentation are currently in Korean.

## Report a bug

Include:

- App version, OS, and whether you used the browser or packaged app.
- Source type: local folder or Navidrome through Core.
- Reproduction steps, expected behavior, and actual behavior.
- Relevant logs with tokens, passwords, private addresses, and personal paths removed.
- For audio problems: source format, original/converted transmission, output device, and whether the failure occurs at startup, seeking, or track changes.

Do not attach a full user profile, database, or music files containing personal information. A small synthetic sample is preferable when a file is needed to reproduce a parser problem.

## Development

See the [development guide (Korean)](docs/development.ko.md). Keep library, playlist, and history behavior in the common Core and UI. Platform adapters handle packaging, native playback, file access, and OS observations.

Before redesigning a mature subsystem, inspect relevant established open-source implementations and record the source, version or commit, and applicable behavior. Respect their licenses; proprietary products can inform behavior and interaction design but are not source code to copy.

Keep changes focused. Explain what changed, why, and how the affected behavior was checked. Run relevant tests instead of repeating unrelated benchmark or device checks. Do not claim device verification from a build or unit test alone.

Do not commit credentials, private server addresses, developer-specific paths, user databases, or temporary reference installations. Preserve user data across upgrades and document any required migration.

Keep deployment notes and raw diagnostics outside the checkout. Use synthetic examples in documentation and screenshots.

In a full clone, review and run `python3 scripts/check-publication.py --install-hooks` to check staged files, messages and outgoing Git history locally. Run it again after reviewing changes to the scanner. The installer leaves custom hooks alone. The first push checks the reachable history. Later pushes reuse verified commit IDs while the rules stay the same. You can also check an exact release snapshot with `python3 scripts/check-publication.py --ref HEAD`.

## Documentation

Use concrete feature descriptions. Clearly distinguish supported, experimental, and unverified behavior. Avoid unsupported claims about performance, audio quality, or platform support. Performance reports must include conditions, units, and measured data.

## License

The project uses [GPL-3.0-or-later](LICENSE). Contributions must be compatible with that license. Retain required third-party notices and update [THIRD_PARTY.md](THIRD_PARTY.md) when adding dependencies or incorporated code.
