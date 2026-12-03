import { execFile } from "node:child_process";
import { lstat, mkdir, mkdtemp, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { promisify } from "node:util";

const exec = promisify(execFile);
const workspace = "/work";

export async function checkAntigravityWorkspace(workspace) {
  // The CLI can discover executable hooks and plugins before its tool rules apply.
  const customization = await lstat(join(workspace, ".agents")).catch(error => {
    if (error.code === "ENOENT") return null;
    throw error;
  });
  if (customization) throw new Error("Antigravity requires a snapshot without .agents customizations");
}

export async function runAntigravity({ intent, instructions, model, deadline }, emit, invoke = exec) {
  if (intent !== "review" && intent !== "triage") throw new Error("Antigravity supports read-only tasks");
  if (typeof model !== "string" || !/^[a-z0-9][a-z0-9._-]{0,100}$/.test(model)) {
    throw new Error("Configure a pinned Antigravity model slug");
  }
  const remaining = Date.parse(deadline) - Date.now();
  if (!Number.isFinite(remaining) || remaining <= 0) throw new Error("Antigravity deadline has passed or is invalid");
  await checkAntigravityWorkspace(workspace);

  const home = await mkdtemp(join(tmpdir(), "continuum-antigravity-"));
  try {
    const settings = join(home, ".gemini", "antigravity-cli");
    await mkdir(settings, { recursive: true, mode: 0o700 });
    await writeFile(join(settings, "settings.json"), JSON.stringify({
      modelProvider: "gemini",
      toolPermission: "request-review",
      trustedWorkspaces: [workspace],
      historySize: 0,
      permissions: {
        allow: [`read_file(${workspace})`],
        deny: ["write_file(*)", "command(*)", "unsandboxed(*)", "mcp(*)", "read_url(*)", "execute_url(*)"],
      },
    }), { mode: 0o600 });

    let stdout, failed = false;
    try {
      ({ stdout } = await invoke("/usr/local/bin/agy", [
        "--mode=default", "--model", model, "--output-format", "json", "--disable-slash-commands",
        "--print-timeout", `${Math.ceil(remaining / 1000)}s`, "-p", instructions,
      ], {
        cwd: workspace,
        timeout: remaining,
        maxBuffer: 512_000,
        env: {
          HOME: home,
          PATH: "/usr/local/bin:/usr/bin:/bin",
          GEMINI_API_KEY: "continuum-proxy",
          GOOGLE_GEMINI_BASE_URL: "http://gateway:9000/gemini",
        },
      }));
    } catch (error) {
      // The exception message can contain the full approved prompt and provider output.
      stdout = error?.stdout;
      failed = true;
    }
    let result;
    try {
      result = JSON.parse(stdout);
    } catch {
      throw new Error("Antigravity did not return a valid report within its run limits");
    }
    const usage = Object.fromEntries(["input_tokens", "output_tokens", "thinking_tokens", "cache_read_tokens", "total_tokens"]
      .map(key => [key, result?.usage?.[key]])
      .filter(([, value]) => Number.isSafeInteger(value) && value >= 0));
    if (Object.keys(usage).length > 0) emit("usage", usage);
    if (failed || result?.status !== "SUCCESS" || typeof result.response !== "string" || !result.response.trim()) {
      throw new Error("Antigravity did not complete the reviewed task");
    }
    return {
      summary: result.response.slice(0, 20_000),
      session: typeof result.conversation_id === "string" ? result.conversation_id.slice(0, 80) : "",
      commands: [],
      testEvidence: "Read-only report. Tool denials can leave the report incomplete. No commands were verified.",
    };
  } finally {
    await rm(home, { recursive: true, force: true });
  }
}
