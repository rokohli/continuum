"use client";

import { useEffect, useState, type FormEvent, type ReactNode } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { ActionReview, actionLabel as label } from "./action-review";
import type { BriefingPlan } from "./proactive";
import { Choices, Disclosure } from "../components/choices";
import { Button, Input, Textarea } from "../components/ui";
import { actionStatus, api, date, pretty, runState, safeLink, type Action, type Run, type Source, type Task, type TaskDetail } from "./api";
import { invalidateWorkflows } from "./query-keys";

const workflowTools = ["file.create", "file.edit", "file.replace", "file.rename", "file.move", "file.mkdir", "calendar.create", "calendar.update", "calendar.delete", "email.draft", "github.issue", "github.issue.update"];
const message = (error:unknown) => error instanceof Error ? error.message : "The request failed";
type Step = Run & {workflow_step:number; workflow_retries:number; depends_on?:number[]|null; started_at?:string; finished_at?:string; can_check_after_cancel?:boolean};
type Workflow = {
  id:string; goal:string; version:number; state:string; created_at:string; expires_at:string; cancelled_at?:string;
  task?:string; source?:string; replaces?:string; completion?:string; dag?:boolean; unavailable?:boolean; plan_hash:string; steps:Step[];
  evidence:{taskTitle?:string;sourceTitle?:string;sourceURL?:string;sourceID?:string;project?:string;reason?:string;outcome?:string;projectSources?:{id:string;title:string}[]};
};
type Focus = Pick<Task,"id"|"title"|"status"|"due_at"> & {
  score:number; priority_points:number; due_points:number; project_points:number; recency_points:number; blocker_points:number; has_dependencies:boolean;
};
type InputStep = {key:number; tool:string; dependsOn?:number[]; initial?:Action};

function Field({title,children}:{title:string;children:ReactNode}) {
  return <label className="field"><span>{title}</span>{children}</label>;
}

export function PersonalActions({initialTask="",initialWorkflow="",codingOnly=false,briefingPlan,openTask,openConnections,onPrepared,onReviseInChat,onStateChange,chat=false,standalone=false}:{initialTask?:string;initialWorkflow?:string;codingOnly?:boolean;briefingPlan?:BriefingPlan;openTask:(id:string)=>void;openConnections:()=>void;onPrepared?:(id:string)=>void;onReviseInChat?:(goal:string)=>void;onStateChange?:(state:string)=>void;chat?:boolean;standalone?:boolean}) {
  const client=useQueryClient();
  const [task,setTask]=useState(briefingPlan?.task??initialTask), [source,setSource]=useState(briefingPlan?.source??"");
  const [goal,setGoal]=useState(briefingPlan?.goal??""), [steps,setSteps]=useState<InputStep[]>(briefingPlan?.tool?[{key:1,tool:briefingPlan.tool,initial:briefingPlan.payload}]:codingOnly?[{key:1,tool:"coding.run"},{key:2,tool:"coding.run"}]:[]), [nextKey,setNextKey]=useState(briefingPlan?.tool?2:codingOnly?3:1);
  const [suggestion,setSuggestion]=useState(briefingPlan?.suggestion??"");
  const [replacing,setReplacing]=useState("");
  const [codingEditor,setCodingEditor]=useState(codingOnly);
  const [dagMode,setDagMode]=useState(false);
  const [id,setID]=useState(initialWorkflow), [busy,setBusy]=useState(false), [error,setError]=useState("");
  const [sourceQuery,setSourceQuery]=useState(""), [matches,setMatches]=useState<Source[]>([]);
  const [path,setPath]=useState(""), [document,setDocument]=useState<{body:string;path:string}>();
  const details=useQuery({queryKey:["workflow",id],queryFn:()=>api<Workflow>("workflows/"+id),enabled:!!id,refetchInterval:3000});
  const focus=useQuery({queryKey:["workflow-focus"],queryFn:()=>api<Focus[]>("workflows/focus"),enabled:!id&&!codingEditor});
  const taskDetail=useQuery({queryKey:["task",task],queryFn:()=>api<TaskDetail>("tasks/"+task),enabled:!!task});
  const review=details.data;
  useEffect(()=>{if(review?.state)onStateChange?.(review.state);},[review?.state]);
  const previous=useQuery({queryKey:["workflow",review?.replaces],queryFn:()=>api<Workflow>("workflows/"+review?.replaces),enabled:!!review?.replaces});
  const priorPlan=previous.data;
  const codingReview=review?.completion==="coding_reports";
  const changes=review&&priorPlan ? [
    ...(priorPlan.goal!==review.goal?["Updated the goal"]:[]),
    ...(priorPlan.steps.length!==review.steps.length?["Changed the number of steps"]:[]),
    ...review.steps.flatMap((step,i)=>{
      const prior=priorPlan.steps[i];
      return !prior||prior.tool!==step.tool||JSON.stringify(prior.payload)!==JSON.stringify(step.payload)||JSON.stringify(prior.depends_on??null)!==JSON.stringify(step.depends_on??null)
        ? ["Step "+(i+1)+" · "+label(step.tool)] : [];
    }),
  ] : [];
  const canReconcile=(step:Step)=>step.state==="uncertain"&&(step.workflow_retries??0)<2&&(!review?.cancelled_at||Boolean(step.can_check_after_cancel));
  const checkableUncertain=review?.steps.filter(canReconcile)??[];
  const uncertain=checkableUncertain[0];
  const uncheckableUncertain=review?.steps.filter(step=>step.state==="uncertain"&&!canReconcile(step))??[];
  const exhaustedUncertain=uncheckableUncertain.filter(step=>(step.workflow_retries??0)>=2);
  const verifiedCount=review?.steps.filter(step=>step.state===(codingReview?"observed":"verified")).length??0;
  function selectTask(value:string) { setTask(value);setSource("");setMatches([]);setError(""); }
  function addStep() { setSteps([...steps,{key:nextKey,tool:codingEditor?"coding.run":"file.create",dependsOn:codingEditor&&dagMode?[]:undefined}]);setNextKey(nextKey+1); }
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
      } else if(step.tool==="calendar.update") {
        Object.assign(payload,{title:get("title"),calendar:get("calendar"),timezone:get("timezone"),start:get("start"),end:get("end"),eventId:get("eventId"),body:get("body")});
        const attendees=get("attendees").split(",").map(addr=>addr.trim()).filter(Boolean);
        if(attendees.length)payload.attendees=attendees;
      } else if(step.tool==="calendar.delete") {
        Object.assign(payload,{title:get("title"),calendar:get("calendar"),start:get("start"),eventId:get("eventId")});
      } else if(step.tool==="github.issue.update") {
        Object.assign(payload,{repository:get("repository"),number:get("number"),status:get("status")||undefined,title:get("title"),body:get("body")});
      } else if(step.tool==="coding.run") {
        Object.assign(payload,{repository:get("repository"),intent:get("intent"),agent:get("agent"),prompt:get("prompt")});
      } else if(step.tool==="email.draft") {
        Object.assign(payload,{to:get("to"),subject:get("title"),body:get("body")});
      } else {
        Object.assign(payload,{title:get("title"),repository:get("repository"),body:get("body")});
      }
      if (codingEditor && dagMode) {
        const keyToStep = new Map(steps.map((item, idx) => [item.key, idx + 1]));
        const dependsOn = (step.dependsOn ?? [])
          .map(depKey => keyToStep.get(depKey))
          .filter((num): num is number => num !== undefined)
          .sort((a, b) => a - b);
        return {tool:step.tool,payload,dependsOn};
      }
      return {tool:step.tool,payload};
    });
    const created=await request<{id:string}>("workflows","POST",{goal,task,source,suggestion,replaces:replacing,steps:inputs});
    if(created) { setReplacing("");setSuggestion("");setID(created.id);onPrepared?.(created.id);await invalidateWorkflows(client); }
  }
  // TODO: Accept a conversational revision once the planner can revise a sealed version from a text instruction.
  function revise() {
    if(!review)return;
    const isDag=Boolean(review.dag);
    setCodingEditor(codingReview);
    setDagMode(isDag);
    selectTask(review.task??"");setSource(review.source??"");setGoal(review.goal);setReplacing(review.id);
    const baseKey=nextKey;
    setSteps(review.steps.map((step,index)=>({
      key:baseKey+index,
      tool:step.tool,
      dependsOn:isDag?(step.depends_on??[]).map(n=>baseKey+n-1):undefined,
      initial:step.payload,
    })));
    setNextKey(baseKey+review.steps.length);setID("");
  }
  async function decide(decision:string, step?:number) {
    if(!review)return;
    const payload:{hash:string;version:number;step?:number}={hash:review.plan_hash,version:review.version};
    if(step!==undefined)payload.step=step;
    const changed=await request<boolean>("workflows/"+review.id+"/"+decision,"POST",payload);
    if(changed)await invalidateWorkflows(client);
  }
  async function restore(step:Step) {
    const created=await request<{id:string}>("workflows","POST",{restore:step.id});
    if(created) { setID(created.id);onPrepared?.(created.id);await invalidateWorkflows(client); }
  }
  return <section className="stack">
    {id&&details.isPending&&<p role="status">Loading proposal…</p>}
    {error&&<p role="alert" className="form-error">{error}</p>}
    {/^(?:Connect |Authorize |Select the (?:calendar|repository))|originally reviewed account/i.test(error)&&<Button variant="outline" onClick={openConnections}>Open Connections</Button>}
    {/file.+permissions|authorized folder|folder access/i.test(error)&&<a href="/?view=settings#folders">Review folder permissions</a>}
    {review&&<ActionReview standalone={standalone} title={review.goal} state={review.state} version={review.version} steps={review.steps.map(step=>step.tool==="coding.run"&&step.state==="cancelled"?{...step,state:runState(step)}:step)}
      expires={review.expires_at} unavailable={review.unavailable} chat={chat}
      body={<>
        {!chat&&review.evidence?.project&&<p className="project-context">Project · <strong>{review.evidence.project}</strong></p>}
        {review.unavailable&&<p role="status">The source or task changed, or monitoring is paused. Check the evidence before preparing a new plan.</p>}
        {review.state==="expired"&&<p>Approval expired. Prepare a fresh proposal to review current details.</p>}
        {!chat&&review.state==="completed"&&<p>Every required change was verified.</p>}
        {codingReview&&review.state==="awaiting_approval"&&review.steps.length>1&&!review.dag&&
          <p>Each step starts after the previous step returns a matching report. Each uses its own reviewed code version and inputs.</p>}
        {codingReview&&review.dag&&<div className="stack">
          {review.state==="awaiting_approval"&&<p>Independent steps run concurrently within runner limits. Dependent steps wait for all prerequisite reports.</p>}
          <ul className="history" aria-label="Dependency graph">
            {review.steps.map(step=>{
              const stepState=step.tool==="coding.run"&&step.state==="cancelled"?runState(step):step.state;
              const blockedError=step.state==="cancelled"&&typeof step.outcome?.error==="string"?step.outcome.error:"";
              const checkable=review.state==="waiting"&&canReconcile(step);
              const exhausted=step.state==="uncertain"&&!canReconcile(step)&&(step.workflow_retries??0)>=2;
              return <li key={step.id}>
                <span><strong>Step {step.workflow_step}</strong> · {step.payload.repository} ·{" "}
                  {step.depends_on?.length?"After step "+step.depends_on.join(", "):"Ready immediately"}
                  {review.state!=="awaiting_approval"&&" · "+actionStatus(stepState)}
                  {exhausted&&" · Recovery checks exhausted (2 of 2 used)"}
                  {blockedError&&<small>{blockedError}</small>}</span>
                {checkable&&<Button variant="outline" disabled={busy} aria-label={"Check coding result for step "+step.workflow_step}
                  onClick={()=>void decide("reconcile",step.workflow_step)}>Check coding result</Button>}
              </li>;
            })}
          </ul>
        </div>}
        {review.state==="reports_ready"&&<p>All coding reports are ready. Review any suggested changes before applying them.</p>}
        {uncertain&&<p>{verifiedCount>0&&<><strong>Partially complete.</strong> {verifiedCount} of {review.steps.length} {codingReview?"reports ready":"changes verified"}. </>}
          {codingReview&&review.dag&&checkableUncertain.length>1?`${checkableUncertain.length} coding runs still need to be checked.`:`${label(uncertain.tool)} still needs to be checked.`}</p>}
        {uncertain&&exhaustedUncertain.length>0&&<p>{exhaustedUncertain.length===1
          ?`Step ${exhaustedUncertain[0].workflow_step} exhausted automatic recovery checks (2 of 2 used).`
          :`${exhaustedUncertain.length} steps exhausted automatic recovery checks (2 of 2 used).`}</p>}
        {!uncertain&&uncheckableUncertain.length>0&&<p>{verifiedCount>0&&<><strong>Partially complete.</strong> {verifiedCount} of {review.steps.length} {codingReview?"reports ready":"changes verified"}. </>}
          {exhaustedUncertain.length>0
            ?(codingReview
              ?(review.cancelled_at
                ?"Automatic recovery checks exhausted (2 of 2 used). Inspect the coding receipt before preparing a new workflow."
                :"Automatic recovery checks exhausted (2 of 2 used). Inspect the coding receipt or cancel remaining steps before preparing a new workflow.")
              :(review.cancelled_at
                ?"Automatic recovery checks exhausted (2 of 2 used). Check the original account before repeating this action."
                :"Automatic recovery checks exhausted (2 of 2 used). Check the original account or cancel remaining steps before repeating this action."))
            :"Automatic recovery is unavailable for the cancelled step. Check the original result before repeating this action."}</p>}
        {!chat&&(review.evidence?.taskTitle||review.evidence?.sourceTitle||review.evidence?.reason||!!review.evidence?.projectSources?.length)&&
          <Disclosure label="Supporting sources" defaultOpen={!!review.evidence.project}>
            {review.evidence.reason&&<p>{review.evidence.reason}</p>}
            {review.evidence.taskTitle&&review.task&&<Button variant="ghost" onClick={()=>openTask(review.task!)}>{review.evidence.taskTitle}</Button>}
            {review.evidence.sourceTitle&&<p>{(review.source||review.evidence.sourceID)?
              <a href={"/?view=memory&source="+(review.source||review.evidence.sourceID)}>{review.evidence.sourceTitle}</a>:review.evidence.sourceTitle}
              {safeLink(review.evidence.sourceURL)&&<> · <a href={safeLink(review.evidence.sourceURL)}>Original source</a></>}</p>}
            {!!review.evidence.projectSources?.length&&<ul>{review.evidence.projectSources.map(source=><li key={source.id}>
              <a href={"/?view=memory&source="+source.id}>{source.title||"Open source"}</a>
            </li>)}</ul>}
          </Disclosure>}
        {priorPlan&&<div className="stack"><strong>Changes since version {priorPlan.version}</strong>
          {changes.length?<ul>{changes.map(change=><li key={change}>{change}</li>)}</ul>:<small>The proposed actions are the same.</small>}
        </div>}
      </>}
      controls={<>
        {review.state==="awaiting_approval"&&<>
          {!review.unavailable&&<Button disabled={busy} onClick={()=>void decide("approve")}>{review.version>1?"Approve version "+review.version:"Approve"}</Button>}
          {review.steps.every(step=>step.tool!=="file.restore")&&(onReviseInChat?
            <Button variant="outline" disabled={busy} onClick={()=>onReviseInChat(review.goal)}>Revise</Button>:
            <Button variant="outline" disabled={busy} onClick={revise}>Revise</Button>)}
          <Button variant="outline" disabled={busy} onClick={()=>void decide("reject")}>Reject</Button>
          {onReviseInChat&&review.steps.every(step=>step.tool!=="file.restore")&&<Button variant="ghost" disabled={busy} onClick={revise}>Edit fields</Button>}
        </>}
        {!codingReview&&["failed","partially_completed"].includes(review.state)&&review.steps.some(step=>step.state==="failed"&&!step.tool.startsWith("file.")&&step.workflow_retries<2&&step.outcome?.retryable!==false)&&
          <Button variant="outline" disabled={busy} onClick={()=>void decide("retry")}>Retry failed step</Button>}
        {review.state==="waiting"&&uncertain&&canReconcile(uncertain)&&!(codingReview&&review.dag&&checkableUncertain.length>1)&&
          <Button variant="outline" disabled={busy} onClick={()=>void decide("reconcile",uncertain.workflow_step)}>{codingReview?"Check coding result":uncertain.tool==="calendar.create"||uncertain.tool==="calendar.update"||uncertain.tool==="calendar.delete"?"Check calendar outcome":"Check outcome"}</Button>}
        {!review.cancelled_at&&["running","waiting","failed","partially_completed"].includes(review.state)&&<Button variant="outline" disabled={busy} onClick={()=>void decide("cancel")}>Cancel remaining steps</Button>}
        {review.steps.filter(step=>step.state==="verified"&&["file.edit","file.replace","file.restore"].includes(step.tool)).map(step=>
          <Button key={step.id} variant="outline" disabled={busy} onClick={()=>void restore(step)}>Review restore{step.payload.file?.displayPath?" · "+step.payload.file.displayPath:""}</Button>)}
        {review.state==="running"&&!codingReview&&<small>A step in progress may finish after cancellation. You can check its result here.</small>}
      </>}
    />}
    {details.error&&<p role="alert" className="form-error">{message(details.error)}</p>}
    {!id&&<form className="flat-section stack workflow-editor" onSubmit={plan}>
      <h3>{replacing?"Revise proposal":codingEditor?"Coding steps":"Plan a workflow"}</h3>
      {codingEditor&&<p>{dagMode?"Independent steps run concurrently within runner limits. Dependent steps wait for all prerequisite reports. Apply and review any suggested patches separately.":"Each run uses its reviewed snapshot. The next run starts after a report arrives. Apply and review any suggested patches separately."}</p>}
      {codingEditor&&<Choices label="Execution order" value={dagMode?"dag":"linear"}
        onChange={value=>{
          const nextDag=value==="dag";
          setDagMode(nextDag);
          setSteps(prev=>prev.map(item=>({...item,dependsOn:nextDag?(item.dependsOn??[]):undefined})));
        }}
        options={[["linear","Sequential (one after another)"],["dag","Dependency graph (parallel / DAG)"]]}/>}
      {suggestion&&source&&<p><a href={"/?view=memory&source="+source}>Inspect source attached from the daily briefing</a></p>}
      {replacing&&<p role="status">You’ll need to approve the revised proposal.</p>}
      {task&&<div className="inline"><span>Commitment · {taskDetail.data?.title??"Loading task…"}</span><Button type="button" variant="ghost" onClick={()=>selectTask("")}>Clear task</Button></div>}
      <Field title="Goal"><Textarea value={goal} onChange={e=>setGoal(e.target.value)} required={!task} maxLength={3000} placeholder="Create a project brief and schedule a review."/></Field>
      {!!taskDetail.data?.evidence.length&&<Choices label="Task evidence" value={source} onChange={setSource} list
        options={[["","Use most relevant evidence"],...taskDetail.data.evidence.map(item=>[item.id,item.title] as const)]}/>}
      {!task&&!codingEditor&&<Disclosure label="Attach source evidence">
        <Field title="Search indexed evidence"><Input value={sourceQuery} onChange={e=>setSourceQuery(e.target.value)} maxLength={1000}/></Field>
        <Button type="button" variant="outline" disabled={busy||!sourceQuery.trim()} onClick={async()=>{
          const result=await request<{results:Source[]}>("memory/search","POST",{question:sourceQuery,cloudConsent:false});
          if(result) {setMatches(result.results);setSource("");}
        }}>Find evidence</Button>
        {!!matches.length&&<Choices label="Evidence to use" value={source} onChange={setSource} list
          options={[["","Choose a source"],...matches.map(item=>[item.id,item.title] as const)]}/>}
      </Disclosure>}
      {steps.map((step,index)=>{
        const depNumbers=codingEditor&&dagMode
          ?(step.dependsOn??[]).map(depKey=>steps.findIndex(item=>item.key===depKey)+1).filter(n=>n>0).sort((a,b)=>a-b)
          :[];
        return <fieldset key={step.key} className="stack">
          <legend>Step {index+1}{codingEditor&&dagMode?(depNumbers.length?" · After step "+depNumbers.join(", "):" · Ready immediately"):index>0&&" · After step "+index}</legend>
          {!codingEditor&&<Choices label="Action" value={step.tool}
            onChange={value=>setSteps(steps.map(item=>item.key===step.key?{...item,tool:value,initial:undefined}:item))}
            options={workflowTools.map(tool=>[tool,label(tool)])}/>}
          {codingEditor&&dagMode&&steps.length>1&&<fieldset className="choice-field">
            <legend>Prerequisites</legend>
            <div className="choice-options">
              {steps.map((other,otherIndex)=>other.key===step.key?null:<label className="choice-option" key={other.key}>
                <input type="checkbox" checked={(step.dependsOn??[]).includes(other.key)}
                  onChange={ev=>{
                    const checked=ev.target.checked;
                    setSteps(prev=>prev.map(item=>item.key!==step.key?item:{
                      ...item,
                      dependsOn:checked?[...(item.dependsOn??[]),other.key]:(item.dependsOn??[]).filter(k=>k!==other.key),
                    }));
                  }}/>
                <span>Step {otherIndex+1}</span>
              </label>)}
            </div>
          </fieldset>}
          <div><Button type="button" variant="ghost" onClick={()=>setSteps(prev=>prev.filter(item=>item.key!==step.key).map(item=>item.dependsOn?{...item,dependsOn:item.dependsOn.filter(k=>k!==step.key)}:item))}>Remove step {index+1}</Button></div>
          <StepFields key={step.tool} id={step.key} tool={step.tool} initial={step.initial}/>
        </fieldset>;
      })}
      <div className="inline"><Button type="button" variant="outline" disabled={steps.length>=6} onClick={addStep}>{codingEditor?"Add coding step":"Add explicit step"}</Button>
        <Button type="submit" disabled={busy||codingEditor&&steps.length<2}>{busy?"Working…":replacing?"Prepare new version":"Prepare workflow"}</Button>
        {replacing&&<Button type="button" variant="ghost" onClick={()=>{setID(replacing);setReplacing("");}}>Cancel revision</Button>}</div>
      {!codingEditor&&!steps.length&&!task&&<p className="muted">Local Ollama can propose steps from a goal. Explicit steps also work with inference off.</p>}
    </form>}
    {!id&&!replacing&&!codingEditor&&<Disclosure label="Read a local document"><form className="stack" onSubmit={async e=>{
      e.preventDefault();setDocument(undefined);
      const result=await request<{path:string;body:string}>("connections/files/document?path="+encodeURIComponent(path));
      if(result)setDocument(result);
    }}>
      <Field title="Document path"><Input value={path} onChange={e=>setPath(e.target.value)} required placeholder="project/brief.md"/></Field>
      <Button variant="outline" type="submit" disabled={busy}>Read document</Button>
      {document&&<div><h3>{document.path}</h3><pre className="preline">{document.body}</pre></div>}
    </form></Disclosure>}
    {!id&&!replacing&&!codingEditor&&!!focus.data?.length&&<Disclosure label="Commitments to focus on"><ul className="history">{focus.data.map(item=><li key={item.id}>
      <span><button type="button" className="focus-task" onClick={()=>openTask(item.id)}>{item.title}</button>
        <small>{pretty(item.status)}{item.due_at&&" · Due "+date(item.due_at)}</small>
        <small>Score {item.score} · Priority {item.priority_points} · Due date {item.due_points} · Project {item.project_points} · Recency {item.recency_points} · Blockers or waiting {item.blocker_points}</small></span>
      <Button variant="outline" disabled={item.has_dependencies||item.status==="blocked"} onClick={()=>selectTask(item.id)}>Use task</Button>
    </li>)}</ul></Disclosure>}
    {(focus.error||taskDetail.error)&&<p role="alert" className="form-error">{message(focus.error||taskDetail.error)}</p>}
  </section>;
}

function StepFields({id,tool,initial}:{id:number;tool:string;initial?:Action}) {
  const values:Record<string,string|undefined>={...initial, file:undefined, minutes:undefined, artifactBytes:undefined, artifactFiles:undefined,
    path:initial?.file?.path,destination:initial?.file?.destination,attendees:initial?.attendees?.join(", "),
    title:tool==="email.draft"?initial?.subject:initial?.title};
  const input=(title:string,name:string,placeholder?:string,required=false)=><Field title={title}><Input name={id+"-"+name} defaultValue={values[name]} placeholder={placeholder} required={required}/></Field>;
  const area=(title:string)=><Field title={title}><Textarea name={id+"-body"} defaultValue={initial?.body} rows={5} maxLength={16000}/></Field>;
  if(tool==="coding.run")return <>
    {input("Repository","repository","owner/repository",true)}
    <Choices label="Intent" name={id+"-intent"} defaultValue={initial?.intent??"review"}
      options={[["review","Review"],["triage","Triage"],["coding","Propose a patch"]]}/>
    <Choices label="Coding provider" name={id+"-agent"} defaultValue={initial?.agent??""}
      options={[["","Workspace default"],["auto","Automatic with approved fallback"],["codex","Codex"],
        ["claude","Claude Code"],["grok","Grok Build"],["antigravity","Google Antigravity"]]}/>
    <Field title="Coding prompt"><Textarea name={id+"-prompt"} defaultValue={initial?.prompt} rows={4} maxLength={12000} required/></Field>
  </>;
  if(tool.startsWith("file."))return <>
    {input(tool==="file.mkdir"?"Directory path":"File path","path","project/brief.md",true)}
    {["file.rename","file.move"].includes(tool)?input("Destination path","destination","project/review.md",true):tool!=="file.mkdir"&&area("Proposed contents")}
  </>;
  if(tool==="calendar.create"||tool==="calendar.update")return <>
    {input("Event title","title")}{input("Calendar ID","calendar","Selected calendar")}
    {tool==="calendar.update"&&input("Event ID","eventId","Optional exact ID")}
    <div className="form-grid">{input("Start with UTC offset","start","2026-12-01T14:00:00-08:00")}{input("End with UTC offset","end","2026-12-01T14:30:00-08:00")}
      {input("Time zone","timezone","America/Los_Angeles")}{input("Attendee emails","attendees","Optional, comma-separated")}</div>{area("Event description")}
  </>;
  if(tool==="calendar.delete")return <>
    {input("Event title","title","Exact event title",true)}
    <div className="form-grid">{input("Calendar ID","calendar","Optional, e.g. primary")}{input("Start with UTC offset","start","Optional, e.g. 2026-12-07T15:00:00-06:00")}{input("Event ID","eventId","Optional exact ID")}</div>
  </>;
  if(tool==="github.issue.update")return <>
    {input("Repository","repository","owner/repository",true)}
    <div className="form-grid">{input("Issue number","number","7",true)}<Choices label="Issue state" name={id+"-status"} defaultValue={initial?.status??""}
      options={[["","Unchanged"],["open","Open"],["closed","Closed"]]}/></div>
    {input("Issue title","title","Optional updated title")}{area("Issue description")}
  </>;
  return <>{tool==="email.draft"?input("Recipient","to","name@example.com"):input("Repository","repository","owner/repository")}
    {input(tool==="email.draft"?"Subject":"Issue title","title")}{area(tool==="email.draft"?"Draft message":"Issue description")}</>;
}
