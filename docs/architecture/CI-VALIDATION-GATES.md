# CI Validation Gates

## Core principle

A gate must match the failure mode it is intended to catch. A Windows installer build cannot replace a Go/PG17 integration test for a backend state-machine bug; a TypeScript build cannot prove that a browser API exists in the minimum supported WebView2 runtime.

Keep the existing Go Backend job as one job. Do not split it into selectively chosen integration-test subsets to save time; the complete Go test suite remains the backend gate.

## Change-type matrix

| Change type | Required validation | Notes |
|---|---|---|
| Go backend behavior | Go CI: gofmt, vet, full unit/integration tests, build; PG17 integration when affected | Keep one Go Backend job. Do not replace the full suite with selected tests. |
| React / TypeScript page | `tsc --noEmit` + `vite build` | If a change introduces a new browser/Web API whose support depends on the bundled WebView2 runtime, run Windows `check_only` as well. This is a code-review decision and cannot be reliably inferred from filenames. |
| CSS / UI layout | Frontend build | For shared layout or major visual changes, attach before/after screenshots to the PR. A Windows build does not validate visual quality. |
| Database migration | Fresh apply + repeated apply + upgrade from the previous formal release schema | The PG17 job starts from an empty database and the restart-persistence tests re-apply migrations. The old-schema upgrade rehearsal is a separate required proof: until an automated previous-release fixture is added, attach the rehearsal result to the migration PR. Do not claim that a fresh-database run proves an upgrade path. Automating this gate is tracked in [Issue #145](https://github.com/Fan6512/una-seller/issues/145). |
| Chrome extension | MV3 syntax/tests/package build | Keep the existing Browser Extension MV3 job. |
| Tauri / Rust native logic | Windows `check_only` | Runs frontend build plus `cargo test --locked`; does not create an installer. |
| Tauri config, capabilities, icons, version or installer configuration | Windows default test NSIS | Exercises the native configuration and installer packaging path without production signing. |
| Installer signing, updater or OTA workflow | Windows `signed_smoke` | Uses an ephemeral signing key and isolated loopback updater; never uses the production signing key. |
| Formal desktop release tag | Full Windows release workflow | Uses the protected production environment and production signing material, verifies the signature, then stages a GitHub Release draft for owner review. |

## Windows validation tiers

The existing Windows workflow keeps its three manual/PR tiers and release path:

1. **`check_only`** — install frontend dependencies, generate icons, run `npm run build`, and run `cargo test --locked`. No NSIS installer is produced.
2. **Default test NSIS** — build the local API when applicable and produce an unsigned test NSIS installer. This is the normal gate for Tauri packaging/configuration changes.
3. **`signed_smoke`** — build a signed NSIS artifact with an ephemeral key and loopback updater configuration. It validates signing/updater plumbing without touching production keys or the production update feed.
4. **Release tag** — full production-signed build and draft-release verification. This is not a substitute for the PR tiers.

The `workflow_dispatch` `check_only` input is also the required manual path when a React/TypeScript change introduces a new WebView2-sensitive browser API. Changes to `apps/desktop/package.json` or `package-lock.json` are classified as `check_only` automatically.

## Single source of truth for path scope

`scripts/ci/changed-scopes.sh` defines the path classifier. For a pull request, the Windows gate executes the copy from the trusted base commit (write `git show <base-sha>:scripts/ci/changed-scopes.sh` to a unique temporary file under `$RUNNER_TEMP`, then pipe the changed-path list to `bash "$classifier_path"`; this keeps classifier source and changed paths on separate streams), never the candidate PR copy. The PR copy is used only by `scripts/ci/test-scopes.sh` for self-tests. If the base classifier cannot be fetched, materialized or executed, or its Windows output is missing or inconsistent, the gate fails closed to `signed_smoke`. Its outputs are:

- `backend`, `desktop`, `extension`, and `persistence` for the existing CI module gates.
- `windows` to decide whether a Windows runner is required.
- `windows_mode` to select `check_only`, `test_nsis`, or `signed_smoke`.

The Windows scope rules are deliberately conservative:

- Ordinary React/TypeScript source and CSS under `apps/desktop/src/**`, plus frontend tests, use the normal frontend CI and do not start a Windows runner by default.
- Tauri/Rust source, Cargo manifests/lockfiles, build script, and npm manifests/lockfiles select `check_only`.
- Tauri configuration, capabilities, icons, Windows/NSIS/installer configuration select default test NSIS.
- Windows workflow, other unclassified workflow files, desktop deployment/updater/OTA configuration select `signed_smoke`.
- Backend-only changes do not trigger Windows QA.
- Documentation-only changes do not trigger Windows QA.
- An unclassified path defaults to `windows=true` and the strongest tier, `signed_smoke`. Missing or invalid comparison data also fails closed to `signed_smoke`.

The path classifier is covered by `scripts/ci/test-scopes.sh`. Each case checks both the regular and temporary-file invocation against the same expected output. The test count is computed automatically. Keep those self-tests in sync whenever path rules change.

The base classifier protects against accidental changes to the candidate classifier, but candidate self-tests currently run earlier in the same job. This is defense in depth, not strong isolation from untrusted PR code; separate runner/job and workflow trust boundaries require a follow-up.

## Reusing a successful Windows validation SHA

For each same-repository PR, the Windows workflow maintains one machine-readable evidence comment identified by:

`<!-- una-seller-windows-validation -->`

After a successful Windows run, the comment records the actual validated source commit SHA, tier, and workflow run URL. The Windows build checkout is explicitly pinned to `github.event.pull_request.head.sha` for PRs (and `github.sha` otherwise); local API revision checks use the same expected source SHA. GitHub's synthetic `refs/pull/<number>/merge` commit is not labelled as the validated source SHA. On later PR updates:

1. Read the most recent recorded successful validation SHA.
2. For a PR, compare against the actual source-branch commit `github.event.pull_request.head.sha`, not GitHub's synthetic `github.sha` merge commit. Fetch `refs/pull/<number>/head` and verify it matches that exact SHA.
3. Run `git diff --name-only <validated_sha>..<pr_head_sha>` through `changed-scopes.sh`. If no prior validation exists, compare the PR head tree with the event's base SHA.
4. If `windows=false`, retain the original successful validation SHA and record that the current PR head remains covered because no Windows-triggering path changed. Tree comparison also handles force-pushed PR branches safely.
5. If `windows=true`, run the tier selected by the changed paths. Only after the Windows job succeeds is the validation SHA advanced to the actual PR head SHA.
6. If the validation SHA cannot be fetched, the PR head ref cannot be verified, the comparison base or its trusted classifier is unavailable, or the scope output is invalid, fail closed and run the strongest Windows tier rather than reusing stale evidence.

A documentation-only or other non-Windows commit therefore does not invalidate a previous Windows result. A Windows-triggering change always does. The SHA and comparison range remain visible in the PR comment for review.

## Review boundaries

- A green Windows result proves only the tier named in its evidence comment. `check_only` is not an installer/signature test; test NSIS is not a signed updater test; `signed_smoke` is not a production release.
- A green Go/PG17 result does not replace real Mercado Libre sample validation or production migration approval.
- A successful migration upgrade rehearsal must identify the previous formal release schema used, the migration range applied, and the post-upgrade checks performed.
- CI gates do not authorize production deployment, database migration, signing, OTA publication, or Mercado Libre write operations.
