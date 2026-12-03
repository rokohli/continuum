import { spawn } from "node:child_process";
import { lstat, mkdtemp, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { createInterface } from "node:readline";

const gateway = "http://gateway:9000/grok/v1";
const key = "continuum-proxy";
const modelID = /^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$/;

export async function checkGrokWorkspace(workspace) {
  // Project config can supply executable plugins and change permission rules.
  const customization = await lstat(join(workspace,".grok")).catch(error=>{
    if (error.code === "ENOENT") return null;
    throw error;
  });
  if (customization) throw new Error("Grok requires a snapshot without .grok customizations");
}

// The host runner supplies the read-only or writable snapshot and network sandbox.
export async function runGrok(prompt, { intent, model, emit, signal, launch = spawn }) {
  if (!modelID.test(model ?? "") || !["coding","review","triage"].includes(intent)) {
    throw new Error("Grok requires a configured model and supported intent");
  }
  await checkGrokWorkspace("/work");
  const home = await mkdtemp(join(tmpdir(),"continuum-grok-"));
  try {
    await writeFile(join(home,"config.toml"),`[model.continuum-grok]
model = "${model}"
base_url = "${gateway}"
env_key = "XAI_API_KEY"
api_backend = "responses"

[compat.cursor]
mcps = false
hooks = false

[compat.claude]
mcps = false
hooks = false
`,{mode:0o600});
    const writable = intent === "coding";
    const tools = writable ? "Read,Glob,Grep,Edit,Write,Bash" : "Read,Glob,Grep";
    const args = ["--no-auto-update","--disable-web-search","--no-subagents","--no-memory",
      "--model","continuum-grok","--tools",tools,"--max-turns","20"];
    for (const tool of tools.split(",")) args.push("--allow",tool);
    const proc = launch("grok",[...args,"agent","stdio"],{
      cwd:"/work",stdio:["pipe","pipe","ignore"],
      env:{PATH:process.env.PATH,HOME:home,GROK_HOME:home,XAI_API_KEY:key,
        GROK_XAI_API_BASE_URL:gateway,GROK_MODELS_BASE_URL:gateway,
        GROK_WEB_FETCH:"0",GROK_WRITE_FILE:writable?"1":"0",GROK_GOAL:"0"},
    });
    return await promptGrok(proc,prompt,emit,signal);
  } finally {
    await rm(home,{recursive:true,force:true});
  }
}

async function promptGrok(proc,prompt,emit,signal) {
  const lines = createInterface({input:proc.stdout,crlfDelay:Infinity});
  let active, failed, session, usage, denied, bytes = 0, nextID = 0, summary = "";
  function fail(message) {
    failed ??= new Error(message);
    active?.reject(failed);
  }
  function send(value) {
    proc.stdin.write(JSON.stringify({jsonrpc:"2.0",...value})+"\n");
  }
  const abort = () => {
    if (session && proc.stdin.writable) send({method:"session/cancel",params:{sessionId:session}});
    fail("Grok run cancelled");
  };
  signal?.addEventListener("abort",abort,{once:true});
  proc.once("error",()=>fail("Could not start Grok"));
  proc.once("exit",()=>fail("Grok exited before returning a final result"));
  proc.stdin.on("error",()=>fail("Grok protocol pipe closed"));
  proc.stdout.on("data",chunk=>{
    bytes += chunk.length;
    if (bytes > 2_000_000) {
      fail("Grok exceeded the protocol output limit");
      proc.kill();
    }
  });
  lines.on("line",line=>{
    if (failed) return;
    let value;
    try { value = JSON.parse(line); } catch { fail("Grok returned invalid protocol output"); return; }
    if (value?.jsonrpc !== "2.0") { fail("Grok returned an invalid protocol version"); return; }
    if (typeof value.method === "string" && Object.hasOwn(value,"id")) {
      denied = true;
      if (value.method === "session/request_permission") {
        send({id:value.id,result:{outcome:{outcome:"cancelled"}}});
      } else {
        send({id:value.id,error:{code:-32601,message:"Client capability unavailable"}});
      }
      return;
    }
    if (value.method === "session/update" && session && value.params?.sessionId === session) {
      const update = value.params.update;
      if (update?.sessionUpdate === "agent_message_chunk" && update.content?.type === "text" &&
          typeof update.content.text === "string") {
        summary = (summary + update.content.text).slice(0,20000);
      }
      if (update?.sessionUpdate === "usage_update" && Number.isSafeInteger(update.used) && update.used >= 0 &&
          Number.isSafeInteger(update.size) && update.size > 0) {
        usage = {contextTokens:update.used,contextCapacity:update.size};
        if (update.cost?.currency === "USD" && Number.isFinite(update.cost.amount) && update.cost.amount >= 0) {
          usage.reportedUsd = update.cost.amount;
        }
      }
      return;
    }
    if (active && value.id === active.id) {
      if (value.error || !value.result || typeof value.result !== "object") {
        fail("Grok rejected the protocol request");
      } else {
        active.resolve(value.result);
      }
    }
  });
  async function request(method,params,ms=30000) {
    if (failed) throw failed;
    const timer = setTimeout(()=>fail("Grok protocol request timed out"),ms);
    try {
      return await new Promise((resolve,reject)=>{
        active = {id:++nextID,resolve,reject};
        send({id:active.id,method,params});
      });
    } finally {
      clearTimeout(timer);
      active = undefined;
    }
  }
  try {
    if (signal?.aborted) abort();
    const init = await request("initialize",{protocolVersion:1,clientCapabilities:{}});
    if (init.protocolVersion !== 1 || !Array.isArray(init.authMethods) ||
        !init.authMethods.some(method=>method?.id === "xai.api_key")) {
      throw new Error("Grok did not offer the required API-key protocol");
    }
    await request("authenticate",{methodId:"xai.api_key",_meta:{headless:true}});
    const created = await request("session/new",{cwd:"/work",mcpServers:[]});
    if (typeof created.sessionId !== "string" || !created.sessionId || created.sessionId.length > 250) {
      throw new Error("Grok did not return a valid session ID");
    }
    session = created.sessionId;
    const done = await request("session/prompt",{sessionId:session,prompt:[{type:"text",text:prompt}]},30*60*1000);
    if (usage) emit("usage",usage);
    if (failed) throw failed;
    if (denied || done.stopReason !== "end_turn" || !summary.trim()) {
      throw new Error("Grok did not complete the approved task");
    }
    return {summary:summary.trim(),session,commands:[],
      testEvidence:"The provider report is observational. Verify work against the independently collected diff."};
  } finally {
    signal?.removeEventListener("abort",abort);
    lines.close();
    if (proc.exitCode === null && !proc.killed) proc.kill();
  }
}
