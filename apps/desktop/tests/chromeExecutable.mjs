import { statSync } from "node:fs";
import { posix, win32 } from "node:path";

// Keep executable discovery separate from browser startup. Only an absent
// binary is eligible for local NOT_RUN; a broken installation must fail.
export function resolveChromeExecutable({
  env = process.env, platform = process.platform, cwd = process.cwd(), stat = statSync,
} = {}) {
  const windows = platform === "win32";
  const path = windows ? win32 : posix;
  const candidates = new Map();
  function add(command) {
    command = command?.trim();
    if (!command) return;
    const names = windows && !path.extname(command) ? [command + ".exe"] : [command];
    for (const name of names) {
      if (path.isAbsolute(name) || path.dirname(name) !== "." || name.includes("/") || (windows && name.includes("\\"))) {
        candidates.set(path.resolve(cwd, name), false);
      } else {
        for (const entry of (env.PATH ?? env.Path ?? "").split(path.delimiter)) {
          const dir = windows ? entry.replace(/^"(.*)"$/, "$1") : entry;
          if (dir) {
            const candidate = path.resolve(cwd, dir, name);
            if (!candidates.has(candidate)) candidates.set(candidate, true);
          }
        }
      }
    }
  }
  if (env.CHROME_BIN !== undefined) {
    if (!env.CHROME_BIN.trim()) throw Error("CHROME_BIN is empty");
    add(env.CHROME_BIN);
  } else if (windows) {
    for (const root of [env.LOCALAPPDATA, env.ProgramFiles ?? env.PROGRAMFILES,
      env["ProgramFiles(x86)"] ?? env["PROGRAMFILES(X86)"]]) {
      if (root) add(path.join(root, "Google", "Chrome", "Application", "chrome.exe"));
    }
    // Conventional system path for environments without ProgramFiles.
    if (!env.ProgramFiles && !env.PROGRAMFILES)
      add("C:/Program Files/Google/Chrome/Application/chrome.exe");
    add("chrome");
  } else {
    add("google-chrome");
    add("google-chrome-stable");
  }

  // A PATH search can encounter unrelated directories or inaccessible entries.
  // Continue looking for a real file, but never report an unresolved I/O error
  // as an absent browser. Explicit file paths remain strict.
  let scanError;
  for (const [candidate, fromPath] of candidates) {
    let info;
    try {
      info = stat(candidate);
    } catch (error) {
      if (error.code === "ENOENT") continue;
      if (fromPath && error.code === "ENOTDIR") continue;
      if (fromPath && ["EACCES", "EPERM", "EIO"].includes(error.code)) {
        scanError ??= new Error("Cannot inspect Chrome PATH candidate: " + candidate, { cause: error });
        continue;
      }
      throw error;
    }
    if (!info.isFile()) {
      if (fromPath) continue;
      throw Error("Chrome candidate is not a file: " + candidate);
    }
    return candidate;
  }
  if (scanError) throw scanError;
  return null;
}

export function isRequiredCI(env = process.env) {
  // Unknown nonempty values are treated as CI, not as permission to skip.
  const enabled = value => !["", "false", "0"].includes(String(value ?? "").trim().toLowerCase());
  return enabled(env.CI) || enabled(env.GITHUB_ACTIONS);
}

export function requireChrome(options = {}) {
  const chrome = resolveChromeExecutable(options);
  if (!chrome && isRequiredCI(options.env)) {
    throw Error("Chrome 未找到，请安装 Chrome 或设置 CHROME_BIN 指向可执行文件");
  }
  return chrome;
}
