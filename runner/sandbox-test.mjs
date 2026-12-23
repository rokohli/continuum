// Local smoke test with synthetic provider output. No model API is called.
import assert from "node:assert/strict";
import { spawn, execFileSync } from "node:child_process";
import { createHash, randomUUID } from "node:crypto";
import { mkdtemp, mkdir, readFile, writeFile, rm, symlink } from "node:fs/promises";
import { join } from "node:path";
import { tmpdir } from "node:os";
import { setTimeout as delay } from "node:timers/promises";

const dir = await mkdtemp(join(tmpdir(),"continuum-sandbox-test-"));
const repo = join(dir,"repo");
const otherRepo = join(dir,"other");
const ignoredRepo = join(dir,"ignored");
const symlinkRepo = join(dir,"symlink");
const spool = join(dir,"spool");
const image = "continuum-coding:smoke-" + process.pid;
const command = (name,args,options={})=>execFileSync(name,args,{stdio:["ignore","pipe","pipe"],...options}).toString();
let runner;
let runnerExit;
try{
  await mkdir(repo);
  command("git",["init","-q",repo]);
  await writeFile(join(repo,"sample.txt"),"before\n");
  await writeFile(join(repo,".gitignore"),"generated.txt\ndeps/\n");
  command("git",["-C",repo,"add","sample.txt",".gitignore"]);
  command("git",["-C",repo,"-c","user.email=synthetic@example.test","-c","user.name=Fixture","commit","-qm","initial"]);
  const base=command("git",["-C",repo,"rev-parse","HEAD"]).trim();
  command("git",["clone","-q",repo,otherRepo]);
  command("git",["clone","-q",repo,ignoredRepo]);
  command("git",["clone","-q",repo,symlinkRepo]);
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
    else if (p.prompt === "oversized multibyte file") await writeFile("/work/cjk.txt","中".repeat(180000)+"\\n");
    else if (p.prompt === "verification overflow") await writeFile("/work/oversized.txt","x".repeat(660000)+"\\n");
    else if (p.prompt === "oversized encoded receipt") await writeFile("/work/escaped.txt",String.fromCharCode(1).repeat(177000)+"\\n");
    else if (p.prompt === "binary file") await writeFile("/work/image.bin",Buffer.from([0,1,2,3]));
    else if (p.prompt === "ignored and unicode") {
      await writeFile("/work/generated.txt","ignored output\\n");
      await writeFile("/work/café.txt","espresso\\n");
    }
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
    stdio:"inherit",env:{...process.env,CODING_RUNNER_MODE:"docker",CODING_SPOOL:spool,CODING_LOCAL_REPOS:JSON.stringify({"test/project":repo,"test/other":otherRepo,"test/ignored":ignoredRepo,"test/symlink":symlinkRepo}),CODING_IMAGE:image,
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
    if(intent==="coding"){
      assert.match(outcome.result.diff,/\+after/);
      assert.equal(outcome.result.artifact?.status,"ready");
      assert.equal(outcome.result.artifact?.bytes,Buffer.byteLength(outcome.result.diff,"utf8"));
      assert.equal(outcome.result.artifact?.digest,createHash("sha256").update(outcome.result.diff,"utf8").digest("hex"));
      assert.deepEqual(outcome.result.artifact?.files,["sample.txt"]);
    } else {
      assert.equal(outcome.result.diff,"");
      assert.equal(outcome.result.artifact?.status,"none");
    }
    assert.equal(await readFile(join(repo,"sample.txt"),"utf8"),"newer HEAD\n");
  }
  for (const prompt of ["oversized file","oversized multibyte file","verification overflow","oversized encoded receipt"]) {
    const outcome=await request({agent:"codex",intent:"coding",base,model:"fixture",prompt});
    assert.equal(outcome.status,"observed",JSON.stringify(outcome));
    assert.equal(outcome.result.diff,undefined);
    assert.match(outcome.result.patchUnavailable,/complete patch exceeds/);
    assert.equal(outcome.result.artifact?.status,"omitted");
    assert.equal(outcome.result.artifact?.digest,undefined);
    assert.ok(Buffer.byteLength(JSON.stringify(outcome))<=1<<20);
  }
  const binary=await request({agent:"codex",intent:"coding",base,model:"fixture",prompt:"binary file"});
  assert.equal(binary.status,"observed",JSON.stringify(binary));
  assert.match(binary.result.diff,/GIT binary patch/);
  assert.equal(binary.result.artifact?.status,"ready");
  assert.deepEqual(binary.result.artifact?.files,["image.bin"]);
  const binaryPatch=join(dir,"verified.patch");
  await writeFile(binaryPatch,binary.result.diff);
  command("git",["-C",otherRepo,"apply","--check","-p2",binaryPatch]);

  // Verified artifact handoff & patch integration checks.
  const enqueueRaw = async body => {
    const id=randomUUID(),run=join(spool,id);
    await mkdir(run,{recursive:true});
    await writeFile(join(run,"request.json"),JSON.stringify({id,deadline:new Date(Date.now()+60_000),...body}));
    return finish(run);
  };
  const codingOutcome = await request({agent:"codex",intent:"coding",base,model:"fixture"});
  const tamperedDownstream = await enqueueRaw({
    action:{repository:"test/project",prompt:"Consume upstream",agent:"codex",intent:"review",base,model:"fixture"},
    artifact:{sourceRunId:codingOutcome.result.artifact.runId,digest:"0".repeat(64),bytes:codingOutcome.result.artifact.bytes,patch:codingOutcome.result.diff},
  });
  assert.equal(tamperedDownstream.status,"failed");
  assert.match(tamperedDownstream.result.error,/digest or size validation/);
  const verifiedDownstream = await enqueueRaw({
    action:{repository:"test/project",prompt:"Consume upstream",agent:"codex",intent:"review",base,model:"fixture"},
    artifact:{sourceRunId:codingOutcome.result.artifact.runId,digest:codingOutcome.result.artifact.digest,bytes:codingOutcome.result.artifact.bytes,patch:codingOutcome.result.diff},
  });
  assert.equal(verifiedDownstream.status,"observed",JSON.stringify(verifiedDownstream));
  assert.equal(verifiedDownstream.result.diff,"");
  // Tampered apply digest refused without modifying checkout.
  const tamperedApply = await enqueueRaw({
    kind:"apply",
    action:{repository:"test/other",base,sourceRunId:codingOutcome.result.artifact.runId,artifactDigest:"0".repeat(64),artifactBytes:codingOutcome.result.artifact.bytes,artifactFiles:["sample.txt"]},
    patch:codingOutcome.result.diff,
  });
  assert.equal(tamperedApply.status,"failed");
  // Drifted base commit on test/project refuses apply without modifying checkout.
  const driftedApply = await enqueueRaw({
    kind:"apply",
    action:{repository:"test/project",base,sourceRunId:codingOutcome.result.artifact.runId,artifactDigest:codingOutcome.result.artifact.digest,artifactBytes:codingOutcome.result.artifact.bytes,artifactFiles:["sample.txt"]},
    patch:codingOutcome.result.diff,
  });
  assert.equal(driftedApply.status,"failed");
  assert.match(driftedApply.result.error,/HEAD drifted/);
  // Apply coding patch to matching clean otherRepo with upstream tests preserved, then check conflict blocks second apply.
  const applied = await enqueueRaw({
    kind:"apply",
    action:{repository:"test/other",base,sourceRunId:codingOutcome.result.artifact.runId,artifactDigest:codingOutcome.result.artifact.digest,artifactBytes:codingOutcome.result.artifact.bytes,artifactFiles:["sample.txt"]},
    patch:codingOutcome.result.diff,
    tests:["offline check (exit 0)"],
  });
  assert.equal(applied.status,"verified",JSON.stringify(applied));
  assert.equal(applied.result.diffVerified,true);
  assert.deepEqual(applied.result.tests,["offline check (exit 0)"]);
  assert.equal(applied.result.testsRerun,false);
  assert.match(applied.result.verification,/not rerun/);
  assert.equal(await readFile(join(otherRepo,"sample.txt"),"utf8"),"after\n");
  const conflictApply = await enqueueRaw({
    kind:"apply",
    action:{repository:"test/other",base,sourceRunId:binary.result.artifact.runId,artifactDigest:binary.result.artifact.digest,artifactBytes:binary.result.artifact.bytes,artifactFiles:["image.bin"]},
    patch:binary.result.diff,
  });
  assert.equal(conflictApply.status,"failed");
  assert.match(conflictApply.result.error,/uncommitted changes/);
  // Apply patch adding an ignored file (.gitignore) and a non-ASCII quoted path (café.txt),
  // even when an unrelated ignored directory contains an external symlink.
  const externalTarget = join(dir, "outside-dep");
  await mkdir(externalTarget);
  await mkdir(join(ignoredRepo, "deps"));
  await symlink(externalTarget, join(ignoredRepo, "deps/external"));
  const ignoredAndUnicode = await request({agent:"codex",intent:"coding",base,model:"fixture",prompt:"ignored and unicode"});
  assert.equal(ignoredAndUnicode.status,"observed",JSON.stringify(ignoredAndUnicode));
  assert.deepEqual([...ignoredAndUnicode.result.artifact.files].sort(),["café.txt","generated.txt"]);
  const appliedIgnored = await enqueueRaw({
    kind:"apply",
    action:{repository:"test/ignored",base,sourceRunId:ignoredAndUnicode.result.artifact.runId,artifactDigest:ignoredAndUnicode.result.artifact.digest,artifactBytes:ignoredAndUnicode.result.artifact.bytes,artifactFiles:ignoredAndUnicode.result.artifact.files},
    patch:ignoredAndUnicode.result.diff,
  });
  assert.equal(appliedIgnored.status,"verified",JSON.stringify(appliedIgnored));
  assert.equal(await readFile(join(ignoredRepo,"generated.txt"),"utf8"),"ignored output\n");
  assert.equal(await readFile(join(ignoredRepo,"café.txt"),"utf8"),"espresso\n");
  // An escaping symlink introduced on an approved path itself is still rejected and rolled back.
  const escapingPatch = [
    "diff --git a/workspace/evil-link b/workspace/evil-link",
    "new file mode 120000",
    "index 0000000..1111111",
    "--- /dev/null",
    "+++ b/workspace/evil-link",
    "@@ -0,0 +1 @@",
    "+../outside-dep",
    "\\ No newline at end of file",
    "",
  ].join("\n");
  const escapingApply = await enqueueRaw({
    kind:"apply",
    action:{
      repository:"test/symlink",base,sourceRunId:ignoredAndUnicode.result.artifact.runId,
      artifactDigest:createHash("sha256").update(escapingPatch,"utf8").digest("hex"),
      artifactBytes:Buffer.byteLength(escapingPatch,"utf8"),artifactFiles:["evil-link"],
    },
    patch:escapingPatch,
  });
  assert.equal(escapingApply.status,"failed");
  assert.match(escapingApply.result.error,/External symlinks are not allowed/);
  assert.equal(command("git",["-C",symlinkRepo,"status","--porcelain"]).trim(),"");
  // Removing an ignore rule in .gitignore succeeds even when pre-existing ignored files exist on disk.
  await mkdir(join(symlinkRepo,"deps"));
  await writeFile(join(symlinkRepo,"deps/data"),"pre-existing ignored\n");
  const unignorePatch = [
    "diff --git a/baseline/.gitignore b/workspace/.gitignore",
    "--- a/baseline/.gitignore",
    "+++ b/workspace/.gitignore",
    "@@ -1,2 +1 @@",
    " generated.txt",
    "-deps/",
    "",
  ].join("\n");
  const unignoreApply = await enqueueRaw({
    kind:"apply",
    action:{
      repository:"test/symlink",base,sourceRunId:ignoredAndUnicode.result.artifact.runId,
      artifactDigest:createHash("sha256").update(unignorePatch,"utf8").digest("hex"),
      artifactBytes:Buffer.byteLength(unignorePatch,"utf8"),artifactFiles:[".gitignore"],
    },
    patch:unignorePatch,
  });
  assert.equal(unignoreApply.status,"verified",JSON.stringify(unignoreApply));
  assert.equal(await readFile(join(symlinkRepo,".gitignore"),"utf8"),"generated.txt\n");
  assert.equal(await readFile(join(symlinkRepo,"deps/data"),"utf8"),"pre-existing ignored\n");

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
