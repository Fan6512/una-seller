import {test} from 'node:test';
import assert from 'node:assert/strict';
import {spawnSync} from 'node:child_process';
import {fileURLToPath} from 'node:url';

const old = fileURLToPath(new URL('../ci/changed-scopes.sh', import.meta.url));
const candidate = fileURLToPath(new URL('./shadow-scope.sh', import.meta.url));
const run = (script, paths) => {
  const p = spawnSync('bash',[script],{input:paths.join('\n')+'\n',encoding:'utf8'});
  assert.ifError(p.error);
  assert.equal(p.status,0,p.stderr);
  return p.stdout;
};
const offline = [
  ".github/workflows/ci-perf-offline-smoke.yml",
  ".github/workflows/ci-perf-shadow.yml",
  "scripts/ci-perf/README.md",
  "scripts/ci-perf/archive-specialist.mjs",
  "scripts/ci-perf/archive.mjs",
  "scripts/ci-perf/archive.test.mjs",
  "scripts/ci-perf/archive/ci-perf-02a-experiment.yml",
  "scripts/ci-perf/archive/ci-perf-02a-smoke.yml",
  "scripts/ci-perf/binding.mjs",
  "scripts/ci-perf/binding.test.mjs",
  "scripts/ci-perf/bounded-process.mjs",
  "scripts/ci-perf/bounded-process.test.mjs",
  "scripts/ci-perf/capture-core.mjs",
  "scripts/ci-perf/capture-core.test.mjs",
  "scripts/ci-perf/capture.mjs",
  "scripts/ci-perf/cli.mjs",
  "scripts/ci-perf/diagnostic.mjs",
  "scripts/ci-perf/evidence.mjs",
  "scripts/ci-perf/evidence.test.mjs",
  "scripts/ci-perf/experiment-request.json",
  "scripts/ci-perf/experiment.mjs",
  "scripts/ci-perf/fixture-cli.mjs",
  "scripts/ci-perf/fixture.mjs",
  "scripts/ci-perf/fixture.test.mjs",
  "scripts/ci-perf/native-smoke.test.mjs",
  "scripts/ci-perf/observe-runtime.mjs",
  "scripts/ci-perf/specialist-contract.mjs",
  "scripts/ci-perf/specialist-contract.test.mjs",
  "scripts/ci-perf/toolchain.mjs",
  "scripts/ci-perf/toolchain.test.mjs",
  "scripts/ci-perf/trusted-run.mjs",
  "scripts/ci-perf/workflow-contract.test.mjs"
];
const legacy = [
  'docs/architecture/DELIVERY.md','apps/desktop/src/App.tsx',
  'apps/desktop/src/WorkingDraftEditor.tsx','apps/desktop/src/PublishedListingsPage.tsx',
  'apps/desktop/src/publishedListings.css','backend/internal/httpapi/orders.go',
  'backend/migrations/0005_meli_order_purchases.sql','backend/internal/collections/collections.go',
  'apps/browser-extension/content.js','.github/workflows/ci.yml',
  'scripts/ci/changed-scopes.sh','scripts/ci/test-scopes.sh','unknown-root-config.toml','',
  'backend/internal/notifications/worker.go','backend/internal/meli/order_notifications.go',
  'backend/internal/meli/order_coordination.go','apps/desktop/src-tauri/src/lib.rs',
  'apps/desktop/src-tauri/Cargo.toml','apps/desktop/package-lock.json',
  'apps/desktop/src-tauri/tauri.conf.json','apps/desktop/src-tauri/capabilities/default.json',
  '.github/workflows/windows-desktop.yml','deploy/una-seller/desktop.env.example',
  'backend/internal/media/copy_worker.go','backend/internal/media/copy_worker_committed_test.go',
  'backend/cmd/api/main.go','.github/workflows/wh-perf-01a.yml',
  'scripts/ci-perf/unknown.mjs','scripts/ci-perf/archive/new.yml',
  'scripts/ci-perf/shadow-gate.sh','scripts/ci-perf/shadow-scope.sh'
];
test('only enumerated offline tooling paths are exempt in candidate ordinary scope',()=>{
  const none=run(old,[]);
  for(const p of offline) assert.equal(run(candidate,[p]),none,p);
  assert.equal(run(candidate,offline),none);
});
test('every sampled existing scope and unknown path retains original classification',()=>{
  for(const p of legacy) assert.equal(run(candidate,[p]),run(old,[p]),p);
});
test('offline paths cannot suppress mixed backend, Windows, extension or unknown changes',()=>{
  for(const p of legacy) assert.equal(run(candidate,[...offline,p]),run(old,[p]),p);
  const mixed=['backend/internal/media/copy_worker.go','apps/desktop/src-tauri/tauri.conf.json','apps/browser-extension/content.js','unknown-root-config.toml'];
  assert.equal(run(candidate,[...offline,...mixed]),run(old,mixed));
});
test('rename represented as deletion plus addition preserves old affected path',()=>{
  const moved=['backend/internal/collections/collections.go','docs/renamed.md'];
  assert.equal(run(candidate,moved),run(old,moved));
  assert.match(run(candidate,moved),/persistence=true/);
});
