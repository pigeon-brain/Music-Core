# Selected anti-slop rules

- Source: https://github.com/dmmulroy/anti-slop
- Exact commit: `c44ef22ca116d0ba62a3ff663a0bd13a3f3fa40b` (package version 0.1.2).
- License: MIT; original copyright and permission notice retained in `LICENSE`.
- Review date: 2026-10-04.

Copied unchanged from upstream `src/`:

- `rules/no-array-filter-map.ts`
- `rules/no-reduce-accumulator-copy.ts`
- `rules/no-chained-type-assertions.ts`
- `shared/array-method.ts`

`index.ts` is Music Core's minimal registration of these three rules. The native
`oxc/no-accumulating-spread` companion completes the four selected checks.
Both `oxlint` and `@oxlint/plugins` are pinned development dependencies at 1.86.0.

Intentional deviations: warning severity; no default correctness/style preset;
no unrelated generic or Effect rules; no upstream installer, agent skill, or
automatic source cleanup. `unknown`, `typeof`, naming choices, mocking and
formatting are not restricted by this configuration.

Run `npm run lint` and `npm run lint:check` in `controller/`. The latter verifies
positive diagnostics, warning severity, and valid local accumulators / input
boundary checks. These checks do not establish a measured runtime improvement.

When updating, compare these files against this pinned commit, preserve local
registration/configuration, retain the license, and update Oxlint and its plugin
utilities together. Review and verify updates before replacing the files.
