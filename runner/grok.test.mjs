import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { mkdir, mkdtemp, readFile, rm, symlink } from "node:fs/promises";
import { join } from "node:path";
import { tmpdir } from "node:os";
import { test } from "node:test";
import { checkGrokWorkspace, runGrok } from "./grok.mjs";

test("Grok refuses project customization before loading configuration", async () => {
  const root = await mkdtemp(join(tmpdir(),"grok-fixture-"));
  try {
    await checkGrokWorkspace(root);
    const customization = join(root,".grok");
    await mkdir(customization);
    await assert.rejects(checkGrokWorkspace(root), /without \.grok/);
    await rm(customization,{recursive:true});
    await symlink("missing",customization);
    await assert.rejects(checkGrokWorkspace(root), /without \.grok/);
  } finally {
    await rm(root,{recursive:true});
  }
});

const agent = `
const assert = require("node:assert/strict");
const scenario = process.argv[1];
const send = msg => console.log(JSON.stringify({jsonrpc:"2.0",...msg}));
require("node:readline").createInterface({input:process.stdin}).on("line",line=>{
  const {id,method,params,result} = JSON.parse(line);
  if (id===100) {
    assert.deepEqual(result,{outcome:{outcome:"cancelled"}});
    send({id:4,result:{stopReason:"end_turn"}});
    return;
  }
  if (method==="initialize") send({id,result:{protocolVersion:1,authMethods:[{id:"xai.api_key"}]}});
  if (method==="authenticate") {
    assert.equal(params.methodId,"xai.api_key");
    send({id,result:{}});
  }
  if (method==="session/new") {
    assert.deepEqual(params,{cwd:"/work",mcpServers:[]});
    send({id,result:{sessionId:"session-fixture"}});
  }
  if (method==="session/prompt") {
    assert.equal(params.prompt[0].text,"Review the test fixture");
    const update = (sessionId,update) => send({method:"session/update",params:{sessionId,update}});
    update("other-session",{sessionUpdate:"agent_message_chunk",content:{type:"text",text:"wrong scope"}});
    update(params.sessionId,{sessionUpdate:"agent_message_chunk",content:{type:"text",text:"Fixture reviewed."}});
    update(params.sessionId,{sessionUpdate:"usage_update",used:50,size:1000,cost:{amount:0.02,currency:"USD"}});
    if (scenario==="permission") {
      send({id:100,method:"session/request_permission",params:{sessionId:params.sessionId}});
    } else {
      send({id,result:{stopReason:scenario==="incomplete"?"max_tokens":"end_turn"}});
    }
  }
});
`;

async function runFixture(scenario,intent) {
  const usage = [];
  let config;
  const run = runGrok("Review the test fixture",{intent,model:"grok-fixture",
    emit:(stage,value)=>usage.push({stage,value}),launch:(cmd,args,options)=>{
      assert.equal(cmd,"grok");
      assert.equal(options.cwd,"/work");
      assert.equal(options.env.XAI_API_KEY,"continuum-proxy");
      assert.equal(options.env.GROK_XAI_API_BASE_URL,"http://gateway:9000/grok/v1");
      assert.equal(options.env.GROK_MODELS_BASE_URL,options.env.GROK_XAI_API_BASE_URL);
      assert.equal(options.env.CURSOR_API_KEY,undefined);
      assert.equal(options.env.OPENAI_API_KEY,undefined);
      assert.equal(options.env.ANTHROPIC_API_KEY,undefined);
      assert.equal(options.env.GROK_WRITE_FILE,intent==="coding"?"1":"0");
      assert.equal(args[args.indexOf("--tools")+1].includes("Bash"),intent==="coding");
      assert.ok(args.includes("--disable-web-search"));
      config = readFile(join(options.env.GROK_HOME,"config.toml"),"utf8");
      return spawn(process.execPath,["-e",agent,scenario],{...options,cwd:process.cwd()});
    }});
  const report = await run;
  assert.match(await config,/api_backend = "responses"/);
  return {usage,report};
}

test("Grok accepts only its bounded local gateway, session and completed report",async()=>{
  const {usage,report} = await runFixture("complete","review");
  assert.equal(report.session,"session-fixture");
  assert.equal(report.summary,"Fixture reviewed.");
  assert.deepEqual(usage,[{stage:"usage",value:{contextTokens:50,contextCapacity:1000,reportedUsd:0.02}}]);
});

test("Grok rejects a permission callback and an incomplete result",async()=>{
  for (const scenario of ["permission","incomplete"]) {
    await assert.rejects(runFixture(scenario,"coding"),/did not complete the approved task/);
  }
});
