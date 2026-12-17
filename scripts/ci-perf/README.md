# CI-PERF-02A offline prototype

No active workflow uses these tools. They are not a branch protection check.

* `node --test scripts/ci-perf/evidence.test.mjs`
* `node scripts/ci-perf/cli.mjs parse raw.jsonl invocation-manifest.json invocation.json`
* `node scripts/ci-perf/cli.mjs gate contract.json evidence.json gate-summary.json`

Capture Go test JSON with the original flags and actual exit status in an isolated experiment; the parse command consumes that raw file plus an invocation manifest (id, identity, mode, fixture, exitCode). It will not output Go Output payloads, but package/test names may themselves contain sensitive material: do not upload reports until redaction review. The original raw log is not copied by this utility. The evidence wrapper is {schema:1, identity, invocations:[invocation reports]}. The contract is {schema:1, identity, invocations:[{id,mode,fixture,packages:[{package,tests:[top-level names],noTests?:true,skip?:[{test,alternative,reason}]}]}]}. Identity includes repository, runId, attempt, headSha, checkoutSha, workflowSha, scopeHash, inventoryHash as strings; SHA fields must be lowercase hex (40/64 as appropriate). The contract must come from an independently trusted current-run inventory; the parser does not attest provenance or actual exit status and must not be used as a required check by itself. Alternate skip evidence must pass the same named case in the same package with current identity in the explicitly declared specialist invocation. No test-result caching is accepted by this prototype. Unknown or incomplete evidence fails closed.

Not implemented yet: trusted inventory generation, command capture wrapper, job/scope gate, artifact hashing/redaction, real Go event compatibility and runner experiments. No remote CI has been triggered for this branch.
