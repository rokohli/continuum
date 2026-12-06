import { existsSync, mkdirSync, readFileSync, realpathSync, renameSync, rmSync, writeFileSync } from "node:fs";
import { spawnSync } from "node:child_process";
import { homedir } from "node:os";
import { basename, dirname, join, resolve } from "node:path";

export const RUNNER_LABEL = "org.continuum.coding-runner";
export const RUNNER_ENV_KEYS = [
  "CODING_RUNNER_MODE",
  "CODING_SPOOL",
  "CODING_LOCAL_REPOS",
  "CODING_IMAGE",
  "CODING_EXPERIMENTAL_PROVIDERS",
  "OPENAI_API_KEY",
  "CONTINUUM_CODEX_MODEL",
  "ANTHROPIC_API_KEY",
  "CONTINUUM_CLAUDE_MODEL",
  "CONTINUUM_CLAUDE_BUDGET",
  "XAI_API_KEY",
  "CONTINUUM_GROK_MODEL",
  "GEMINI_API_KEY",
  "CONTINUUM_ANTIGRAVITY_MODEL",
  "CONTINUUM_GEMINI_MODEL",
];

export function runnerEnvPath(home = homedir()) {
  return join(home, ".continuum", "runner.env");
}

export function parseRunnerEnv(text) {
  const values = {};
  for (const rawLine of text.split(/\r?\n/)) {
    const line = rawLine.trim();
    if (!line || line.startsWith("#")) continue;
    const stripped = line.startsWith("export ") ? line.slice(7).trim() : line;
    const eq = stripped.indexOf("=");
    if (eq <= 0) continue;
    const key = stripped.slice(0, eq).trim();
    let value = stripped.slice(eq + 1).trim();
    if (value.startsWith('"') && value.endsWith('"')) {
      try {
        value = JSON.parse(value);
      } catch {
        value = value.slice(1, -1);
      }
    } else if (value.startsWith("'") && value.endsWith("'")) {
      value = value.slice(1, -1);
    }
    if (/^[A-Z0-9_]+$/.test(key)) values[key] = value;
  }
  return values;
}

export function loadRunnerEnv(env = process.env, filePath = runnerEnvPath()) {
  if (!existsSync(filePath)) return {};
  const parsed = parseRunnerEnv(readFileSync(filePath, "utf8"));
  for (const [key, value] of Object.entries(parsed)) {
    if (env[key] === undefined) env[key] = value;
  }
  return parsed;
}

export function formatRunnerEnv(values) {
  const lines = ["# Continuum background coding runner configuration (0600)"];
  for (const key of RUNNER_ENV_KEYS) {
    const val = values[key];
    if (val === undefined || val === "") continue;
    lines.push(`${key}=${JSON.stringify(String(val))}`);
  }
  return lines.join("\n") + "\n";
}

function xmlEscape(value) {
  return String(value)
    .replaceAll("&", "&amp;")
    .replaceAll("<", "&lt;")
    .replaceAll(">", "&gt;")
    .replaceAll('"', "&quot;");
}

export function resolveAllowlist(env = process.env, cwd = process.cwd()) {
  if (env.CODING_LOCAL_REPOS) {
    return JSON.parse(env.CODING_LOCAL_REPOS);
  }
  const envPath = join(cwd, ".env");
  if (!existsSync(envPath)) return {};
  const appEnv = parseRunnerEnv(readFileSync(envPath, "utf8"));
  const repos = (appEnv.CODING_REPOSITORIES || "")
    .split(",")
    .map((item) => item.trim().toLowerCase())
    .filter((item) => /^[a-z0-9_.-]+\/[a-z0-9_.-]+$/.test(item));
  if (repos.length === 0) return {};
  try {
    const repoRoot = realpathSync(cwd);
    const top = spawnSync("git", ["-C", repoRoot, "rev-parse", "--show-toplevel"], { encoding: "utf8" });
    if (top.status !== 0 || top.stdout.trim() !== repoRoot) return {};
    const remote = spawnSync("git", ["-C", repoRoot, "remote", "get-url", "origin"], { encoding: "utf8" });
    const match = remote.status === 0 && remote.stdout.trim().match(/[:/]([A-Za-z0-9_.-]+\/[A-Za-z0-9_.-]+?)(?:\.git)?$/);
    if (match) {
      const slug = match[1].toLowerCase();
      if (repos.includes(slug)) return { [slug]: repoRoot };
    }
    if (repos.length === 1) return { [repos[0]]: repoRoot };
  } catch {
    return {};
  }
  return {};
}

export function launchAgentPlist({ nodePath, scriptPath, workingDir, logDir, pathEnv, homeDir = homedir() }) {
  return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>${xmlEscape(RUNNER_LABEL)}</string>
  <key>ProgramArguments</key>
  <array>
    <string>${xmlEscape(nodePath)}</string>
    <string>${xmlEscape(scriptPath)}</string>
  </array>
  <key>WorkingDirectory</key>
  <string>${xmlEscape(workingDir)}</string>
  <key>RunAtLoad</key>
  <true/>
  <key>KeepAlive</key>
  <true/>
  <key>EnvironmentVariables</key>
  <dict>
    <key>HOME</key>
    <string>${xmlEscape(homeDir)}</string>
    <key>PATH</key>
    <string>${xmlEscape(pathEnv)}</string>
  </dict>
  <key>StandardOutPath</key>
  <string>${xmlEscape(join(logDir, "coding-runner.log"))}</string>
  <key>StandardErrorPath</key>
  <string>${xmlEscape(join(logDir, "coding-runner.err.log"))}</string>
</dict>
</plist>
`;
}

export function installRunnerService(scriptPath, workingDir = process.cwd(), home = homedir()) {
  if (process.platform !== "darwin") {
    throw new Error("Background LaunchAgent installation requires macOS.");
  }
  const envFile = runnerEnvPath(home);
  const existing = existsSync(envFile) ? parseRunnerEnv(readFileSync(envFile, "utf8")) : {};
  const merged = { ...existing };
  for (const key of RUNNER_ENV_KEYS) {
    if (process.env[key] !== undefined && process.env[key] !== "") merged[key] = process.env[key];
  }
  mkdirSync(dirname(envFile), { recursive: true, mode: 0o700 });
  const tmpEnv = envFile + ".tmp";
  writeFileSync(tmpEnv, formatRunnerEnv(merged), { mode: 0o600 });
  renameSync(tmpEnv, envFile);

  const logDir = join(home, ".continuum", "logs");
  mkdirSync(logDir, { recursive: true, mode: 0o700 });
  const launchAgents = join(home, "Library", "LaunchAgents");
  mkdirSync(launchAgents, { recursive: true });
  const plistPath = join(launchAgents, `${RUNNER_LABEL}.plist`);
  const plist = launchAgentPlist({
    nodePath: process.execPath,
    scriptPath: resolve(scriptPath),
    workingDir: resolve(workingDir),
    logDir,
    pathEnv: `${join(home, ".local", "bin")}:/opt/homebrew/bin:/usr/local/bin:${process.env.PATH || "/usr/bin:/bin"}`,
    homeDir: home,
  });
  const tmpPlist = plistPath + ".tmp";
  writeFileSync(tmpPlist, plist, { mode: 0o644 });
  renameSync(tmpPlist, plistPath);

  const service = `gui/${process.getuid()}`;
  const loaded = spawnSync("/bin/launchctl", ["print", `${service}/${RUNNER_LABEL}`], { stdio: "ignore" }).status === 0;
  if (loaded) {
    spawnSync("/bin/launchctl", ["bootout", `${service}/${RUNNER_LABEL}`], { stdio: "ignore" });
  }
  const boot = spawnSync("/bin/launchctl", ["bootstrap", service, plistPath], { encoding: "utf8" });
  if (boot.status !== 0) {
    throw new Error(boot.stderr?.trim() || "Failed to load coding runner LaunchAgent.");
  }
  console.log(`Continuum coding runner installed as background LaunchAgent (${plistPath}).`);
  console.log(`Environment configuration saved to ${envFile} (0600).`);
}

export function uninstallRunnerService(home = homedir()) {
  if (process.platform !== "darwin") {
    throw new Error("Background LaunchAgent removal requires macOS.");
  }
  const plistPath = join(home, "Library", "LaunchAgents", `${RUNNER_LABEL}.plist`);
  const service = `gui/${process.getuid()}`;
  spawnSync("/bin/launchctl", ["bootout", `${service}/${RUNNER_LABEL}`], { stdio: "ignore" });
  rmSync(plistPath, { force: true });
  console.log("Continuum coding runner background service removed.");
}

export function printRunnerStatus(spoolDir = resolve(process.env.CODING_SPOOL || ".continuum/coding")) {
  loadRunnerEnv();
  const statusFile = join(spoolDir, "registry", "status.json");
  if (process.platform === "darwin") {
    const service = `gui/${process.getuid()}`;
    const loaded = spawnSync("/bin/launchctl", ["print", `${service}/${RUNNER_LABEL}`], { stdio: "ignore" }).status === 0;
    console.log(`LaunchAgent (${RUNNER_LABEL}): ${loaded ? "loaded" : "not loaded"}`);
  }
  console.log(`Env file (${runnerEnvPath()}): ${existsSync(runnerEnvPath()) ? "present" : "missing"}`);
  if (!existsSync(statusFile)) {
    console.log("Runner heartbeat: offline (no registry/status.json)");
    return;
  }
  const data = JSON.parse(readFileSync(statusFile, "utf8"));
  const ageSec = Math.round((Date.now() - Date.parse(data.updatedAt)) / 1000);
  console.log(`Runner heartbeat: ${ageSec <= 120 ? "online" : "stale"} (${data.updatedAt})`);
  console.log(`Repositories: ${Object.keys(data.repositories || {}).join(", ") || "none"}`);
  console.log(`Providers: ${(data.providers || []).map(p => `${p.agent} (${p.model})`).join(", ") || "none"}`);
}

function writeRunnerEnvMap(values, home = homedir()) {
  const envFile = runnerEnvPath(home);
  mkdirSync(dirname(envFile), { recursive: true, mode: 0o700 });
  const tmpEnv = envFile + ".tmp";
  writeFileSync(tmpEnv, formatRunnerEnv(values), { mode: 0o600 });
  renameSync(tmpEnv, envFile);
  return envFile;
}

function restartRunnerIfLoaded() {
  if (process.platform !== "darwin") return;
  const service = `gui/${process.getuid()}`;
  const loaded = spawnSync("/bin/launchctl", ["print", `${service}/${RUNNER_LABEL}`], { stdio: "ignore" }).status === 0;
  if (loaded) {
    spawnSync("/bin/launchctl", ["kickstart", "-k", `${service}/${RUNNER_LABEL}`], { stdio: "ignore" });
  }
}

export function inferRepoSlug(repoRoot) {
  const remote = spawnSync("git", ["-C", repoRoot, "remote", "get-url", "origin"], { encoding: "utf8" });
  const match = remote.status === 0 && remote.stdout.trim().match(/[:/]([A-Za-z0-9_.-]+\/[A-Za-z0-9_.-]+?)(?:\.git)?$/);
  if (match) return match[1].toLowerCase();
  const dirSlug = basename(repoRoot).toLowerCase().replace(/[^a-z0-9_.-]/g, "-").replace(/^-+|-+$/g, "") || "repo";
  return `local/${dirSlug}`;
}

export function addRunnerRepo(repoPath, slugOverride, home = homedir()) {
  const target = realpathSync(resolve(repoPath));
  const top = spawnSync("git", ["-C", target, "rev-parse", "--show-toplevel"], { encoding: "utf8" });
  if (top.status !== 0) {
    throw new Error("Selected folder is not a Git repository.");
  }
  const repoRoot = realpathSync(top.stdout.trim());
  const head = spawnSync("git", ["-C", repoRoot, "rev-parse", "--verify", "HEAD^{commit}"], { encoding: "utf8" });
  if (head.status !== 0) {
    throw new Error("Repository needs at least one commit before adding it.");
  }
  const slug = (slugOverride || inferRepoSlug(repoRoot)).toLowerCase().trim();
  if (!/^[a-z0-9_.-]+\/[a-z0-9_.-]+$/.test(slug)) {
    throw new Error(`Invalid repository name: ${slug}`);
  }
  const envFile = runnerEnvPath(home);
  const existing = existsSync(envFile) ? parseRunnerEnv(readFileSync(envFile, "utf8")) : {};
  const allowlist = existing.CODING_LOCAL_REPOS ? JSON.parse(existing.CODING_LOCAL_REPOS) : {};
  allowlist[slug] = repoRoot;
  existing.CODING_LOCAL_REPOS = JSON.stringify(allowlist);
  writeRunnerEnvMap(existing, home);
  if (home === homedir()) restartRunnerIfLoaded();
  return { repository: slug, path: repoRoot };
}

export function removeRunnerRepo(repoSlug, home = homedir()) {
  const slug = String(repoSlug || "").toLowerCase().trim();
  const envFile = runnerEnvPath(home);
  const existing = existsSync(envFile) ? parseRunnerEnv(readFileSync(envFile, "utf8")) : {};
  const allowlist = existing.CODING_LOCAL_REPOS ? JSON.parse(existing.CODING_LOCAL_REPOS) : {};
  delete allowlist[slug];
  existing.CODING_LOCAL_REPOS = JSON.stringify(allowlist);
  writeRunnerEnvMap(existing, home);
  if (home === homedir()) restartRunnerIfLoaded();
  return { repository: slug };
}
