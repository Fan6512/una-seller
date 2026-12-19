#!/usr/bin/env node
// Owner-operated release entry point. Uses the owner's authenticated git/gh,
// not GITHUB_TOKEN (tag pushes must trigger the existing release workflow).
// Usage from a clean, up-to-date main:
//   node scripts/desktop-release.mjs test [--plan]
//   node scripts/desktop-release.mjs stable [--plan]
// A published current version creates a version-only draft PR. After review,
// merge and sync main, run again to create its release tag. Never publishes
// a Release or bypasses desktop-production approval.
import { execFileSync } from "node:child_process";
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";

const root = fileURLToPath(new URL("../", import.meta.url));
const repo = "Fan6512/una-seller";
const [channel, mode, ...extra] = process.argv.slice(2);
if (!["test", "stable"].includes(channel) || (mode && mode !== "--plan") || extra.length)
  throw new Error("Usage: node scripts/desktop-release.mjs test|stable [--plan]");
const plan = mode === "--plan";
const run = (command, args) => execFileSync(command, args, { cwd: root, encoding: "utf8", stdio: ["ignore", "pipe", "inherit"] }).trim();
const git = (...args) => run("git", args);
const gh = (...args) => run("gh", args);
const fail = message => { throw new Error(message); };
const same = (a, b) => a === b;
const origin = git("remote", "get-url", "origin");
if (!/^(?:https:\/\/github\.com\/|git@github\.com:|ssh:\/\/git@github\.com\/)Fan6512\/una-seller(?:\.git)?$/i.test(origin))
  fail("origin is not the expected Una Seller repository");
if (git("branch", "--show-current") !== "main" || git("status", "--porcelain", "--untracked-files=all"))
  fail("Use a clean main checkout.");
gh("auth", "status", "--hostname", "github.com");
const sha = git("rev-parse", "HEAD");
const remoteMain = () => git("ls-remote", "origin", "refs/heads/main").split(/\s+/)[0];
if (!same(sha, remoteMain())) fail("Local main does not match remote main; sync first.");
run(process.execPath, ["scripts/desktop-version.mjs", "--check"]);
const version = JSON.parse(readFileSync(new URL("../apps/desktop/package.json", import.meta.url), "utf8")).version;
const [major, minor, patch] = version.split(".").map(Number);
if (![major, minor, patch].every(Number.isSafeInteger) || patch !== 0 ||
    (channel === "test" ? major !== 0 : major < 1))
  fail("Channel does not match source version. Stable promotion requires an explicitly reviewed 1.0 version PR.");
const prefix = channel === "test" ? "desktop-test-v" : "desktop-v";
const tag = prefix + version;
const refs = new Map(git("ls-remote", "--tags", "--refs", "origin").split("\n").filter(Boolean).map(line => {
  const [id, ref] = line.split(/\s+/);
  return [ref.replace(/^refs\/tags\//, ""), id];
}));
const pattern = channel === "test" ? /^desktop-test-v0\.(0|[1-9]\d*)\.0$/ : /^desktop-v([1-9]\d*)\.(0|[1-9]\d*)\.0$/;
for (const candidate of refs.keys()) {
  const match = pattern.exec(candidate);
  if (!match) continue;
  const [a, b] = channel === "test" ? [0, Number(match[1])] : [Number(match[1]), Number(match[2])];
  if (a > major || (a === major && b > minor))
    fail("A newer remote tag exists: " + candidate + "; review main before releasing.");
}

if (refs.has(tag)) {
  // No new version while an existing release is in flight or failed.
  const release = JSON.parse(gh("release", "view", tag, "--repo", repo, "--json", "isDraft,isPrerelease,tagName"));
  if (release.isDraft || release.isPrerelease !== (channel === "test") || release.tagName !== tag)
    fail("Current release is not published in the requested channel; finish it first.");
  if (!Number.isSafeInteger(minor + 1)) fail("Minor version out of range.");
  const next = major + "." + (minor + 1);
  const branch = "release/" + prefix + next + ".0";
  if (git("ls-remote", "origin", "refs/heads/" + branch))
    fail("Version PR branch already exists: " + branch + "; review it instead of duplicating.");
  console.log("Prepare version-only draft PR:", version, "->", next + ".0");
  if (plan) process.exit(0);
  if (!same(sha, remoteMain())) fail("Remote main changed; sync first.");
  git("switch", "-c", branch);
  run(process.execPath, ["scripts/desktop-version.mjs", next]);
  run(process.execPath, ["scripts/desktop-version.mjs", "--check"]);
  const allowed = new Set([
    "apps/desktop/package.json", "apps/desktop/package-lock.json",
    "apps/desktop/src-tauri/tauri.conf.json", "apps/desktop/src-tauri/Cargo.toml",
    "apps/desktop/src-tauri/Cargo.lock"
  ]);
  const changed = git("diff", "--name-only").split("\n").filter(Boolean);
  if (changed.length !== allowed.size || changed.some(path => !allowed.has(path)))
    fail("Unexpected version change set; inspect the working tree.");
  git("add", "--", ...changed);
  git("commit", "-m", "chore(desktop): prepare " + next + ".0");
  git("push", "-u", "origin", branch);
  console.log(gh("pr", "create", "--repo", repo, "--base", "main", "--head", branch, "--draft",
    "--title", "chore(desktop): prepare " + next + ".0",
    "--body", "Automated version-only candidate. Review, run CI, merge, sync main, then run the desktop release command again to create the tag. No release is published by this PR."));
  process.exit(0);
}

// Existing untagged version is the candidate, not a reason to increment again.
const query = "repos/" + repo + "/actions/workflows/ci.yml/runs?head_sha=" + sha + "&event=push&branch=main&per_page=1";
const ci = JSON.parse(gh("api", query)).workflow_runs?.[0];
if (!ci || ci.head_sha !== sha || ci.status !== "completed" || ci.conclusion !== "success")
  fail("Exact main CI is not green; do not tag.");
console.log("Ready to create release tag:", tag, sha);
if (plan) process.exit(0);
if (!same(sha, remoteMain())) fail("Remote main changed; sync first.");
if (git("ls-remote", "origin", "refs/tags/" + tag))
  fail("Tag appeared concurrently; inspect it.");
// Non-force push: never overwrite an existing tag.
git("push", "origin", sha + ":refs/tags/" + tag);
console.log("Tag created. Review desktop-production approval and the resulting Release draft in GitHub Actions.");
