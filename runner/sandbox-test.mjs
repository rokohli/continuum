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
  await writeFile(join(dir,"mock.mjs"),`
    import {readFile,writeFile} from "node:fs/promises";
    import assert from "node:assert/strict";
    const p=JSON.parse(await readFile("/dev/stdin","utf8")).action;
    assert.equal(process.env.OPENAI_API_KEY,undefined);
    assert.equal(process.env.ANTHROPIC_API_KEY,undefined);
    if(p.intent==="coding") await writeFile("/work/sample.txt","after\\n");
    else await assert.rejects(writeFile("/work/sample.txt","should fail"));
    console.log(JSON.stringify({stage:"result",data:{summary:p.agent+" synthetic report",commands:[{command:"offline check",exitCode:0}]}}));
  `);
  await writeFile(join(dir,"Dockerfile"),'FROM continuum-coding:local\nCOPY mock.mjs /opt/continuum/mock.mjs\nCMD ["node","/opt/continuum/mock.mjs"]\n');
  command("docker",["build","-q","-t",image,dir]);
  runner=spawn(process.execPath,[new URL("host.mjs",import.meta.url).pathname],{
    stdio:"inherit",env:{...process.env,CODING_SPOOL:spool,CODING_LOCAL_REPOS:JSON.stringify({"test/project":repo}),CODING_IMAGE:image,
    CONTINUUM_CODEX_MODEL:"fixture",CONTINUUM_CLAUDE_MODEL:"fixture",OPENAI_API_KEY:"fixture",ANTHROPIC_API_KEY:"fixture"},
  });
  runnerExit=new Promise(resolve=>runner.once("close",resolve));
  for(const [agent,intent] of [["codex","coding"],["claude","review"]]){
    const id=randomUUID(),run=join(spool,id);
    await mkdir(run,{recursive:true});
    await writeFile(join(run,"request.json"),JSON.stringify({id,deadline:new Date(Date.now()+60_000),action:{agent,intent,repository:"test/project",prompt:"Synthetic task"}}));
    let outcome;
    for(let n=0;n<45;n++){
      try{outcome=JSON.parse(await readFile(join(run,"result.json"),"utf8"));break;}catch(e){if(e.code!=="ENOENT")throw e;}
      await delay(1000);
    }
    assert.equal(outcome?.status,"observed",JSON.stringify(outcome));
    assert.equal(outcome.result.summary,agent+" synthetic report");
    if(intent==="coding")assert.match(outcome.result.diff,/\+after/);
    else assert.equal(outcome.result.diff,"");
    assert.equal(await readFile(join(repo,"sample.txt"),"utf8"),"before\n");
  }
  console.log("Both isolated runner modes passed with synthetic provider output");
}finally{
  if(runner){runner.kill("SIGTERM");await runnerExit;}
  try{command("docker",["image","rm",image]);}catch{}
  await rm(dir,{recursive:true,force:true});
}
