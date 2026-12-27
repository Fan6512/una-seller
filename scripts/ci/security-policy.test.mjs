import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync, readdirSync } from "node:fs";

const root = new URL("../../", import.meta.url);
const read = path => readFileSync(new URL(path, root), "utf8");
const workflowDir = new URL(".github/workflows/", root);
const splitCsp = value => Object.fromEntries(value.split(";").map(d => d.trim().split(/\s+/)).filter(d => d[0]).map(([directive, ...sources]) => [directive, sources]));
const sorted = values => [...values].sort();

test("executable workflows use immutable full-length action refs", () => {
  let count = 0;
  for (const file of readdirSync(workflowDir).filter(f => /\.ya?ml$/.test(f))) {
    const source = read(".github/workflows/" + file);
    for (const match of source.matchAll(/^[ \t]*(?:- )?uses:[ \t]+([^\s#]+)/gm)) {
      const value = match[1];
      if (value.startsWith("./") || value.startsWith("docker://")) continue;
      assert.match(value, /^[^@]+@[0-9a-f]{40}$/, file + ": " + value);
      count++;
    }
    for (const match of source.matchAll(/uses: dtolnay\/rust-toolchain@[0-9a-f]{40}[^\n]*\n[ \t]+with:[ \t]*\n[ \t]+toolchain: ([^\n]+)/g)) {
      assert.equal(match[1].trim(), "stable");
    }
    if (source.includes("uses: dtolnay/rust-toolchain@")) {
      assert.match(source, /uses: dtolnay\/rust-toolchain@[0-9a-f]{40}[^\n]*\n[ \t]+with:[ \t]*\n[ \t]+toolchain: stable/);
    }
  }
  assert.ok(count > 0, "no workflow references examined");
});

test("packaged CSP excludes plaintext dev API and HMR; dev and QA are separate", () => {
  const config = JSON.parse(read("apps/desktop/src-tauri/tauri.conf.json"));
  const qa = JSON.parse(read("apps/desktop/src-tauri/tauri.loopback-qa.conf.json"));
  const prod = splitCsp(config.app.security.csp);
  const dev = splitCsp(config.app.security.devCsp);
  const loopback = splitCsp(qa.app.security.csp);
  const base = ["'self'", "ipc:", "http://ipc.localhost", "https://mkd.186512.xyz", "https://rwktwfxzfkzglxwaulcm.supabase.co", "https://http2.mlstatic.com"];
  assert.deepEqual(sorted(prod["connect-src"]), sorted(base));
  assert.deepEqual(sorted(dev["connect-src"]), sorted([...base, "http://127.0.0.1:8787", "http://localhost:8787", "ws://127.0.0.1:1420"]));
  assert.deepEqual(sorted(loopback["connect-src"]), sorted([...base, "http://127.0.0.1:8787"]));
  assert.deepEqual(sorted(prod["img-src"]), sorted(["'self'", "asset:", "http://asset.localhost", "https:", "data:"]));
  for (const policy of [dev, loopback]) {
    for (const key of Object.keys(prod)) {
      if (key !== "connect-src") assert.deepEqual(policy[key], prod[key]);
    }
  }
  assert.match(read("apps/desktop/src/collections.ts"), /import\.meta\.env\.DEV \? "http:\/\/127\.0\.0\.1:8787" : "https:\/\/mkd\.186512\.xyz"/);
  assert.match(read("apps/desktop/src/auth.ts"), /VITE_SUPABASE_URL \|\| "https:\/\/rwktwfxzfkzglxwaulcm\.supabase\.co"/);
  const windows = read(".github/workflows/windows-desktop.yml");
  const eventFence = "$env:GITHUB_EVENT_NAME -eq 'workflow_dispatch'";
  const apiFence = "$env:VITE_API_BASE_URL -eq 'http://127.0.0.1:8787'";
  assert.ok(windows.includes("github.event_name == 'workflow_dispatch' && inputs.loopback_api && 'http://127.0.0.1:8787'"));
  assert.ok(windows.includes("if (" + eventFence + " -and " + apiFence + ") {"));
  assert.ok(windows.includes("if (" + eventFence + " -and $smoke -and " + apiFence + ") {"));
  assert.equal(windows.match(/tauri\.loopback-qa\.conf\.json/g)?.length, 2);
});

test("dependency audit is independent, main-only, report-only and read-only", () => {
  const audit = read(".github/workflows/dependency-audit.yml");
  assert.match(audit, /on:\s+schedule:[\s\S]*?workflow_dispatch:/);
  assert.doesNotMatch(audit, /(?:^|\n)[ \t]*(?:push|pull_request|pull_request_target):/);
  assert.match(audit, /permissions:\n[ \t]+contents: read/);
  assert.equal((audit.match(/github\.ref == 'refs\/heads\/main'/g) ?? []).length, 3);
  assert.equal((audit.match(/persist-credentials: false/g) ?? []).length, 3);
  assert.doesNotMatch(audit, /secrets\.|contents: write|continue-on-error: true|audit fix|upload-artifact/);
  assert.match(audit, /govulncheck@v\d+\.\d+\.\d+/);
  assert.match(audit, /npm audit --package-lock-only --ignore-scripts/);
  assert.match(audit, /cargo install --locked --version \d+\.\d+\.\d+ cargo-audit/);
  assert.match(audit, /cargo audit --file apps\/desktop\/src-tauri\/Cargo\.lock/);
  const dependabot = read(".github/dependabot.yml");
  assert.match(dependabot, /package-ecosystem: github-actions[\s\S]*?interval: weekly/);
  assert.match(dependabot, /open-pull-requests-limit: 1\n    groups:\n      workflow-actions:\n        patterns: \['\*'\]/);
});
