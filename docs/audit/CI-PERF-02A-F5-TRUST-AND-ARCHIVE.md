# CI-PERF-02A — F5 trust and archive contract

Status: historical isolated F5 integration PASS at 2dd58bf4; R1 closeout candidate, GATE_NOT_ENABLED. No protected gate, repository permission, required-check, production or deployment change. See final historical evidence in [F1–F5 review](CI-PERF-02A-F1-F5-REVIEW.md).

## S1: cross-job evidence closure
Each lane emits one canonical SHA256 envelope with exact run, attempt, head and fixture identity. Normal/Race preserve source inventory, package and top-level test status, subtest counts, actual process outcome and private raw/stderr/manifest digests. Specialist evidence is projected from actual step logs with exact top-level PASS names, package terminals, no skip/fail/cache, all restart phases and all three WH rounds. Existing specialist shell assertions remain mandatory. Observer requires all eight GitHub job conclusions for the current attempt and every lane artifact, then matches every pending case to the actual required specialist phases. Non-Race specialty evidence does not become Race coverage. No universal skip waiver.

## S2: protected trust root design (deployment deferred to 02E)
Candidate code, workflows, artifacts, logs and success reports are not an independent trusted root. SHA256 is an integrity check, not authenticity. The current observer is read-only and diagnostic. A repository administrator must verify branch protection, required checks, rulesets and authorized actors before transition; prior API query returned 403. In 02E use a reviewed, immutable verifier revision from a protected source, isolated from the candidate. Treat candidate data as untrusted, independently select approved run/attempt/checkout/workflow, derive scope and required inventory from an approved contract, validate bounded artifacts and exact GitHub job results. Do not execute candidate code or dependencies in a privileged verifier. Preserve existing required checks during shadow evaluation. Require explicit approval for changeover and tested rollback. No production credentials or write permission in candidate tests. This design does not claim that a protected verifier exists or has been authorized.

## S3: fixture
Bind allowlisted mode switches, effective GOOS/GOARCH/CGO/GOFLAGS/GOWORK/GOVERSION, Node and runner OS/architecture, actual disposable PostgreSQL 17 image/version and hash of container ID. Validate loopback DB but never serialize its URL. Check before and after each lane; inventory/capture use the fixture digest. Require distinct service IDs and matching PostgreSQL image/version and Go environment across lanes. Restart phases and S3 source are bound by the tested workflow. Not comprehensive host or supply-chain attestation.

## S4: bounded capture
Linux normal/Race/overhead capture and direct A/B subprocess use combined 128 MiB streamed output cap and 30-minute deadline; terminate dedicated process group on resource failure. Reject partial evidence. Inventory commands retain existing bounded maxBuffer and timeout. Existing specialist shell commands are unchanged under isolated job timeout. This is not a general filesystem quota or a security sandbox; detached descendants and other filesystem writes are outside its guarantees.

## S5: archive
Only the generated redacted per-lane JSON files and closure report are uploaded for seven days. No raw stdout/stderr, arbitrary environment dump, database URL, credentials or dynamic subtest suffixes in these artifacts. Raw capture is deleted after local replay; existing specialist job logs retain their prior behavior. Missing, wrong-attempt, duplicate or malformed artifacts fail. The archive supports case/phase and timing review, not raw forensic reconstruction or signed attestation.

## Revalidation
F3/F4 historical run 49966898160 remains valid for ba2f5edc. S1/S3/S4/S5 alter executable evidence/measurement behavior, so new exact-head experiments must verify the modified path, including actual artifact upload/download, fixture parity and A/B overhead. No existing business CI modification. Independent review and admin evidence remain mandatory before protected rollout.

### Toolchain freeze after actual runner drift
For the F5 revalidation, pin Go 1.26.12 and Node 22.24.0, disable automatic Go toolchain switching, and pin the observed PG17.12 registry image digest. Verify effective versions and local container image ID against pinned reference before/after, then check cross-lane Go, Node, PG and runner parity. Drift and unknown exceptions remain fail-closed; diagnostic messages expose only an allowlisted static reason code. The earlier mixed-version integration run remains failed and cannot be promoted.

## R1 disposition
The final pinned run 49987405949 attempt 1 and smoke 49987405908 passed at 2dd58bf48bf50666940a7ff576ed462921b05909; earlier revalidation requirements above are historical. The closeout candidate does not rerun the eight lanes. Unknown-job/run-level trust tightening and administrator protection evidence remain deferred to the formal gate (02E); no protected acceptance is inferred. Only allowlisted diagnostic codes are emitted by the two additional CLI catch paths; unknown errors use internal-error. Original experiment and smoke workflows are archived byte-for-byte outside .github/workflows; archived content is not executable CI.
