"use client";

import { useState, type FormEvent, type ReactNode } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import type { BriefingPlan } from "./proactive";
import { Button, Input, Textarea } from "../components/ui";
import { actionStatus, api, date, pretty, safeLink, tools, type Action, type Run, type Source, type Task, type TaskDetail } from "./api";

const workflowTools = ["file.create", "file.edit", "file.replace", "file.rename", "file.move", "file.mkdir", "calendar.create", "email.draft", "github.issue"];
const fileLabels: Record<string,string> = {
  "file.create":"Create document", "file.edit":"Edit document", "file.replace":"Replace document",
  "file.rename":"Rename document", "file.move":"Move document", "file.mkdir":"Create directory",
  "file.restore":"Restore document",
};
const label = (tool:string) => fileLabels[tool] ?? tools[tool] ?? tool;
const message = (error:unknown) => error instanceof Error ? error.message : "The request failed";
type Step = Run & {workflow_step:number; workflow_retries:number; started_at?:string; finished_at?:string};
type Workflow = {
  id:string; goal:string; version:number; state:string; created_at:string; expires_at:string;
  task?:string; source?:string; unavailable?:boolean; plan_hash:string; steps:Step[];
  evidence:{taskTitle?:string;sourceTitle?:string;sourceURL?:string;project?:string;reason?:string;outcome?:string};
};
type Focus = Pick<Task,"id"|"title"|"status"|"due_at"> & {
  score:number; priority_points:number; due_points:number; project_points:number; recency_points:number; blocker_points:number; has_dependencies:boolean;
};
type InputStep = {key:number; tool:string; initial?:Action};

const payloadLabels:Record<string,string> = {to:"Recipient",start:"Starts",end:"Ends",timezone:"Time zone",repository:"Repository"};
const technicalFields = ["thread","replyTo","number"];
function Field({title,children}:{title:string;children:ReactNode}) {
  return <label className="field"><span>{title}</span>{children}</label>;
}

export function FileWritePermissions({current}:{current?:Record<string,boolean>}) {
  const client=useQueryClient();
  const [busy,setBusy]=useState(false), [notice,setNotice]=useState(""), [error,setError]=useState("");
  async function save(e:FormEvent<HTMLFormElement>) {
    e.preventDefault();
    const form=new FormData(e.currentTarget);
    const lines=(name:string)=>String(form.get(name)??"").split("\n").map(value=>value.trim()).filter(Boolean);
    const writable=lines("write");
    const destructive=lines("destructive");
    if(destructive.some(folder=>!writable.includes(folder))) {
      setError("Add each destructive folder to the writable list too.");
      return;
    }
    setBusy(true);setNotice("");setError("");
    try {
      await api("connections/files/permissions","PUT",{folders:Object.fromEntries(writable.map(folder=>[folder,destructive.includes(folder)]))});
      await client.invalidateQueries({queryKey:["connections"]});
      setNotice(writable.length?"Write permissions updated. Review a new proposal before making changes.":"Write permissions revoked.");
    } catch(e) { setError(message(e)); } finally { setBusy(false); }
  }
  return <details><summary>File write permissions</summary><form className="stack" onSubmit={save}>
    <p>Enable the optional write mount in Compose first. Enter one relative folder per line. Leave both lists empty to revoke all writes.</p>
    <Field title="Writable folders"><Textarea name="write" rows={3} defaultValue={Object.keys(current??{}).join("\n")}/></Field>
    <Field title="Folders allowing edit, replace, rename, and move"><Textarea name="destructive" rows={3} defaultValue={Object.keys(current??{}).filter(folder=>current?.[folder]).join("\n")}/></Field>
    {error&&<p role="alert" className="form-error">{error}</p>}
    {notice&&<p role="status">{notice}</p>}
    <Button type="submit" disabled={busy} variant="outline">Save write permissions</Button>
  </form></details>;
}

export function PersonalActions({initialTask="",initialWorkflow="",briefingPlan,openTask,openConnections}:{initialTask?:string;initialWorkflow?:string;briefingPlan?:BriefingPlan;openTask:(id:string)=>void;openConnections:()=>void}) {
  const client=useQueryClient();
  const [task,setTask]=useState(briefingPlan?.task??initialTask), [source,setSource]=useState(briefingPlan?.source??"");
  const [goal,setGoal]=useState(briefingPlan?.goal??""), [steps,setSteps]=useState<InputStep[]>(briefingPlan?.tool?[{key:1,tool:briefingPlan.tool,initial:briefingPlan.payload}]:[]), [nextKey,setNextKey]=useState(briefingPlan?.tool?2:1);
  const [suggestion,setSuggestion]=useState(briefingPlan?.suggestion??"");
  const [replacing,setReplacing]=useState("");
  const [id,setID]=useState(initialWorkflow), [busy,setBusy]=useState(false), [error,setError]=useState("");
  const [sourceQuery,setSourceQuery]=useState(""), [matches,setMatches]=useState<Source[]>([]);
  const [path,setPath]=useState(""), [document,setDocument]=useState<{body:string;path:string}>();
  const details=useQuery({queryKey:["workflow",id],queryFn:()=>api<Workflow>("workflows/"+id),enabled:!!id,refetchInterval:3000});
  const focus=useQuery({queryKey:["workflow-focus"],queryFn:()=>api<Focus[]>("workflows/focus"),enabled:!id});
  const taskDetail=useQuery({queryKey:["task",task],queryFn:()=>api<TaskDetail>("tasks/"+task),enabled:!!task});
  const review=details.data;
  function selectTask(value:string) { setTask(value);setSource("");setMatches([]);setError(""); }
  function addStep() { setSteps([...steps,{key:nextKey,tool:"file.create"}]);setNextKey(nextKey+1); }
  async function request<T>(apiPath:string,method="GET",body?:unknown) {
    setBusy(true);setError("");
    try { return await api<T>(apiPath,method,body); }
    catch(e) { setError(message(e)); }
    finally { setBusy(false); }
  }
  async function plan(e:FormEvent<HTMLFormElement>) {
    e.preventDefault();
    const form=new FormData(e.currentTarget);
    const inputs=steps.map(step=>{
      const get=(field:string)=>String(form.get(step.key+"-"+field)??"");
      const payload:Action={};
      if(step.tool.startsWith("file.")) {
        payload.file={path:get("path"),destination:get("destination")||undefined};
        if(["file.create","file.edit","file.replace"].includes(step.tool))payload.body=get("body");
      } else if(step.tool==="calendar.create") {
        Object.assign(payload,{title:get("title"),calendar:get("calendar"),timezone:get("timezone"),start:get("start"),end:get("end"),body:get("body"),
          attendees:get("attendees").split(",").map(addr=>addr.trim()).filter(Boolean)});
      } else if(step.tool==="email.draft") {
        Object.assign(payload,{to:get("to"),subject:get("title"),body:get("body")});
      } else {
        Object.assign(payload,{title:get("title"),repository:get("repository"),body:get("body")});
      }
      return {tool:step.tool,payload};
    });
    const created=await request<{id:string}>("workflows","POST",{goal,task,source,suggestion,replaces:replacing,steps:inputs});
    if(created) { setReplacing("");setSuggestion("");setID(created.id);await client.invalidateQueries(); }
  }
  function revise() {
    if(!review)return;
    selectTask(review.task??"");setSource(review.source??"");setGoal(review.goal);setReplacing(review.id);
    setSteps(review.steps.map((step,index)=>({key:nextKey+index,tool:step.tool,initial:step.payload})));
    setNextKey(nextKey+review.steps.length);setID("");
  }
  async function decide(decision:string) {
    if(!review)return;
    const changed=await request<boolean>("workflows/"+review.id+"/"+decision,"POST",{hash:review.plan_hash,version:review.version});
    if(changed)await client.invalidateQueries();
  }
  async function restore(step:Step) {
    const created=await request<{id:string}>("workflows","POST",{restore:step.id});
    if(created) { setID(created.id);await client.invalidateQueries(); }
  }
  return <section className="stack">
    {id&&details.isPending&&<p role="status">Loading workflow…</p>}
    {error&&<p role="alert" className="form-error">{error}</p>}
    {/^(?:Connect |Authorize |Select the (?:calendar|repository))/.test(error)&&<Button variant="outline" onClick={openConnections}>Open Connections</Button>}
    {review&&<article className="stack workflow-review" aria-label="Workflow review">
      <div className="inline"><h3>{review.goal}</h3><span className={"pill state-"+review.state}>{review.unavailable?"Unavailable":actionStatus(review.state)}</span></div>
      {review.unavailable&&<p role="status">The source or task changed, or monitoring is paused. Check the evidence before preparing a new plan.</p>}
      {review.state==="awaiting_approval"&&!review.unavailable&&<p>Review each step before approving the whole plan. Plan {review.version} · Approval expires {date(review.expires_at,true)}. Steps run in order as each prerequisite is verified.</p>}
      {(review.evidence.taskTitle||review.evidence.sourceTitle||review.evidence.reason)&&<details><summary>Supporting evidence</summary><div className="stack">
      {review.evidence.reason&&<p>{review.evidence.reason}</p>}
      {review.evidence.taskTitle&&<p><Button variant="ghost" onClick={()=>openTask(review.task!)}>{review.evidence.taskTitle}</Button></p>}
      {review.evidence.sourceTitle&&<p>Evidence · {safeLink(review.evidence.sourceURL)?
        <a href={safeLink(review.evidence.sourceURL)}>{review.evidence.sourceTitle}</a>:review.evidence.sourceTitle}
        {review.source&&<> · <a href={"/?view=memory&source="+review.source}>Inspect indexed source</a></>}</p>}
      {review.evidence.project&&<p>Project · {review.evidence.project}</p>}
      </div></details>}
      <ol className="stack">{review.steps.map(step=><li key={step.id}>
        <details open={review.state==="awaiting_approval" || ["failed","uncertain"].includes(step.state) || undefined}><summary>
          {step.workflow_step}. {label(step.tool)} {review.state!=="awaiting_approval"&&" · "+pretty(step.state)}{step.workflow_step>1&&" · After step "+(step.workflow_step-1)}
        </summary><div className="stack">
          {step.account&&<p className="muted">Account · {step.account}</p>}
          {step.payload.file&&<><p className="preline">{step.payload.file.displayPath}{step.payload.file.displayDestination&&" → "+step.payload.file.displayDestination}</p>
            <p>{step.payload.file.consequence}</p>
            <pre className="preline">{step.payload.file.diff}</pre>
            <details><summary>Reviewed file contents and paths</summary>
              <dl className="payload">{Object.entries(step.payload.file).filter(([key])=>!["grant","diff","consequence","parent","destinationParent"].includes(key)).map(([key,value])=>
                <div key={key}><dt>{pretty(key)}</dt><dd className="preline">{String(value)}</dd></div>)}</dl></details>
          </>}
          {step.tool==="calendar.create"&&!!step.payload.attendees?.length&&<p>Google Calendar will notify the listed attendees.</p>}
          {step.tool==="email.draft"&&<p>Gmail will save this message as a draft.</p>}
          <dl className="payload">{Object.entries(step.payload).filter(([key])=>key!=="file"&&!technicalFields.includes(key)).map(([key,value])=><div key={key}>
            <dt>{payloadLabels[key]??pretty(key)}</dt><dd className="preline">{Array.isArray(value)?value.join(", "):String(value)}</dd></div>)}
            {step.tool==="calendar.create"&&!step.payload.attendees?.length&&<div><dt>Attendees</dt><dd>None</dd></div>}
          </dl>
          {Object.entries(step.payload).some(([key])=>technicalFields.includes(key))&&<details><summary>Provider references</summary>
            <dl className="payload">{Object.entries(step.payload).filter(([key])=>technicalFields.includes(key)).map(([key,value])=><div key={key}><dt>{pretty(key)}</dt><dd>{String(value)}</dd></div>)}</dl>
          </details>}
          {step.started_at&&<p>Started {date(step.started_at,true)}{step.finished_at&&" · Updated "+date(step.finished_at,true)}</p>}
          {!!step.outcome&&Object.keys(step.outcome).length>0&&<dl className="payload">{Object.entries(step.outcome).map(([key,value])=><div key={key}>
            <dt>{pretty(key)}</dt><dd>{key==="url"&&safeLink(String(value))?<a href={safeLink(String(value))}>Open provider receipt</a>:String(value)}</dd></div>)}</dl>}
          {(step.provider_ref||step.outcome)&&<details><summary>Receipt details</summary>
            {step.provider_ref&&<p>Receipt ID · {step.provider_ref}</p>}
            {step.outcome&&<pre className="preline">{JSON.stringify(step.outcome,null,2)}</pre>}
          </details>}
          {!!step.events?.length&&<details><summary>Step activity</summary><ul className="history">{step.events.map(event=><li key={event.id}><span>{pretty(event.stage)}</span><small>{date(event.created_at,true)}</small></li>)}</ul></details>}
          {step.state==="verified"&&["file.edit","file.replace","file.restore"].includes(step.tool)&&<Button variant="outline" disabled={busy} onClick={()=>restore(step)}>Review restore</Button>}
        </div></details>
      </li>)}</ol>
      <div className="inline workflow-decisions">
        {review.state==="awaiting_approval"&&<>{!review.unavailable&&<Button disabled={busy} onClick={()=>decide("approve")}>Approve exact workflow</Button>}
          <Button variant="outline" disabled={busy} onClick={()=>decide("reject")}>Reject workflow</Button>
          {review.steps.every(step=>step.tool!=="file.restore")&&<Button variant="outline" disabled={busy} onClick={revise}>Revise plan</Button>}</>}
        {["failed","partially_completed"].includes(review.state)&&review.steps.some(step=>step.state==="failed"&&!step.tool.startsWith("file.")&&step.workflow_retries<2&&step.outcome?.retryable!==false)&&
          <Button variant="outline" disabled={busy} onClick={()=>decide("retry")}>Retry failed step</Button>}
        {review.state==="waiting"&&review.steps.some(step=>step.state==="uncertain"&&step.workflow_retries<2)&&
          <Button variant="outline" disabled={busy} onClick={()=>decide("reconcile")}>Check uncertain outcome</Button>}
        {["running","waiting","failed","partially_completed"].includes(review.state)&&<Button variant="outline" disabled={busy} onClick={()=>decide("cancel")}>Cancel remaining steps</Button>}
      </div>
      {review.state==="running"&&<p className="muted">A step in progress may finish after cancellation. Its receipt will remain here.</p>}
    </article>}
    {details.error&&<p role="alert" className="form-error">{message(details.error)}</p>}
    {!id&&<form className="stack" onSubmit={plan}>
      {suggestion&&source&&<p><a href={"/?view=memory&source="+source}>Inspect source attached from the daily briefing</a></p>}
      {replacing&&<p role="status">Preparing a new version will supersede the unapproved plan.</p>}
      {task&&<div className="inline"><span>Open Loop · {taskDetail.data?.title??"Loading task…"}</span><Button type="button" variant="ghost" onClick={()=>selectTask("")}>Clear task</Button></div>}
      <Field title="Goal"><Textarea value={goal} onChange={e=>setGoal(e.target.value)} required={!task} maxLength={3000} placeholder="Create a project brief and schedule a review."/></Field>
      {taskDetail.data?.evidence.length? <Field title="Task evidence"><select value={source} onChange={e=>setSource(e.target.value)}>
        <option value="">Use most relevant evidence</option>{taskDetail.data.evidence.map(item=><option value={item.id} key={item.id}>{item.title}</option>)}
      </select></Field>:null}
      {!task&&<details><summary>Attach source evidence</summary><div className="stack">
        <Field title="Search indexed evidence"><Input value={sourceQuery} onChange={e=>setSourceQuery(e.target.value)} maxLength={1000}/></Field>
        <Button type="button" variant="outline" disabled={busy||!sourceQuery.trim()} onClick={async()=>{
          const result=await request<{results:Source[]}>("memory/search","POST",{question:sourceQuery,cloudConsent:false});
          if(result) {setMatches(result.results);setSource("");}
        }}>Find evidence</Button>
        {!!matches.length&&<Field title="Evidence to use"><select value={source} onChange={e=>setSource(e.target.value)}>
          <option value="">Choose a source</option>{matches.map(item=><option key={item.id} value={item.id}>{item.title}</option>)}
        </select></Field>}
      </div></details>}
      {steps.map((step,index)=><fieldset key={step.key} className="stack">
        <legend>Step {index+1}{index>0&&" · After step "+index}</legend>
        <div className="inline"><Field title="Action"><select value={step.tool} onChange={e=>setSteps(steps.map(item=>item.key===step.key?{...item,tool:e.target.value,initial:undefined}:item))}>
          {workflowTools.map(tool=><option value={tool} key={tool}>{label(tool)}</option>)}
        </select></Field><Button type="button" variant="ghost" onClick={()=>setSteps(steps.filter(item=>item.key!==step.key))}>Remove step {index+1}</Button></div>
        <StepFields key={step.tool} id={step.key} tool={step.tool} initial={step.initial}/>
      </fieldset>)}
      <div className="inline"><Button type="button" variant="outline" disabled={steps.length>=6} onClick={addStep}>Add explicit step</Button>
        <Button type="submit" disabled={busy}>{busy?"Working…":"Prepare workflow"}</Button></div>
      {!steps.length&&!task&&<p className="muted">Local Ollama can propose steps from a goal. Explicit steps also work with inference off.</p>}
    </form>}
    <details><summary>Read a local document</summary><form className="stack" onSubmit={async e=>{
      e.preventDefault();setDocument(undefined);
      const result=await request<{path:string;body:string}>("connections/files/document?path="+encodeURIComponent(path));
      if(result)setDocument(result);
    }}>
      <Field title="Document path"><Input value={path} onChange={e=>setPath(e.target.value)} required placeholder="project/brief.md"/></Field>
      <Button variant="outline" type="submit" disabled={busy}>Read document</Button>
      {document&&<div><h3>{document.path}</h3><pre className="preline">{document.body}</pre></div>}
    </form></details>
    {!id&&!!focus.data?.length&&<details><summary>Open Loops to focus on</summary><ul className="history">{focus.data.map(item=><li key={item.id}>
      <span><button type="button" className="focus-task" onClick={()=>openTask(item.id)}>{item.title}</button>
        <small>{pretty(item.status)}{item.due_at&&" · Due "+date(item.due_at)}</small>
        <small>Score {item.score} · Priority {item.priority_points} · Due date {item.due_points} · Project {item.project_points} · Recency {item.recency_points} · Blockers or waiting {item.blocker_points}</small></span>
      <Button variant="outline" disabled={item.has_dependencies||item.status==="blocked"} onClick={()=>selectTask(item.id)}>Use task</Button>
    </li>)}</ul></details>}
    {(focus.error||taskDetail.error)&&<p role="alert" className="form-error">{message(focus.error||taskDetail.error)}</p>}
  </section>;
}

function StepFields({id,tool,initial}:{id:number;tool:string;initial?:Action}) {
  const values:Record<string,string|undefined>={...initial, file:undefined, minutes:undefined,
    path:initial?.file?.path,destination:initial?.file?.destination,attendees:initial?.attendees?.join(", "),
    title:tool==="email.draft"?initial?.subject:initial?.title};
  const input=(title:string,name:string,placeholder?:string,required=false)=><Field title={title}><Input name={id+"-"+name} defaultValue={values[name]} placeholder={placeholder} required={required}/></Field>;
  const area=(title:string)=><Field title={title}><Textarea name={id+"-body"} defaultValue={initial?.body} rows={5} maxLength={16000}/></Field>;
  if(tool.startsWith("file."))return <>
    {input(tool==="file.mkdir"?"Directory path":"File path","path","project/brief.md",true)}
    {["file.rename","file.move"].includes(tool)?input("Destination path","destination","project/review.md",true):tool!=="file.mkdir"&&area("Proposed contents")}
  </>;
  if(tool==="calendar.create")return <>
    {input("Event title","title")}{input("Calendar ID","calendar","Selected calendar")}
    <div className="form-grid">{input("Start with UTC offset","start","2026-12-01T14:00:00-08:00")}{input("End with UTC offset","end","2026-12-01T14:30:00-08:00")}
      {input("Time zone","timezone","America/Los_Angeles")}{input("Attendee emails","attendees","Optional, comma-separated")}</div>{area("Event description")}
  </>;
  return <>{tool==="email.draft"?input("Recipient","to","name@example.com"):input("Repository","repository","owner/repository")}
    {input(tool==="email.draft"?"Subject":"Issue title","title")}{area(tool==="email.draft"?"Draft message":"Issue description")}</>;
}
