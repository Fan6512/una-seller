import assert from "node:assert/strict";
import test from "node:test";
import { spawnSync } from "node:child_process";
import { fileURLToPath } from "node:url";
import { mkdtempSync, writeFileSync, mkdirSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, win32 } from "node:path";
import { resolveChromeExecutable, isRequiredCI, requireChrome } from "./chromeExecutable.mjs";

function windows(env, files = [], directories = []) {
  const normalize = p => win32.normalize(p).toLowerCase();
  return {
    platform: "win32", cwd: "C:\\repo", env,
    stat(p) {
      if (files.some(f => normalize(f) === normalize(p))) return { isFile: () => true };
      if (directories.some(f => normalize(f) === normalize(p))) return { isFile: () => false };
      throw Object.assign(Error("missing"), { code: "ENOENT" });
    },
  };
}

test("Windows per-user and system installations use deterministic priority", () => {
  const user = "C:\\Users\\test\\AppData\\Local\\Google\\Chrome\\Application\\chrome.exe";
  const system = "D:\\Program Files\\Google\\Chrome\\Application\\chrome.exe";
  const x86 = "D:\\Program Files (x86)\\Google\\Chrome\\Application\\chrome.exe";
  const env = { LOCALAPPDATA: "C:\\Users\\test\\AppData\\Local",
    ProgramFiles: "D:\\Program Files", "ProgramFiles(x86)": "D:\\Program Files (x86)" };
  assert.equal(resolveChromeExecutable(windows(env, [user, system, x86])), user);
  assert.equal(resolveChromeExecutable(windows(env, [system, x86])), system);
  assert.equal(resolveChromeExecutable(windows(env, [x86])), x86);
});

test("Windows CHROME_BIN supports explicit absolute and relative paths and bare exe commands", () => {
  const exe = "D:\\Browser Files\\chrome.exe";
  const local = "C:\\repo\\tools\\chrome.exe";
  assert.equal(resolveChromeExecutable(windows({ CHROME_BIN: exe }, [exe])), exe);
  assert.equal(resolveChromeExecutable(windows({ CHROME_BIN: "  " + exe + "  " }, [exe])), exe);
  assert.equal(resolveChromeExecutable(windows({ CHROME_BIN: ".\\tools\\chrome" }, [local])), local);
  for (const name of ["chrome", "chrome.exe"]) {
    assert.equal(resolveChromeExecutable(windows({ CHROME_BIN: name, PATH: '"D:\\Browser Files";C:\\other' }, [exe])), exe);
  }
  assert.equal(resolveChromeExecutable(windows({ PATH: "D:\\Browser Files" }, [exe])), exe);
  assert.equal(resolveChromeExecutable(windows({ CHROME_BIN: " chrome ", PATH: "D:\\Browser Files" }, [exe])), exe);
});

test("explicit missing Chrome never falls back to another installation", () => {
  const fallback = "C:\\Program Files\\Google\\Chrome\\Application\\chrome.exe";
  const options = windows({ CHROME_BIN: "C:\\missing.exe", PATH: "C:\\other" }, [fallback]);
  assert.equal(requireChrome(options), null);
  assert.throws(() => requireChrome({ ...options, env: { ...options.env, CI: "true" } }), /Chrome 未找到/);
});

test("invalid or inaccessible candidate is not a missing installation", () => {
  const dir = "C:\\not-a-browser.exe";
  assert.throws(() => requireChrome(windows({ CHROME_BIN: dir }, [], [dir])), /not a file/);
  assert.throws(() => requireChrome(windows({ CHROME_BIN: "" })), /empty/);
  const opts = windows({ CHROME_BIN: dir });
  assert.throws(() => requireChrome({ ...opts, stat() {
    throw Object.assign(Error("denied"), { code: "EACCES" });
  }}), /denied/);
});

test("PATH directories do not mask a later browser, including explicit bare commands", () => {
  const directory = "C:\\first\\chrome.exe";
  const exe = "C:\\second\\chrome.exe";
  for (const CHROME_BIN of [undefined, "chrome"]) {
    const env = { PATH: "C:\\first;C:\\second", ...(CHROME_BIN ? { CHROME_BIN } : {}) };
    assert.equal(resolveChromeExecutable(windows(env, [exe], [directory])), exe);
  }
});

test("malformed explicit paths fail while non-directory PATH entries are ignored", () => {
  const dir = "C:\\file\\chrome.exe";
  const exe = "C:\\valid\\chrome.exe";
  const failure = Object.assign(Error("parent is not a directory"), { code: "ENOTDIR" });
  const opts = windows({ CHROME_BIN: dir });
  assert.throws(() => requireChrome({ ...opts, stat() { throw failure; } }), { code: "ENOTDIR" });
  const search = windows({ CHROME_BIN: "chrome", PATH: "C:\\file;C:\\valid" }, [exe]);
  assert.equal(resolveChromeExecutable({ ...search, stat(p) {
    if (p === dir) throw failure;
    return search.stat(p);
  }}), exe);
});

test("PATH access and I/O failures allow a later valid browser but never become NOT_RUN", () => {
  const exe = "C:\\valid\\chrome.exe";
  for (const code of ["EACCES", "EPERM", "EIO"]) {
    const opts = windows({ CHROME_BIN: "chrome", PATH: "C:\\unavailable;C:\\valid" }, [exe]);
    const stat = p => {
      if (p.startsWith("C:\\unavailable\\")) throw Object.assign(Error("unavailable"), { code });
      return opts.stat(p);
    };
    assert.equal(resolveChromeExecutable({ ...opts, stat }), exe);
    assert.throws(() => requireChrome({ ...opts, env: { CHROME_BIN: "chrome", PATH: "C:\\unavailable" }, stat }),
      error => /Cannot inspect Chrome PATH candidate/.test(error.message) && error.cause?.code === code);
  }
});

test("CI false values permit local NOT_RUN but GitHub Actions is always strict", () => {
  for (const CI of [undefined, "", "false", "FALSE", "0", " false "]) {
    const opts = windows({ CI });
    assert.equal(isRequiredCI(opts.env), false);
    assert.equal(requireChrome(opts), null);
  }
  for (const CI of ["true", "1", "yes", "unknown"]) {
    const opts = windows({ CI });
    assert.equal(isRequiredCI(opts.env), true);
    assert.throws(() => requireChrome(opts), /Chrome 未找到/);
  }
  assert.throws(() => requireChrome(windows({ CI: "false", GITHUB_ACTIONS: "true" })), /Chrome 未找到/);
});

test("native path discovery uses actual files, keeps explicit precedence and rejects directories", () => {
  const dir = mkdtempSync(join(tmpdir(), "una-chrome-resolve-"));
  try {
    const name = process.platform === "win32" ? "chrome.exe" : "google-chrome-stable";
    const exe = join(dir, name);
    writeFileSync(exe, "");
    const options = { platform: process.platform, cwd: dir, env: { PATH: dir, CHROME_BIN: name } };
    assert.equal(resolveChromeExecutable(options), exe);
    assert.equal(resolveChromeExecutable({ ...options, env: { CHROME_BIN: "./" + name } }), exe);
    assert.equal(resolveChromeExecutable({ ...options, env: { CHROME_BIN: "missing", PATH: dir } }), null);
    const invalid = join(dir, "bad.exe");
    mkdirSync(invalid);
    assert.throws(() => requireChrome({ ...options, env: { CHROME_BIN: invalid } }), /not a file/);
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});

function runPage(chrome, CI, GITHUB_ACTIONS = "false") {
  const env = { ...process.env, CHROME_BIN: chrome, CI, GITHUB_ACTIONS };
  delete env.NODE_TEST_CONTEXT;
  const result = spawnSync(process.execPath, ["--test", fileURLToPath(new URL("./afterSalesUi.test.mjs", import.meta.url))], {
    env, encoding: "utf8", timeout: 30000,
  });
  if (result.error) throw result.error;
  return { status: result.status, output: result.stdout + result.stderr };
}

test("page entry skips locally when absent, but fails in CI with zero skips", () => {
  const dir = mkdtempSync(join(tmpdir(), "una-chrome-missing-"));
  try {
    const missing = join(dir, "missing.exe");
    const local = runPage(missing, "false");
    assert.equal(local.status, 0, local.output);
    assert.match(local.output, /NOT_RUN: Chrome 未找到/);
    assert.match(local.output, /# pass 0\b/);
    // Both independently registered suites must report NOT_RUN locally.
    assert.match(local.output, /^ok \d+ - CS-02 conversation page # SKIP NOT_RUN:/m);
    assert.match(local.output, /^ok \d+ - CS-05 claim actions browser behavior # SKIP NOT_RUN:/m);
    assert.match(local.output, /# skipped 2\b/);
    for (const [ci, actions] of [["true", "false"], ["false", "true"]]) {
      const strict = runPage(missing, ci, actions);
      assert.equal(strict.status, 1, strict.output);
      assert.match(strict.output, /Chrome 未找到/);
      assert.match(strict.output, /^not ok \d+ - CS-02 conversation page$/m);
      assert.match(strict.output, /^not ok \d+ - CS-05 claim actions browser behavior$/m);
      assert.match(strict.output, /# fail 2\b/);
      assert.match(strict.output, /# skipped 0\b/);
    }
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});

test("page entry fails instead of skipping a browser that cannot start", () => {
  const dir = mkdtempSync(join(tmpdir(), "una-chrome-invalid-"));
  try {
    const invalid = join(dir, "invalid.exe");
    writeFileSync(invalid, "not an executable", { mode: 0o644 });
    const result = runPage(invalid, "false");
    assert.equal(result.status, 1, result.output);
    assert.match(result.output, /Chrome executable:/);
    assert.match(result.output, /Chrome process failed \(blocked\):/);
    assert.match(result.output, /# skipped 0\b/);
    assert.doesNotMatch(result.output, /NOT_RUN: Chrome 未找到/);
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});

test("page entry fails assertions even when a fake browser exits zero",
  { skip: process.platform === "win32" ? "POSIX executable fixture; Windows native browser not tested" : false }, () => {
    const dir = mkdtempSync(join(tmpdir(), "una-chrome-dom-"));
    try {
      const fake = join(dir, "chrome");
      writeFileSync(fake, "#!/bin/sh\nprintf '<html><body>invalid fixture</body></html>'\n", { mode: 0o755 });
      const result = runPage(fake, "false");
      assert.equal(result.status, 1, result.output);
      assert.match(result.output, /invalid fixture/);
      assert.doesNotMatch(result.output, /Chrome process failed/);
      assert.match(result.output, /# skipped 0\b/);
      assert.doesNotMatch(result.output, /NOT_RUN: Chrome 未找到/);
    } finally {
      rmSync(dir, { recursive: true, force: true });
    }
  });
