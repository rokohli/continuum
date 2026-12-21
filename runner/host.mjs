import { codingMilestone } from "./milestones.mjs";
import { spawn, spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import { access, appendFile, chmod, cp, lstat, mkdir, mkdtemp, readFile, readdir, readlink, realpath, rename, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { dirname, isAbsolute, join, relative, resolve } from "node:path";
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
  const outputTokens = tokens(usage?.output_tokens ?? usage?.outputTokens);
  // Claude reports cache reads and writes separately from its input token count.
  const additive = provider === "claude" ? [inputTokens,cachedInputTokens,tokens(usage?.cache_creation_input_tokens),outputTokens] :
    provider === "codex" ? [inputTokens,outputTokens] : [tokens(usage?.total_tokens)];
  const totalTokens = additive.includes(null) ? null : tokens(additive.reduce((sum,value)=>sum+value,0));
  return {
    inputTokens,cachedInputTokens,outputTokens,totalTokens,
    costUSD:Number.isFinite(data?.usd ?? data?.reportedUsd) && (data.usd ?? data.reportedUsd) >= 0 ? data.usd ?? data.reportedUsd : null,
    contextTokens:tokens(data?.contextTokens),
    quotaRemaining:null,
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
const git = (args, options) => command("git", args, {env: gitEnv, ...options});
const exists = p => access(p).then(() => true, () => false);
function cleanup(names) {
  for (const args of [["rm","-f",names.agent,names.gateway,names.verify],["network","rm",names.network]]) {
    spawnSync("docker",args,{stdio:"ignore",timeout:15000});
  }
}
const maxReceiptBytes = 1 << 20;
const patchSizeMessage = "The complete patch exceeds the receipt limit and was omitted.";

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

function artifactManifest(id, repository, base, files, diff, omittedReason) {
  if (diff === null || (typeof diff === "string" && diff.length >= 500000)) {
    return {
      kind: "patch", runId: id, repository, base, status: "omitted",
      bytes: typeof diff === "string" ? Buffer.byteLength(diff, "utf8") : 0,
      files, omittedReason: omittedReason || patchSizeMessage,
    };
  }
  if (!diff) {
    return { kind: "patch", runId: id, repository, base, status: "none", bytes: 0, files: [] };
  }
  return {
    kind: "patch", runId: id, repository, base, status: "ready",
    digest: sha256(Buffer.from(diff, "utf8")),
    bytes: Buffer.byteLength(diff, "utf8"),
    files,
  };
}

function validatePatchPaths(patch) {
  const files = [];
  const check = (raw, prefixes) => {
    if (!raw || raw.includes("\0") || raw.startsWith('"')) {
      throw new Error("Patch contains an unsupported or unsafe file path");
    }
    const prefix = prefixes.find(p => raw.startsWith(p));
    if (!prefix) {
      throw new Error("Patch path is outside the isolated workspace prefix");
    }
    const rel = raw.slice(prefix.length);
    const parts = rel.split("/");
    if (!rel || parts.some(part => !part || part === "." || part === ".." || part === ".git")) {
      throw new Error("Patch contains an invalid relative path");
    }
    if (!files.includes(rel) && files.length < 300) files.push(rel);
  };
  for (const line of patch.split("\n")) {
    if (line.startsWith("diff --git ")) {
      const rest = line.slice("diff --git ".length);
      const mid = rest.indexOf(" b/");
      if (mid <= 0) throw new Error("Unsupported diff header");
      check(rest.slice(0, mid), ["a/baseline/", "a/base/", "a/workspace/", "a/work/"]);
      check(rest.slice(mid + 1), ["b/workspace/", "b/work/", "b/baseline/", "b/base/"]);
    } else if (line.startsWith("--- ") && line !== "--- /dev/null") {
      check(line.slice(4), ["a/baseline/", "a/base/", "a/workspace/", "a/work/"]);
    } else if (line.startsWith("+++ ") && line !== "+++ /dev/null") {
      check(line.slice(4), ["b/workspace/", "b/work/", "b/baseline/", "b/base/"]);
    } else if (line.startsWith("rename from ") || line.startsWith("copy from ")) {
      check("a/" + line.slice(line.indexOf("from ") + 5), ["a/baseline/", "a/base/", "a/workspace/", "a/work/"]);
    } else if (line.startsWith("rename to ") || line.startsWith("copy to ")) {
      check("b/" + line.slice(line.indexOf("to ") + 3), ["b/workspace/", "b/work/", "b/baseline/", "b/base/"]);
    }
  }
  if (files.length === 0) {
    throw new Error("Patch contains no changed files");
  }
  return files;
}

async function applyPatch(dir, id, request) {
  let root;
  let output = { status: "failed", result: { error: "Patch integration failed" } };
  try {
    const p = request.action;
    const deadline = Date.parse(request.deadline);
    if (request.id !== id || !Number.isFinite(deadline) || !p ||
        !validRepoSlug(p.repository) || !Object.hasOwn(allowlist, p.repository) ||
        !commitID.test(p.base ?? "") || !uuid.test(p.sourceRunId ?? "") ||
        !sha256Hex.test(p.artifactDigest ?? "") ||
        !Number.isSafeInteger(p.artifactBytes) || p.artifactBytes <= 0 || p.artifactBytes >= 500000 ||
        typeof request.patch !== "string" || request.patch.length >= 500000) {
      throw new Error("Invalid or unauthorized patch apply request");
    }
    if (stopping || Date.now() >= deadline || await exists(join(dir, "cancel"))) {
      output = { status: "cancelled", result: { summary: "Stopped before applying the patch." } };
      return;
    }
    const patchBuf = Buffer.from(request.patch, "utf8");
    if (patchBuf.byteLength !== p.artifactBytes || sha256(patchBuf) !== p.artifactDigest) {
      throw new Error("Patch artifact failed digest or size validation");
    }
    const expectedFiles = validatePatchPaths(request.patch);
    if (Array.isArray(p.artifactFiles) && p.artifactFiles.length > 0) {
      const sameFiles = expectedFiles.length === p.artifactFiles.length &&
        expectedFiles.every(file => p.artifactFiles.includes(file));
      if (!sameFiles) {
        throw new Error("Patch file list did not match the approved manifest");
      }
    }
    if (!isAbsolute(allowlist[p.repository])) throw new Error("Allowlist paths must be absolute");
    const repository = await realpath(allowlist[p.repository]);
    if (git(["-C", repository, "rev-parse", "--show-toplevel"]).trim() !== repository) {
      throw new Error("Allowlist must point to the repository root");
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
    try {
      git(["-C", repository, "apply", "--check", "-p2", patchFile]);
    } catch {
      throw new Error("Patch conflicts with target repository at the approved base commit");
    }
    git(["-C", repository, "apply", "-p2", patchFile]);
    try {
      await assertNoEscapingSymlinks(repository);
      const tracked = git(["-C", repository, "diff", "--name-only", "HEAD"]).split("\n").filter(Boolean);
      const untracked = git(["-C", repository, "ls-files", "--others", "--exclude-standard"]).split("\n").filter(Boolean);
      const changed = [...new Set([...tracked, ...untracked])].sort();
      const expected = [...expectedFiles].sort();
      if (changed.length !== expected.length || changed.some((file, index) => file !== expected[index])) {
        throw new Error("Applied changes did not match the approved patch files");
      }
    } catch (verifyError) {
      try { git(["-C", repository, "apply", "-R", "-p2", patchFile]); } catch {}
      throw verifyError;
    }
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
        diffVerified: true,
        verification: "Approved patch verified against base commit and applied cleanly to target checkout.",
      },
    };
  } catch (error) {
    output = { status: "failed", result: { error: (error instanceof Error ? error.message : "Patch integration failed").slice(0, 400) } };
  } finally {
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
        const rawTarget = await readlink(full);
        const resolved = resolve(dirname(full), rawTarget);
        const rel = relative(rootReal, resolved);
        if (rel === ".." || rel.startsWith("../") || isAbsolute(rel)) {
          throw new Error("External symlinks are not allowed in scratch workspaces");
        }
        try {
          const actual = await realpath(resolved);
          const actualRel = relative(rootReal, actual);
          if (actualRel === ".." || actualRel.startsWith("../") || isAbsolute(actualRel)) {
            throw new Error("External symlinks are not allowed in scratch workspaces");
          }
        } catch (err) {
          if (err?.code !== "ENOENT") throw err;
        }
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
  const tmp = join(registry,".pending");
  await writeFile(tmp,JSON.stringify({updatedAt:new Date().toISOString(),repositories,providers:configured}),{mode:0o644});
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
          !Number.isSafeInteger(a.bytes) || a.bytes <= 0 || a.bytes >= 500000 || typeof a.patch !== "string" ||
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
      diff = git(["-C",root,"diff","--no-index","--binary","--no-ext-diff","--no-textconv","--","baseline","workspace"],{allow:[1],omitOverflow:true});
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
        "git","-c","core.quotePath=true","diff","--no-index","--binary","--no-ext-diff","--no-textconv","--","/base","/work"],{allow:[1],omitOverflow:true});
    }
    if (p.intent !== "coding" && diff !== "") throw new Error("A read-only run produced unexpected changes");
    const files = (diff ?? "").split("\n").filter(line=>line.startsWith("+++ ") || line.startsWith("--- ")).flatMap(line=>{
      const path=line.slice(4).replace(/^([ab]\/(work|base|workspace|baseline)\/)/,"");
      return path==="/dev/null"?[]:[path];
    }).filter((path,i,list)=>list.indexOf(path)===i).slice(0,300);
    await log("report_ready");
    const safeDiff = diff !== null && diff.length < 500000 ? diff : undefined;
    const omittedReason = diff === null || diff.length >= 500000 ? patchSizeMessage : undefined;
    output = {status:"observed",result:{...result,base,files,diff:safeDiff,
      patchUnavailable:omittedReason,
      artifact:artifactManifest(id, p.repository, base, files, diff, omittedReason),
      verification:p.intent === "coding" ? "Changes independently checked. Issue resolution and test results require review." : "Read-only report produced."}};
  } catch (error) {
    await log("error").catch(() => {});
    output = {status:"failed",result:{error:(error instanceof Error?error.message:"Runner failed").slice(0,400)}};
  } finally {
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
      const name = await readFile(join(dir,"request.json"),"utf8").then(raw=>JSON.parse(raw).action?.repository).catch(()=>undefined);
      const repo = Object.hasOwn(allowlist,name) ? await realpath(allowlist[name]).catch(()=>name) : name;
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
