import { inspectPage, submitForm, verifyIsolatedBrowserRuntime } from "./browser.mjs";
import { isComputerUseTool, redactComputerUseReceipt, validateComputerUseDispatch } from "./computer-gate.mjs";
import { codingMilestone } from "./milestones.mjs";
import { applyVerifiedPatch, artifactManifest, assertSafeSymlinkTarget, maxPatchBytes, parseRawDiffZ, patchSizeMessage } from "./patch.mjs";
import { spawn, spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import { access, appendFile, chmod, cp, lstat, mkdir, mkdtemp, readFile, readdir, realpath, rename, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { isAbsolute, join, resolve } from "node:path";
import { setTimeout as pause } from "node:timers/promises";
import { createInterface } from "node:readline";
import { fileURLToPath } from "node:url";
import { findCliExecutable, readDefaultCliModel, runLocalCli } from "./cli.mjs";
import { addRunnerRepo, installRunnerService, loadRunnerEnv, printRunnerStatus, removeRunnerRepo, resolveAllowlist, uninstallRunnerService } from "./service.mjs";

const subcommand = process.argv[2];
if (subcommand === "install") {
  installRunnerService(fileURLToPath(import.meta.url));
  process.exit(0);
}
if (subcommand === "uninstall") {
  uninstallRunnerService();
  process.exit(0);
}
if (subcommand === "status") {
  printRunnerStatus();
  process.exit(0);
}
if (subcommand === "add-repo") {
  const target = process.argv[3];
  if (!target) {
    console.error("Usage: node runner/host.mjs add-repo <path> [owner/repo]");
    process.exit(1);
  }
  console.log(JSON.stringify(addRunnerRepo(target, process.argv[4])));
  process.exit(0);
}
if (subcommand === "remove-repo") {
  const slug = process.argv[3];
  if (!slug) {
    console.error("Usage: node runner/host.mjs remove-repo <owner/repo>");
    process.exit(1);
  }
  console.log(JSON.stringify(removeRunnerRepo(slug)));
  process.exit(0);
}
if (subcommand !== undefined) {
  console.error("Usage: node runner/host.mjs [install|uninstall|status|add-repo|remove-repo]");
  process.exit(1);
}

loadRunnerEnv();

const runnerMode = (process.env.CODING_RUNNER_MODE || "local-cli").toLowerCase();
const spool = resolve(process.env.CODING_SPOOL || ".continuum/coding");
const browserProfileRoot = resolve(process.env.BROWSER_PROFILES_DIR || join(spool, "..", "browser-profiles"));
const browserProfileId = (process.env.BROWSER_PROFILE_ID || "continuum-local").trim().toLowerCase();
const browserHostFingerprint = (process.env.BROWSER_HOST_FINGERPRINT || "").trim().toLowerCase();
let cachedBrowserStatus = { available: false, loopbackOnly: true, hosts: [] };
let lastBrowserProbeAt = 0;
const allowlist = resolveAllowlist();
const image = process.env.CODING_IMAGE || "continuum-coding:local";
const uid = process.getuid?.() || 1000;
const gid = process.getgid?.() || 1000;
const uuid = /^[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}$/;
const repoName = /^[a-z0-9_.-]+\/[a-z0-9_.-]+$/;
const validRepoSlug = name => repoName.test(name) && !name.split("/").some(part => part === "." || part === "..");
const commitID = /^[0-9a-f]{40}$/;
const sha256Hex = /^[0-9a-f]{64}$/;
const modelName = /^[A-Za-z0-9][A-Za-z0-9:./_-]{0,159}$/;
const sha256 = data => createHash("sha256").update(data).digest("hex");
const providers = {
  codex:{key:"OPENAI_API_KEY",model:"CONTINUUM_CODEX_MODEL",cli:"codex",intents:["coding","review","triage"]},
  claude:{key:"ANTHROPIC_API_KEY",model:"CONTINUUM_CLAUDE_MODEL",cli:"claude",intents:["coding","review","triage"]},
  grok:{key:"XAI_API_KEY",model:"CONTINUUM_GROK_MODEL",binary:"/usr/local/bin/grok",intents:["review","triage"]},
  antigravity:{key:"GEMINI_API_KEY",model:"CONTINUUM_ANTIGRAVITY_MODEL",wireModel:"CONTINUUM_GEMINI_MODEL",binary:"/usr/local/bin/agy",intents:["review","triage"]},
};
const experimental = new Set((process.env.CODING_EXPERIMENTAL_PROVIDERS ?? "").split(",").map(item=>item.trim()));
const installed = new Set();
let checkedImage;
function providerModel(agent) {
  const provider = Object.hasOwn(providers,agent) ? providers[agent] : null;
  if (!provider) return "";
  if (runnerMode === "local-cli" && provider.cli) return readDefaultCliModel(agent);
  return process.env[provider.model] ?? "";
}
function providerAvailable(agent,model,intent,wireModel) {
  const provider = Object.hasOwn(providers,agent) ? providers[agent] : null;
  if (!provider || !provider.intents.includes(intent)) return false;
  if (runnerMode === "local-cli" && provider.cli) {
    const cliModel = readDefaultCliModel(agent);
    return !!findCliExecutable(provider.cli) && modelName.test(cliModel) && (!model || model === cliModel);
  }
  return !!process.env[provider.key] &&
    modelName.test(process.env[provider.model] ?? "") && (!model || model === process.env[provider.model]) &&
    (!provider.binary || experimental.has(agent) && installed.has(agent)) &&
    (!provider.wireModel || modelName.test(wireModel ?? "") && wireModel === process.env[provider.wireModel]);
}

function reportedUsage(data, provider) {
  const usage = data?.usage ?? data;
  const tokens = value => Number.isSafeInteger(value) && value >= 0 ? value : null;
  const inputTokens = tokens(usage?.input_tokens ?? usage?.inputTokens);
  const cachedInputTokens = tokens(usage?.cached_input_tokens ?? usage?.cache_read_input_tokens ?? usage?.cache_read_tokens ?? usage?.cachedInputTokens);
  const cacheCreationTokens = tokens(usage?.cache_creation_input_tokens ?? usage?.cache_creation_tokens ?? usage?.cacheCreationTokens);
  const thinkingTokens = tokens(usage?.thinking_tokens ?? usage?.thinkingTokens);
  const outputTokens = tokens(usage?.output_tokens ?? usage?.outputTokens);
  const explicitTotal = tokens(usage?.total_tokens ?? usage?.totalTokens);
  // Claude reports cache reads and writes separately from its input token count.
  const additive = provider === "claude" ? [inputTokens,cachedInputTokens,cacheCreationTokens,outputTokens] :
    provider === "codex" ? [inputTokens,outputTokens] :
    provider === "antigravity" ? [inputTokens,outputTokens,thinkingTokens ?? 0] : [explicitTotal];
  const totalTokens = additive.includes(null) ? explicitTotal : (explicitTotal ?? tokens(additive.reduce((sum,value)=>sum+value,0)));
  return {
    inputTokens,cachedInputTokens,cacheCreationTokens,thinkingTokens,outputTokens,totalTokens,
    costUSD:Number.isFinite(data?.usd ?? data?.reportedUsd) && (data.usd ?? data.reportedUsd) >= 0 ? data.usd ?? data.reportedUsd : null,
    contextTokens:tokens(data?.contextTokens),
    quotaRemaining:null,
  };
}
function mergeGatewayUsage(base, raw, provider) {
  let gw;
  try { gw = JSON.parse(raw); } catch { return base; }
  const count = v => Number.isSafeInteger(v) && v >= 0 ? v : null;
  const inputTokens = count(gw?.inputTokens);
  const outputTokens = count(gw?.outputTokens);
  const cachedInputTokens = count(gw?.cachedInputTokens) ?? 0;
  const cacheCreationTokens = count(gw?.cacheCreationTokens) ?? 0;
  const thinkingTokens = count(gw?.thinkingTokens) ?? 0;
  const reportedTotal = count(gw?.totalTokens);
  const billableTokens = count(gw?.billableTokens);
  if ((gw?.requests ?? 0) <= 0 || ((inputTokens ?? 0) === 0 && (outputTokens ?? 0) === 0 && thinkingTokens === 0 && (reportedTotal ?? 0) === 0 && (billableTokens ?? 0) === 0)) {
    return base;
  }
  const inTok = inputTokens ?? 0;
  const outTok = outputTokens ?? 0;
  const baseTotal = provider === "claude"
    ? inTok + cachedInputTokens + cacheCreationTokens + thinkingTokens + outTok
    : Math.max(inTok, cachedInputTokens) + cacheCreationTokens + thinkingTokens + outTok;
  const totalTokens = reportedTotal != null && reportedTotal > baseTotal ? reportedTotal : baseTotal;
  return {
    ...(base ?? reportedUsage()),
    inputTokens: inTok,
    cachedInputTokens,
    cacheCreationTokens,
    thinkingTokens,
    outputTokens: outTok,
    totalTokens,
    ...(base?.quotaRemaining == null && count(gw?.quotaRemaining) != null ? { quotaRemaining: count(gw.quotaRemaining) } : {}),
  };
}
let stopping = false;
process.on("SIGINT", () => { stopping = true; });
process.on("SIGTERM", () => { stopping = true; });

const gitEnv = { PATH: process.env.PATH, HOME: tmpdir(), GIT_CONFIG_NOSYSTEM: "1", GIT_CONFIG_GLOBAL: "/dev/null", GIT_TERMINAL_PROMPT: "0", GIT_NO_REPLACE_OBJECTS: "1",
  GIT_CONFIG_COUNT: "2", GIT_CONFIG_KEY_0: "core.hooksPath", GIT_CONFIG_VALUE_0: "/dev/null",
  GIT_CONFIG_KEY_1: "core.fsmonitor", GIT_CONFIG_VALUE_1: "false" };
const sandbox = [
  "--read-only", "--cap-drop", "ALL", "--security-opt", "no-new-privileges",
  "--memory", "1g", "--cpus", "2", "--pids-limit", "128",
  "--tmpfs", "/tmp:rw,exec,nosuid,nodev,size=384m,mode=1777",
  "--user", uid + ":" + gid, "--env", "HOME=/tmp", "--init",
];
function command(executable, args, {allow, omitOverflow, ...options} = {}) {
  const result = spawnSync(executable, args, {encoding: "utf8", timeout: 25000, maxBuffer: 650000, ...options});
  if (omitOverflow && result.error?.code === "ENOBUFS") return null;
  if (result.error || (result.status !== 0 && !allow?.includes(result.status))) {
    throw new Error(executable + " operation failed (" + (result.status ?? "unavailable") + ")");
  }
  return result.stdout;
}
const docker = (args, options) => command("docker", args, options);
const git = (args, options = {}) => command("git", args, { ...options, env: { ...gitEnv, ...options.env } });
const exists = p => access(p).then(() => true, () => false);
function cleanup(names) {
  for (const args of [["rm","-f",names.agent,names.gateway,names.verify],["network","rm",names.network]]) {
    spawnSync("docker",args,{stdio:"ignore",timeout:15000});
  }
}
const maxReceiptBytes = 1 << 20;

async function publish(dir, result) {
  const tmp = join(dir, ".result-pending");
  let raw = JSON.stringify(result);
  if (Buffer.byteLength(raw) > maxReceiptBytes && result.result.diff) {
    delete result.result.diff;
    result.result.patchUnavailable = patchSizeMessage;
    if (result.result.artifact && typeof result.result.artifact === "object") {
      result.result.artifact.status = "omitted";
      delete result.result.artifact.digest;
      result.result.artifact.omittedReason = patchSizeMessage;
    }
    raw = JSON.stringify(result);
  }
  if (Buffer.byteLength(raw) > maxReceiptBytes) {
    raw = JSON.stringify({status:"failed",result:{error:"The complete runner receipt exceeds the size limit."}});
  }
  await writeFile(tmp, raw, {mode: 0o600});
  await rename(tmp, join(dir, "result.json"));
}

async function applyPatch(dir, id, request) {
  let root;
  let applyLock = "";
  let output = { status: "failed", result: { error: "Patch integration failed" } };
  try {
    const p = request.action;
    const deadline = Date.parse(request.deadline);
    const patchBuf = typeof request.patch === "string" ? Buffer.from(request.patch, "utf8") : null;
    if (request.id !== id || !Number.isFinite(deadline) || !p ||
        !validRepoSlug(p.repository) || !Object.hasOwn(allowlist, p.repository) ||
        !commitID.test(p.base ?? "") || !uuid.test(p.sourceRunId ?? "") ||
        !sha256Hex.test(p.artifactDigest ?? "") ||
        !Number.isSafeInteger(p.artifactBytes) || p.artifactBytes <= 0 || p.artifactBytes >= maxPatchBytes ||
        !patchBuf || patchBuf.byteLength >= maxPatchBytes) {
      throw new Error("Invalid or unauthorized patch apply request");
    }
    if (stopping || Date.now() >= deadline || await exists(join(dir, "cancel"))) {
      output = { status: "cancelled", result: { summary: "Stopped before applying the patch." } };
      return;
    }
    if (patchBuf.byteLength !== p.artifactBytes || sha256(patchBuf) !== p.artifactDigest) {
      throw new Error("Patch artifact failed digest or size validation");
    }
    if (!isAbsolute(allowlist[p.repository])) throw new Error("Allowlist paths must be absolute");
    const repository = await realpath(allowlist[p.repository]);
    if (git(["-C", repository, "rev-parse", "--show-toplevel"]).trim() !== repository) {
      throw new Error("Allowlist must point to the repository root");
    }
    const lockPath = join(spool, ".apply-lock-" + sha256(repository));
    try {
      await mkdir(lockPath);
      applyLock = lockPath;
    } catch {
      throw new Error("Another patch integration is already active for this repository checkout");
    }
    const currentHead = git(["-C", repository, "rev-parse", "--verify", "HEAD^{commit}"]).trim();
    if (currentHead !== p.base) {
      throw new Error("Target repository HEAD drifted from approved base commit");
    }
    if (git(["-C", repository, "status", "--porcelain"]).trim() !== "") {
      throw new Error("Target repository has uncommitted changes; clean checkout before applying");
    }
    root = await mkdtemp(join(tmpdir(), "continuum-apply-"));
    const patchFile = join(root, "approved.patch");
    await writeFile(patchFile, request.patch, { mode: 0o600 });
    const expectedFiles = await applyVerifiedPatch({
      repository,
      patchFile,
      root,
      artifactFiles: p.artifactFiles,
      git,
    });
    const upstreamTests = Array.isArray(request.tests)
      ? request.tests.filter(t => typeof t === "string").map(t => t.trim()).filter(Boolean).slice(0, 20).map(t => t.slice(0, 240))
      : [];
    output = {
      status: "verified",
      result: {
        repository: p.repository,
        base: p.base,
        head: currentHead,
        sourceRunId: p.sourceRunId,
        artifactDigest: p.artifactDigest,
        artifactBytes: p.artifactBytes,
        files: expectedFiles,
        ...(upstreamTests.length > 0 ? { tests: upstreamTests, testsRerun: false } : {}),
        diffVerified: true,
        verification: upstreamTests.length > 0
          ? "Approved patch verified against base commit and applied cleanly to target checkout. Upstream test references are agent-reported and were not rerun."
          : "Approved patch verified against base commit and applied cleanly to target checkout.",
      },
    };
  } catch (error) {
    output = { status: "failed", result: { error: (error instanceof Error ? error.message : "Patch integration failed").slice(0, 400) } };
  } finally {
    if (applyLock) await rm(applyLock, { recursive: true, force: true }).catch(() => {});
    if (root) await rm(root, { recursive: true, force: true });
    await publish(dir, output);
  }
}

async function assertNoEscapingSymlinks(rootDir) {
  const rootReal = await realpath(rootDir);
  const stack = [rootReal];
  while (stack.length > 0) {
    const current = stack.pop();
    for (const entry of await readdir(current, { withFileTypes: true })) {
      const full = join(current, entry.name);
      const info = await lstat(full);
      if (info.isSymbolicLink()) {
        await assertSafeSymlinkTarget(rootReal, full, "External symlinks are not allowed in scratch workspaces");
      } else if (info.isDirectory()) {
        stack.push(full);
      }
    }
  }
}

const registry = join(spool,"registry");
async function publishRegistry() {
  const repositories = {};
  for (const [name, local] of Object.entries(allowlist).slice(0,64)) {
    if (!validRepoSlug(name) || typeof local !== "string" || !isAbsolute(local)) continue;
    try {
      const repo = await realpath(local);
      if (git(["-C",repo,"rev-parse","--show-toplevel"]).trim() !== repo) continue;
      const base = git(["-C",repo,"rev-parse","--verify","HEAD^{commit}"]).trim();
      if (commitID.test(base)) repositories[name] = base;
    } catch { /* Omit unavailable checkouts. */ }
  }
  let configured = [];
  if (runnerMode === "local-cli") {
    configured = Object.entries(providers).flatMap(([agent, { intents }]) =>
      providerAvailable(agent, undefined, intents[0]) ?
        [{ agent, model: providerModel(agent), intents }] : []);
  } else {
    try {
      const imageID = docker(["image","inspect","--format","{{.Id}}",image]).trim();
      if (imageID !== checkedImage) {
        installed.clear();
        for (const [agent,{binary}] of Object.entries(providers)) {
          if (!binary || !experimental.has(agent)) continue;
          try {
            docker(["run","--rm",...sandbox,"--network","none",image,"/usr/bin/test","-x",binary]);
            installed.add(agent);
          } catch { /* An unprovisioned adapter remains unavailable. */ }
        }
        checkedImage = imageID;
      }
      configured = Object.entries(providers).flatMap(([agent,{model,wireModel,intents,binary}]) =>
        providerAvailable(agent,undefined,intents[0],process.env[wireModel]) ?
          [{agent,model:process.env[model],wireModel:process.env[wireModel],intents,experimental:!!binary}] : []);
    } catch { /* The image is not ready. */ }
  }
  const activeKey = "browser:" + browserProfileId;
  if ((!lastBrowserProbeAt || Date.now() - lastBrowserProbeAt > 60_000) &&
      ![...active.values()].some(entry => entry.repo === activeKey)) {
    cachedBrowserStatus = await verifyIsolatedBrowserRuntime({
      profileRoot: browserProfileRoot,
      profileId: browserProfileId,
      fingerprint: browserHostFingerprint,
    });
    lastBrowserProbeAt = Date.now();
  }
  const tmp = join(registry,".pending");
  await writeFile(tmp,JSON.stringify({updatedAt:new Date().toISOString(),repositories,providers:configured,browser:cachedBrowserStatus}),{mode:0o644});
  await chmod(tmp,0o644);
  await rename(tmp,join(registry,"status.json"));
}

async function run(dir, id) {
  const names = Object.fromEntries(["agent","gateway","network","verify"].map(kind => [kind,"continuum-"+kind+"-"+id]));
  if (await exists(join(dir, "started"))) {
    if (runnerMode !== "local-cli") cleanup(names);
    await publish(dir,{status:"uncertain",result:{error:"Runner restarted during execution. Confirm that the previous runner stopped."}});
    return;
  }
  await writeFile(join(dir,"started"),"",{flag:"wx",mode:0o600});
  let request;
  try {
    request = JSON.parse(await readFile(join(dir,"request.json"),"utf8"));
  } catch {
    await publish(dir,{status:"failed",result:{error:"Invalid coding request"}});
    return;
  }
  if (request.kind === "apply") {
    await applyPatch(dir, id, request);
    return;
  }
  if (request.kind === "browser-inspect" || request.kind === "browser-submit") {
    await refreshing.catch(() => {});
    const isSubmit = request.kind === "browser-submit";
    const check = validateComputerUseDispatch(request, null, cachedBrowserStatus);
    if (!check.allowed || !check.runtimeEnabled) {
      await publish(dir, redactComputerUseReceipt({
        status: "failed",
        result: { error: check.reason || (isSubmit ? "Browser submission is disabled or runtime is unavailable" : "Browser inspection is disabled or runtime is unavailable") },
      }));
      return;
    }
    const deadlineMs = Date.parse(request.deadline || "") - Date.now();
    if (stopping || await exists(join(dir, "cancel")) || (Number.isFinite(deadlineMs) && deadlineMs <= 0)) {
      await publish(dir, redactComputerUseReceipt({
        status: "cancelled",
        result: { error: isSubmit ? "Browser submission expired or was cancelled before launch" : "Browser inspection expired or was cancelled before launch" },
      }));
      return;
    }
    const controller = new AbortController();
    const cancelWatch = setInterval(async () => {
      if (stopping || await exists(join(dir, "cancel")) || Date.now() >= Date.parse(request.deadline || "")) {
        controller.abort();
      }
    }, 200);
    try {
      const timeoutMs = Number.isFinite(deadlineMs) ? Math.max(1000, Math.min(deadlineMs, 25000)) : 15000;
      const output = isSubmit
        ? await submitForm({
            url: request.action?.destination || request.action?.url,
            allowedOrigins: request.policy?.allowedOrigins || [],
            profileRoot: browserProfileRoot,
            profileId: request.action?.profileId || browserProfileId,
            observationRunId: request.action?.observationRunId || "",
            expectedDomHash: request.action?.domHash || "",
            targetSelector: request.action?.targetSelector || request.action?.target || "",
            formValues: request.action?.formValues || {},
            timeoutMs,
            deadlineAt: Date.parse(request.deadline || ""),
            signal: controller.signal,
          })
        : await inspectPage({
            url: request.action?.destination || request.action?.url,
            allowedOrigins: request.policy?.allowedOrigins || [],
            profileRoot: browserProfileRoot,
            profileId: request.action?.profileId || browserProfileId,
            timeoutMs,
            deadlineAt: Date.parse(request.deadline || ""),
            signal: controller.signal,
          });
      await publish(dir, redactComputerUseReceipt(output));
    } catch (error) {
      await publish(dir, redactComputerUseReceipt({
        status: isSubmit ? "uncertain" : "failed",
        result: { error: error instanceof Error ? error.message : (isSubmit ? "Browser submission failed" : "Browser inspection failed") },
      }));
    } finally {
      clearInterval(cancelWatch);
    }
    return;
  }
  if (request.kind === "computer-use" || isComputerUseTool(request?.action?.tool)) {
    const check = validateComputerUseDispatch(request);
    await publish(dir, redactComputerUseReceipt({
      status: "failed",
      result: { error: check.reason || "Computer-use execution is disabled by policy" },
    }));
    return;
  }
  let root, repository, branch, checkout, usedDocker = false;
  let selected, selectedModel, providerStarted, usage;
  let output = {status:"failed",result:{error:"Coding setup failed"}};
  const logged = new Set();
  const log = async stage => {
    const milestone = codingMilestone(stage, selected);
    if (!milestone || logged.has(stage)) return;
    logged.add(stage);
    await appendFile(join(dir,"events.ndjson"),JSON.stringify(milestone)+"\n",{mode:0o600});
  };
  try {
    const p = request.action;
    const deadline = Date.parse(request.deadline);
    if (request.id !== id || !Number.isFinite(deadline) || !validRepoSlug(p.repository) || !Object.hasOwn(allowlist,p.repository) ||
        !Object.hasOwn(providers,p.agent) || !providers[p.agent].intents.includes(p.intent) ||
        typeof p.prompt !== "string" || p.prompt.length > 12000 || !commitID.test(p.base) || !modelName.test(p.model ?? "") ||
        (p.agent === "antigravity" && !modelName.test(p.wireModel ?? "")) ||
        (p.projectContext !== undefined && (typeof p.projectContext !== "string" || p.projectContext.length > 2400))) throw new Error("Invalid or unauthorized request");
    if (request.artifact !== undefined) {
      const a = request.artifact;
      if (!a || !uuid.test(a.sourceRunId ?? "") || !sha256Hex.test(a.digest ?? "") ||
          !Number.isSafeInteger(a.bytes) || a.bytes <= 0 || a.bytes >= maxPatchBytes || typeof a.patch !== "string" ||
          Buffer.byteLength(a.patch, "utf8") !== a.bytes || sha256(Buffer.from(a.patch, "utf8")) !== a.digest) {
        throw new Error("Approved upstream artifact failed digest or size validation");
      }
    }
    if (stopping || Date.now() >= deadline || await exists(join(dir,"cancel"))) {
      output = {status:"cancelled",result:{summary:"Stopped before starting the provider."}};
      return;
    }
    selected = p.agent;
    if (!providerAvailable(selected,p.model,p.intent,p.wireModel)) {
      if (p.fallbackAgent === selected || !modelName.test(p.fallbackModel ?? "") ||
          !providerAvailable(p.fallbackAgent,p.fallbackModel,p.intent)) throw new Error("The approved provider or model is unavailable");
      selected = p.fallbackAgent;
      await log("routing");
    }
    const {key,model,wireModel,cli} = providers[selected];
    selectedModel = providerModel(selected);
    if (!isAbsolute(allowlist[p.repository])) throw new Error("Allowlist paths must be absolute");
    repository = await realpath(allowlist[p.repository]);
    const top = git(["-C",repository,"rev-parse","--show-toplevel"]).trim();
    if (top !== repository) throw new Error("Allowlist must point to the repository root");
    const base = git(["-C",repository,"rev-parse","--verify",p.base+"^{commit}"]).trim();
    if (base !== p.base) throw new Error("The approved base was not a commit");
    await log("sandbox");
    root = await mkdtemp(join(tmpdir(),"continuum-coding-"));
    checkout = join(root,"base");
    const workspace = join(root,"workspace");
    const baseline = join(root,"baseline");
    branch = "continuum/"+id;
    git(["-C",repository,"worktree","add","--no-checkout","-b",branch,checkout,base]);
    const archive = join(root,"snapshot.tar");
    git(["-C",repository,"archive","--format=tar","-o",archive,base]);
    await mkdir(workspace);
    command("tar",["-xf",archive,"-C",workspace]);
    await cp(workspace, baseline, {recursive:true,verbatimSymlinks:true});
    let handoffPatchName = "";
    if (request.artifact) {
      handoffPatchName = ".continuum-handoff-" + id.slice(0, 8) + ".patch";
      if (!await exists(join(workspace, handoffPatchName))) {
        await writeFile(join(workspace, handoffPatchName), request.artifact.patch, { mode: 0o600 });
        await writeFile(join(baseline, handoffPatchName), request.artifact.patch, { mode: 0o600 });
      } else {
        handoffPatchName = "";
      }
    }
    const useLocalCli = runnerMode === "local-cli" && !!cli;
    let result, diff;
    if (useLocalCli) {
      await assertNoEscapingSymlinks(workspace);
      const executable = findCliExecutable(cli);
      if (!executable) throw new Error(`${selected} CLI is unavailable`);
      if (stopping || Date.now() >= deadline || await exists(join(dir,"cancel"))) {
        output = {status:"cancelled",result:{summary:"Stopped before starting the provider."}};
        return;
      }
      const abortController = new AbortController();
      const check = setInterval(async () => {
        if (!abortController.signal.aborted && (stopping || Date.now()>=deadline || await exists(join(dir,"cancel")))) {
          abortController.abort();
        }
      },500);
      await log("provider_started");
      providerStarted = Date.now();
      try {
        const outcome = await runLocalCli({
          agent:selected, executable, workspace, intent:p.intent, model:selectedModel,
          prompt:p.prompt, projectContext:p.projectContext, signal:abortController.signal,
          emit: async (stage, data) => {
            if (stage === "usage") usage = reportedUsage(data, selected);
            await log(stage);
          },
        });
        if (outcome.cancelled) {
          output = outcome.stopped ? {status:"cancelled",result:{summary:"CLI stop confirmed"}} :
            {status:"uncertain",result:{error:"CLI stop could not be confirmed"}};
          return;
        }
        result = outcome.report;
      } finally {
        clearInterval(check);
      }
      await assertNoEscapingSymlinks(workspace);
      if (handoffPatchName) {
        await rm(join(workspace, handoffPatchName), { force: true });
        await rm(join(baseline, handoffPatchName), { force: true });
      }
      await log("diff_ready");
      diff = git(["-C",root,"diff","--no-index","--binary","--no-ext-diff","--no-textconv","--no-renames","--","baseline","workspace"],{allow:[1],omitOverflow:true});
    } else {
      usedDocker = true;
      docker(["network","create","--internal","-o","com.docker.network.bridge.gateway_mode_ipv4=isolated",names.network]);
      docker(["run","-d","--name",names.gateway,...sandbox,"--network","bridge","--env",key,"--env",model,
        ...(wireModel ? ["--env",wireModel] : []),
        "--env","CONTINUUM_CALL_LIMIT=20",image,"node","/opt/continuum/gateway.mjs"]);
      docker(["network","connect","--alias","gateway",names.network,names.gateway]);
      if (stopping || Date.now() >= deadline || await exists(join(dir,"cancel"))) {
        output = {status:"cancelled",result:{summary:"Stopped before starting the provider."}};
        return;
      }
      const mount = p.intent === "coding" ? workspace+":/work:rw" : workspace+":/work:ro";
      await log("provider_started");
      providerStarted = Date.now();
      const child = spawn("docker",["run","--rm","-i","--name",names.agent,...sandbox,"--network",names.network,
        "--env",model,"--env","CONTINUUM_CLAUDE_BUDGET","--volume",mount,image],{stdio:["pipe","pipe","pipe"]});
      child.stdin.on("error",()=>{});
      child.stdin.end(JSON.stringify({id,deadline:request.deadline,action:{agent:selected,intent:p.intent,prompt:p.prompt,projectContext:p.projectContext}}));
      child.stderr.resume();
      const exited = new Promise(resolve => { child.on("close",resolve); child.on("error",()=>resolve(-1)); });
      let cancelled = false;
      let stopped = false;
      const check = setInterval(async () => {
        if (!cancelled && (stopping || Date.now()>=deadline || await exists(join(dir,"cancel")))) {
          cancelled = true;
          stopped = spawnSync("docker",["rm","-f",names.agent],{stdio:"ignore",timeout:15000}).status===0;
          child.kill();
        }
      },500);
      try {
        const lines = createInterface({input:child.stdout});
        for await (const line of lines) {
          if (line.length > 100000) continue;
          try {
            const e = JSON.parse(line);
            if (e.stage === "result") result=e.data;
            else {
              if (e.stage === "usage") usage=reportedUsage(e.data,selected);
              await log(e.stage);
            }
          } catch {
            // SDK stderr and non-JSON diagnostic output are excluded from the event stream.
          }
        }
        const code = await exited;
        if (cancelled) {
          output = stopped ? {status:"cancelled",result:{summary:"Sandbox stop confirmed"}} :
            {status:"uncertain",result:{error:"Sandbox stop could not be confirmed"}};
          return;
        }
        if (code!==0 || !result?.summary) throw new Error("Agent failed to produce a report. See the execution timeline.");
      } finally { clearInterval(check); }
      // Compare the exported trees in a fresh container with no network. Workspace content is never executed on the host.
      if (handoffPatchName) {
        await rm(join(workspace, handoffPatchName), { force: true });
        await rm(join(baseline, handoffPatchName), { force: true });
      }
      await log("diff_ready");
      diff = docker(["run","--rm","--name",names.verify,...sandbox,"--network","none",
        "--volume",baseline+":/base:ro","--volume",workspace+":/work:ro",image,
        "git","-c","core.quotePath=true","diff","--no-index","--binary","--no-ext-diff","--no-textconv","--no-renames","--","/base","/work"],{allow:[1],omitOverflow:true});
    }
    if (p.intent !== "coding" && diff !== "") throw new Error("A read-only run produced unexpected changes");
    let files = [];
    if (diff !== "") {
      const rawFiles = useLocalCli
        ? git(["-C",root,"diff","--no-index","--raw","-z","--no-renames","--","baseline","workspace"],{allow:[1],omitOverflow:true})
        : docker(["run","--rm","--name",names.verify,...sandbox,"--network","none",
            "--volume",baseline+":/base:ro","--volume",workspace+":/work:ro",image,
            "git","diff","--no-index","--raw","-z","--no-renames","--","/base","/work"],{allow:[1],omitOverflow:true});
      if (rawFiles === null) {
        if (diff !== null) throw new Error("Patch file list exceeds runner buffer limit");
      } else {
        files = parseRawDiffZ(rawFiles);
      }
    }
    await log("report_ready");
    const diffBytes = typeof diff === "string" ? Buffer.byteLength(diff, "utf8") : null;
    const safeDiff = diffBytes !== null && diffBytes < maxPatchBytes ? diff : undefined;
    const omittedReason = diffBytes === null || diffBytes >= maxPatchBytes ? patchSizeMessage : undefined;
    output = {status:"observed",result:{...result,base,files,diff:safeDiff,
      patchUnavailable:omittedReason,
      artifact:artifactManifest(id, p.repository, base, files, diff, omittedReason),
      verification:p.intent === "coding" ? "Changes independently checked. Issue resolution and test results require review." : "Read-only report produced."}};
  } catch (error) {
    await log("error").catch(() => {});
    output = {status:"failed",result:{error:(error instanceof Error?error.message:"Runner failed").slice(0,400)}};
  } finally {
    if (usedDocker && providerStarted && usage?.inputTokens == null && usage?.outputTokens == null && usage?.totalTokens == null) {
      try {
        const raw = docker(["exec", names.gateway, "node", "-e", "fetch('http://127.0.0.1:9000/usage').then(r=>r.ok?r.text():Promise.reject()).then(t=>process.stdout.write(t)).catch(()=>process.exit(1))"], { timeout: 5000 });
        usage = mergeGatewayUsage(usage, raw, selected);
      } catch {}
    }
    if (providerStarted) Object.assign(output.result,{provider:selected,model:selectedModel,
      elapsedMs:Date.now()-providerStarted,usage:usage??reportedUsage()});
    if (usedDocker) cleanup(names);
    if (repository && checkout && checkout.startsWith(root ?? "-")) {
      try { git(["-C",repository,"worktree","remove","--force",checkout]); } catch {
        console.error("Unable to unregister scratch Git worktree", checkout);
      }
      try { git(["-C",repository,"branch","-D",branch]); } catch {}
    }
    if (root) await rm(root,{recursive:true,force:true});
    await publish(dir,output);
  }
}

await mkdir(spool,{recursive:true,mode:0o700});
const lock = join(spool,".runner-lock");
try { await mkdir(lock); } catch { throw new Error("Another runner is active, or .runner-lock remains from a crash. Confirm it stopped before removing the lock."); }
let refreshing = Promise.resolve();
let refreshTimer;
const active = new Map();
try {
  for (const entry of await readdir(spool)) {
    if (entry.startsWith(".apply-lock-")) {
      await rm(join(spool, entry), { recursive: true, force: true }).catch(() => {});
    }
  }
  await mkdir(registry,{recursive:true,mode:0o755});
  await publishRegistry();
  refreshTimer = setInterval(() => {
    refreshing = refreshing.then(publishRegistry).catch(() => console.error("Could not refresh coding runner availability"));
  },15000);
  while (!stopping) {
    for (const id of await readdir(spool)) {
      if (stopping) break;
      if (active.size >= 2) break;
      const dir = join(spool,id);
      if (!uuid.test(id) || active.has(id) || !await exists(join(dir,"request.json")) || await exists(join(dir,"result.json"))) continue;
      const reqMeta = await readFile(join(dir,"request.json"),"utf8").then(raw=>JSON.parse(raw)).catch(()=>null);
      const repo = (reqMeta?.kind === "browser-inspect" || reqMeta?.kind === "browser-submit")
        ? "browser:" + String(reqMeta?.action?.profileId || browserProfileId).toLowerCase()
        : (Object.hasOwn(allowlist,reqMeta?.action?.repository) ? await realpath(allowlist[reqMeta?.action?.repository]).catch(()=>reqMeta?.action?.repository) : reqMeta?.action?.repository);
      if ([...active.values()].some(entry=>entry.repo===repo)) continue;
      active.set(id,{repo,task:run(dir,id).catch(()=>console.error("Could not finish a coding request")).finally(()=>active.delete(id))});
    }
    if (!stopping) await pause(900);
  }
} finally {
  stopping = true;
  clearInterval(refreshTimer);
  await Promise.all([...active.values()].map(entry=>entry.task));
  await refreshing;
  try { await rm(join(registry,"status.json"),{force:true}); }
  finally { await rm(lock,{recursive:true}); }
}
