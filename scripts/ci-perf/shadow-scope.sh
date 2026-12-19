#!/usr/bin/env bash
# Candidate only: the existing trusted ordinary/Windows scope classifier is unchanged.
# These exact files belong to the isolated CI-PERF tooling; the shadow workflow
# separately forces full validation when its own workflow or gate/scope code changes.
# Unknown paths still go to the original fail-closed classifier.
set -euo pipefail
classifier="$(cd "$(dirname "$0")/../ci" && pwd)/changed-scopes.sh"
while IFS= read -r path || [[ -n "$path" ]]; do
  case "$path" in
    .github/workflows/ci-perf-offline-smoke.yml) ;;
    .github/workflows/ci-perf-shadow.yml) ;;
    scripts/ci-perf/README.md) ;;
    scripts/ci-perf/archive-specialist.mjs) ;;
    scripts/ci-perf/archive.mjs) ;;
    scripts/ci-perf/archive.test.mjs) ;;
    scripts/ci-perf/archive/ci-perf-02a-experiment.yml) ;;
    scripts/ci-perf/archive/ci-perf-02a-smoke.yml) ;;
    scripts/ci-perf/binding.mjs) ;;
    scripts/ci-perf/binding.test.mjs) ;;
    scripts/ci-perf/bounded-process.mjs) ;;
    scripts/ci-perf/bounded-process.test.mjs) ;;
    scripts/ci-perf/capture-core.mjs) ;;
    scripts/ci-perf/capture-core.test.mjs) ;;
    scripts/ci-perf/capture.mjs) ;;
    scripts/ci-perf/cli.mjs) ;;
    scripts/ci-perf/diagnostic.mjs) ;;
    scripts/ci-perf/evidence.mjs) ;;
    scripts/ci-perf/evidence.test.mjs) ;;
    scripts/ci-perf/experiment-request.json) ;;
    scripts/ci-perf/experiment.mjs) ;;
    scripts/ci-perf/fixture-cli.mjs) ;;
    scripts/ci-perf/fixture.mjs) ;;
    scripts/ci-perf/fixture.test.mjs) ;;
    scripts/ci-perf/native-smoke.test.mjs) ;;
    scripts/ci-perf/observe-runtime.mjs) ;;
    scripts/ci-perf/specialist-contract.mjs) ;;
    scripts/ci-perf/specialist-contract.test.mjs) ;;
    scripts/ci-perf/toolchain.mjs) ;;
    scripts/ci-perf/toolchain.test.mjs) ;;
    scripts/ci-perf/trusted-run.mjs) ;;
    scripts/ci-perf/workflow-contract.test.mjs) ;;
    *) printf '%s\n' "$path" ;;
  esac
done | bash "$classifier"
