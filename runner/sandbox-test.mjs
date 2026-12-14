// Local smoke test with synthetic provider output. No model API is called.
import assert from "node:assert/strict";
import { spawn, execFileSync } from "node:child_process";
import { mkdtemp, mkdir, readFile, writeFile, rm } from "node:fs/promises";
import { join } from "node:path";
import { tmpdir } from "node:os";
import { randomUUID } from "node:crypto";
import { setTimeout as delay } from "node:timers/promises";

const dir = await mkdtemp(join(tmpdir(),"continuum-sandbox-test-"));
const repo = join(dir,"repo");
const otherRepo = join(dir,"other");
const spool = join(dir,"spool");
const image = "continuum-coding:smoke-" + process.pid;
const command = (name,args,options={})=>execFileSync(name,args,{stdio:["ignore","pipe","pipe"],...options}).toString();
let runner;
let runnerExit;
try{
  await mkdir(repo);
  command("git",["init","-q",repo]);
  await writeFile(join(repo,"sample.txt"),"before\n");
  command("git",["-C",repo,"add","sample.txt"]);
  command("git",["-C",repo,"-c","user.email=synthetic@example.test","-c","user.name=Fixture","commit","-qm","initial"]);
  const base=command("git",["-C",repo,"rev-parse","HEAD"]).trim();
  command("git",["clone","-q",repo,otherRepo]);
  await writeFile(join(dir,"mock.mjs"),`
    import {readFile,writeFile} from "node:fs/promises";
    import assert from "node:assert/strict";
    const p=JSON.parse(await readFile("/dev/stdin","utf8")).action;
    assert.equal(process.env.OPENAI_API_KEY,undefined);
    assert.equal(process.env.ANTHROPIC_API_KEY,undefined);
    assert.equal(process.env.XAI_API_KEY,undefined);
    assert.equal(process.env.GEMINI_API_KEY,undefined);
    assert.equal(await readFile("/work/sample.txt","utf8"),"before\\n");
    if (p.prompt === "fixture hold") {
      console.log(JSON.stringify({stage:"tool",data:{name:"fixtureWaiting"}}));
      await new Promise(resolve=>setTimeout(resolve,30000));
    }
    if (p.prompt === "fixture failure") {
      console.log(JSON.stringify({stage:"usage",data:{input_tokens:3}}));
      process.exit(1);
    }
    if (p.prompt === "oversized file") await writeFile("/work/oversized.txt","x".repeat(525000)+"\\n");
    else if (p.prompt === "verification overflow") await writeFile("/work/oversized.txt","x".repeat(660000)+"\\n");
    else if (p.prompt === "oversized encoded receipt") await writeFile("/work/escaped.txt",String.fromCharCode(1).repeat(177000)+"\\n");
    else if (p.prompt === "binary file") await writeFile("/work/image.bin",Buffer.from([0,1,2,3]));
    else if(p.intent==="coding") await writeFile("/work/sample.txt","after\\n");
    else await assert.rejects(writeFile("/work/sample.txt","should fail"));
    const usage = p.agent === "claude" ?
      {usage:{input_tokens:45,cache_read_input_tokens:8,cache_creation_input_tokens:6,output_tokens:12}} :
      {input_tokens:45,cached_input_tokens:26,output_tokens:12};
    console.log(JSON.stringify({stage:"usage",data:usage}));
    console.log(JSON.stringify({stage:"result",data:{summary:p.agent+" synthetic report",commands:[{command:"offline check",exitCode:0}]}}));
  `);
  await writeFile(join(dir,"Dockerfile"),'FROM continuum-coding:local\nCOPY mock.mjs /opt/continuum/mock.mjs\nCMD ["node","/opt/continuum/mock.mjs"]\n');
  command("docker",["build","-q","-t",image,dir]);
  runner=spawn(process.execPath,[new URL("host.mjs",import.meta.url).pathname],{
    stdio:"inherit",env:{...process.env,CODING_RUNNER_MODE:"docker",CODING_SPOOL:spool,CODING_LOCAL_REPOS:JSON.stringify({"test/project":repo,"test/other":otherRepo}),CODING_IMAGE:image,
    CONTINUUM_CODEX_MODEL:"fixture",CONTINUUM_CLAUDE_MODEL:"fixture",OPENAI_API_KEY:"fixture",ANTHROPIC_API_KEY:"fixture"},
  });
  runnerExit=new Promise(resolve=>runner.once("close",resolve));
  let registry;
  for(let n=0;n<15;n++){
    try{registry=JSON.parse(await readFile(join(spool,"registry","status.json"),"utf8"));break;}catch(e){if(e.code!=="ENOENT")throw e;}
    await delay(1000);
  }
  assert.equal(registry?.repositories["test/project"],base);
  assert.equal(registry.providers.length,2);
  await writeFile(join(repo,"sample.txt"),"newer HEAD\n");
  command("git",["-C",repo,"-c","user.email=synthetic@example.test","-c","user.name=Fixture","commit","-qam","advance HEAD"]);
  command("git",["-C",repo,"replace",base,"HEAD"]);
  async function enqueue(action, {cancelled=false,deadline=new Date(Date.now()+60_000)}={}) {
    const id=randomUUID(),run=join(spool,id);
    await mkdir(run,{recursive:true});
    if(cancelled) await writeFile(join(run,"cancel"),"");
    await writeFile(join(run,"request.json"),JSON.stringify({id,deadline,action:{repository:"test/project",prompt:"Synthetic task",...action}}));
    return run;
  }
  async function finish(run) {
    for(let n=0;n<45;n++){
      try{return JSON.parse(await readFile(join(run,"result.json"),"utf8"));}catch(e){if(e.code!=="ENOENT")throw e;}
      await delay(1000);
    }
    throw new Error("Timed out waiting for the synthetic runner");
  }
  const request = async action => finish(await enqueue(action));
  for(const [agent,intent] of [["codex","coding"],["claude","review"]]){
    const run=await enqueue({agent,intent,base,model:"fixture"});
    const outcome=await finish(run);
    assert.equal(outcome?.status,"observed",JSON.stringify(outcome));
    const rawEvents=await readFile(join(run,"events.ndjson"),"utf8");
    assert.ok(Buffer.byteLength(rawEvents)<4096);
    assert.doesNotMatch(rawEvents,/Synthetic task|test\/project|offline check/);
    assert.deepEqual(rawEvents.trim().split("\n").map(line=>JSON.parse(line).stage),
      ["sandbox","provider_started","usage","diff_ready","report_ready"]);
    assert.equal(outcome.result.base,base);
    assert.equal(outcome.result.usage.inputTokens,45);
    assert.equal(outcome.result.usage.totalTokens,agent==="claude"?71:57);
    assert.equal(outcome.result.usage.costUSD,null);
    assert.equal(outcome.result.summary,agent+" synthetic report");
    if(intent==="coding")assert.match(outcome.result.diff,/\+after/);
    else assert.equal(outcome.result.diff,"");
    assert.equal(await readFile(join(repo,"sample.txt"),"utf8"),"newer HEAD\n");
  }
  for (const prompt of ["oversized file","verification overflow","oversized encoded receipt"]) {
    const outcome=await request({agent:"codex",intent:"coding",base,model:"fixture",prompt});
    assert.equal(outcome.status,"observed",JSON.stringify(outcome));
    assert.equal(outcome.result.diff,undefined);
    assert.match(outcome.result.patchUnavailable,/complete patch exceeds/);
    assert.ok(Buffer.byteLength(JSON.stringify(outcome))<=1<<20);
  }
  const binary=await request({agent:"codex",intent:"coding",base,model:"fixture",prompt:"binary file"});
  assert.equal(binary.status,"observed",JSON.stringify(binary));
  assert.match(binary.result.diff,/GIT binary patch/);
  const binaryPatch=join(dir,"verified.patch");
  await writeFile(binaryPatch,binary.result.diff);
  command("git",["-C",otherRepo,"apply","--check","-p2",binaryPatch]);
  assert.equal((await request({agent:"codex",intent:"review"})).status,"failed");
  assert.equal((await request({agent:"codex",intent:"review",base})).status,"failed");
  assert.equal((await request({agent:"codex",intent:"review",base,model:"changed-model"})).status,"failed");
  for(const flags of [{cancelled:true},{deadline:new Date(0)}]) {
    const cancelled=await finish(await enqueue({agent:"codex",intent:"review",base,model:"fixture"},flags));
    assert.equal(cancelled.status,"cancelled");
    assert.equal(cancelled.result.provider,undefined);
  }
  const fallback=await request({agent:"codex",intent:"review",base,model:"unavailable",fallbackAgent:"claude",fallbackModel:"fixture"});
  assert.equal(fallback.result.provider,"claude");
  const failed=await request({agent:"codex",intent:"review",base,model:"fixture",fallbackAgent:"claude",fallbackModel:"fixture",prompt:"fixture failure"});
  assert.equal(failed.status,"failed");
  assert.equal(failed.result.provider,"codex");
  assert.equal(failed.result.usage.inputTokens,3);
  assert.equal(failed.result.usage.totalTokens,null);
  const holding=await enqueue({agent:"codex",intent:"review",base,model:"fixture",prompt:"fixture hold",fallbackAgent:"claude",fallbackModel:"fixture"});
  for(let i=0;i<30;i++){
    if ((await readFile(join(holding,"events.ndjson"),"utf8").catch(()=> "")).includes('"stage":"tool"')) break;
    await delay(500);
  }
  const holdingEvents = await readFile(join(holding,"events.ndjson"),"utf8");
  assert.match(holdingEvents,/"phase":"Running Codex"/);
  assert.match(holdingEvents,/"stage":"tool"/);
  assert.doesNotMatch(holdingEvents,/fixtureWaiting|fixture hold/);
  const same=await enqueue({agent:"claude",intent:"review",base,model:"fixture"});
  const independent=await request({repository:"test/other",agent:"claude",intent:"review",base,model:"fixture"});
  assert.equal(independent.status,"observed");
  await assert.rejects(readFile(join(same,"started"),"utf8"),{code:"ENOENT"});
  await writeFile(join(holding,"cancel"),"");
  const stopped=await finish(holding);
  assert.equal(stopped.status,"cancelled");
  assert.equal(stopped.result.provider,"codex");
  assert.equal((await finish(same)).status,"observed");
  console.log("Verified pinning, sealed pre-start fallback, usage, cancellation, patch integrity and repository concurrency");
}finally{
  if(runner){runner.kill("SIGTERM");await runnerExit;}
  try{command("docker",["image","rm",image]);}catch{}
  await rm(dir,{recursive:true,force:true});
}
