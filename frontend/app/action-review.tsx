"use client";

import { useState, type ReactNode } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Button } from "../components/ui";
import { actionStatus, api, date, pretty, runState, safeLink, tools, type Run } from "./api";

export const actionLabel = (tool:string) => ({
  "file.create":"Create document", "file.edit":"Edit document", "file.replace":"Replace document",
  "file.rename":"Rename document", "file.move":"Move document", "file.mkdir":"Create folder",
  "file.restore":"Restore document",
} as Record<string,string>)[tool] ?? tools[tool] ?? tool;

type ReviewedStep = Run & {workflow_step?:number; started_at?:string; finished_at?:string};
const fieldLabels:Record<string,string> = {
  to:"Recipient",subject:"Subject",title:"Title",body:"Message",status:"Task status",repository:"Repository",
  number:"Issue or pull request",agent:"Coding agent",model:"Model",
  fallbackAgent:"Backup agent",fallbackModel:"Backup model",
  projectContext:"Context shared with the agent",minutes:"Time limit (minutes)",intent:"Task type",prompt:"Instructions",
};
const outcomeLabels:Record<string,string> = {
  summary:"Summary",error:"What went wrong",reason:"Reason",verification:"Confirmation",
  provider:"Coding agent used",model:"Model used",files:"Changed files",tests:"Reported test results",
  patchUnavailable:"Suggested changes",
};
const confirmations:Record<string,string> = {
  "github.issue":"Issue confirmed on GitHub.", "github.comment":"Comment confirmed on GitHub.",
};
function calendarTime(value:string,timezone?:string) {
  try {
    return new Intl.DateTimeFormat(undefined,{
      weekday:"short",month:"short",day:"numeric",year:"numeric",hour:"numeric",minute:"2-digit",
      timeZone:timezone,timeZoneName:"short",
    }).format(new Date(value));
  } catch {return value;}
}

function endTime(value:string,timezone?:string) {
  try {
    return new Intl.DateTimeFormat(undefined,{
      hour:"numeric",minute:"2-digit",timeZone:timezone,timeZoneName:"short",
    }).format(new Date(value));
  } catch {return value;}
}

const valueText = (value:unknown) => Array.isArray(value)?value.join(", "):String(value);

function ChatStepRow({step,approval}:{step:ReviewedStep;approval:boolean}) {
  const p = step.payload;
  const calName = !p.calendar || p.calendar === "primary" ? "Primary calendar" : p.calendar;
  const err = typeof step.outcome?.error === "string" ? step.outcome.error : "";
  const summary = typeof step.outcome?.summary === "string" ? step.outcome.summary : "";
  const url = typeof step.outcome?.url === "string" ? safeLink(step.outcome.url) : undefined;
  const showState = !approval && step.state && step.state !== "verified";
  const target = p.file ? (p.file.displayPath ?? p.file.path) + ((p.file.displayDestination || p.file.destination) ? " → " + (p.file.displayDestination || p.file.destination) : "")
    : (step.tool === "calendar.create" || step.tool === "calendar.delete") ? p.title
    : (step.tool === "email.draft" || step.tool === "email.send") ? p.subject
    : (step.tool === "github.issue" || step.tool === "github.comment") && p.repository ? p.repository + (p.number ? " #" + p.number : "") + (p.title ? " · " + p.title : "")
    : step.tool === "coding.run" && p.repository ? p.repository + (p.intent ? " · " + pretty(p.intent) : "") + (p.agent ? " · " + p.agent : "")
    : "";
  return <li className="chat-step">
    <div className="chat-step-head">
      <strong>{actionLabel(step.tool)}</strong>
      {target && <>{" "}<span aria-hidden="true">·</span>{" "}<span>{target}</span></>}
      {showState && <>{" "}<small className="chat-step-state">{actionStatus(step.state)}</small></>}
    </div>
    {(step.tool === "calendar.create" || step.tool === "calendar.delete") && <p className="chat-step-meta">
      {calName}
      {p.start && <> · <time dateTime={p.start}>{calendarTime(p.start,p.timezone)}</time>{p.end && <> – <time dateTime={p.end}>{endTime(p.end,p.timezone)}</time></>}</>}
      {step.tool === "calendar.create" && !!p.attendees?.length && <> · Attendees: {p.attendees.join(", ")}</>}
    </p>}
    {(step.tool === "email.draft" || step.tool === "email.send") && <p className="chat-step-meta">
      To {p.to}
      {approval && p.body && <> · {p.body}</>}
    </p>}
    {step.tool === "task.update" && p.status && <p className="chat-step-meta">Status: {pretty(p.status)}{p.body ? " · " + p.body : ""}</p>}
    {p.file && (approval || step.state === "failed") && <>
      {p.file.diff ? <pre className="review-diff" aria-label="Proposed file changes">{p.file.diff.split("\n").map((line,i)=><span key={i} className={line.startsWith("+")?"diff-add":line.startsWith("-")?"diff-remove":undefined}>{line}{"\n"}</span>)}</pre>
        : p.body !== undefined && <pre className="review-diff">{p.body}</pre>}
    </>}
    {summary && <p className="chat-step-meta">{summary}</p>}
    {err && <p className="form-error">{err}</p>}
    {url && <p className="chat-step-meta"><a href={url}>Open result</a></p>}
    {step.tool === "coding.run" && <CodingPatch run={step}/>}
  </li>;
}

export function ActionReview({title,state,steps,version,expires,body,controls,unavailable,chat=false,standalone=false}:{
  title:string;state:string;steps:ReviewedStep[];version:number;expires?:string;body?:ReactNode;
  controls?:ReactNode;unavailable?:boolean;chat?:boolean;standalone?:boolean;
}) {
  const approval = state==="approval"||state==="awaiting_approval";
  const coding = steps.length>0&&steps.every(step=>step.tool==="coding.run");
  const actor = steps[0]?.events?.find(event=>event.stage==="queued")?.data.actor;
  const approvedBy = actor==="policy"?"Approved automatically":actor==="user"?"Approved by you":null;
  const stepStatus = (step:ReviewedStep) => actionStatus(!approval&&step.workflow_step&&step.state==="approval"?"planned":step.state);
  if (chat) {
    return <article className="stack chat-review" aria-label="Action review">
      <div className="chat-review-head">
        <span role="status" className={"pill state-"+state}>{unavailable?"Unavailable":actionStatus(state)}</span>
        {version>1 && <small>Version {version}</small>}
        {approvedBy && <small>{approvedBy}</small>}
        {approval && expires && <small>Approve by {date(expires,true)}</small>}
      </div>
      {body}
      <ul className="chat-steps">{steps.map(step=><ChatStepRow key={step.id} step={step} approval={approval}/>)}</ul>
      {controls && <div className="inline chat-decisions">{controls}</div>}
    </article>;
  }
  return <article className={"panel stack workflow-review"+(standalone?" run-review-page":"")} aria-label="Action review">
    <div className="review-heading"><div><h3>{title}</h3>{(version>1||approval&&expires)&&<small>
      {version>1&&"Version "+version}{approval&&expires&&(version>1?" · ":"")+"Approve by "+date(expires,true)}
    </small>}</div>
      <span role="status" className={"pill state-"+state}>{unavailable?"Unavailable":actionStatus(state)}</span>
    </div>
    {approvedBy && <p className="muted">{approvedBy}</p>}
    {standalone&&["waiting","uncertain","failed","partially_completed"].includes(state)&&<p className="run-recovery-note" role="note">
      {state==="waiting"||state==="uncertain"?"The outcome still needs verification. Check the original result before repeating an action.":"Inspect the failed steps and verified results before continuing."}
    </p>}
    {body&&<div className="review-context">{body}</div>}
    {(standalone||steps.length>1)&&<div className="review-order">
      <h4>{coding?"Coding steps":"Changes in order"}</h4>
      <ol>{steps.map(step=><li key={step.id}>{destination(step)}{!approval&&step.state&&<> · <strong>{stepStatus(step)}</strong></>}</li>)}</ol>
    </div>}
    <div className="stack review-payload">{standalone&&<h4>{approval?"Approval checkpoint":"Step details"}</h4>}{steps.map(step=><details key={step.id} open={approval||steps.length===1||["uncertain","failed"].includes(step.state)||undefined} className="review-step">
      <summary>{actionLabel(step.tool)}{!approval&&step.state&&" · "+stepStatus(step)}</summary>
      <div className="stack">
        {step.account&&<p className="muted">Account · {step.account}</p>}
        {step.payload.file&&<><p className="preline">{step.payload.file.displayPath??step.payload.file.path}{(step.payload.file.displayDestination||step.payload.file.destination)&&" → "+(step.payload.file.displayDestination||step.payload.file.destination)}</p>
          <p>{step.payload.file.consequence}</p>
          {step.payload.file.diff&&<pre className="review-diff" aria-label="Proposed file changes">{step.payload.file.diff.split("\n").map((line,i)=><span key={i} className={line.startsWith("+")?"diff-add":line.startsWith("-")?"diff-remove":undefined}>{line}{"\n"}</span>)}</pre>}
          {step.payload.body!==undefined&&<details><summary>Full proposed file</summary><pre className="preline">{step.payload.body}</pre></details>}
        </>}
        {step.tool==="email.draft"&&<p>Gmail will save this message as a draft.</p>}
        <dl className="payload">{Object.entries(step.payload).filter(([key])=>Object.hasOwn(fieldLabels,key)&&!(step.payload.file&&key==="body")).map(([key,value])=><div key={key}>
          <dt>{key==="body"?(step.tool==="email.draft"?"Full draft":step.tool==="calendar.create"||step.tool==="github.issue"?"Description":fieldLabels[key]):fieldLabels[key]}</dt>
          <dd className="preline">{key==="status"||key==="intent"?pretty(valueText(value)):valueText(value)}</dd></div>)}
          {(step.tool==="calendar.create"||step.tool==="calendar.delete")&&<>
            <div><dt>Calendar</dt><dd>{!step.payload.calendar||step.payload.calendar==="primary"?"Primary calendar":step.payload.calendar}</dd></div>
            {step.payload.start&&<div><dt>Starts</dt><dd><time dateTime={step.payload.start}>{calendarTime(step.payload.start,step.payload.timezone)}</time></dd></div>}
            {step.payload.end&&<div><dt>Ends</dt><dd><time dateTime={step.payload.end}>{calendarTime(step.payload.end,step.payload.timezone)}</time></dd></div>}
            {step.tool==="calendar.create"&&<>
              <div><dt>Attendees</dt><dd>{step.payload.attendees?.join(", ")||"None"}</dd></div>
              <div><dt>Notifications</dt><dd>{step.payload.attendees?.length?"Google Calendar will notify the listed attendees.":"No attendee notifications"}</dd></div>
            </>}
            {step.tool==="calendar.delete"&&step.payload.eventId&&<div><dt>Event ID</dt><dd><code>{step.payload.eventId}</code></dd></div>}
          </>}
        </dl>
        {step.payload.thread&&<p>Gmail will place this message in the <a href={safeLink("https://mail.google.com/mail/u/"+encodeURIComponent(step.account||"0")+"/#all/"+encodeURIComponent(step.payload.thread))}>original conversation</a>.</p>}
        {step.payload.base&&<details><summary>Code version</summary><code>{step.payload.base}</code></details>}
        {step.started_at&&<p>Started {date(step.started_at,true)}{step.finished_at&&" · Updated "+date(step.finished_at,true)}</p>}
        <ActionOutcome step={step}/>
        {step.tool==="coding.run"&&<CodingPatch run={step}/>}
      </div>
    </details>)}</div>
    {controls&&<div className="inline workflow-decisions">{controls}</div>}
  </article>;
}

function ActionOutcome({step}:{step:ReviewedStep}) {
  const outcome=step.outcome;
  if(!outcome)return null;
  const confirmation=outcome.simulation===true?"Demo action verified.":step.tool.startsWith("file.")?"File change confirmed.":confirmations[step.tool];
  const url=typeof outcome.url==="string"?safeLink(outcome.url):undefined;
  const fields=Object.entries(outcome).filter(([key,value])=>Object.hasOwn(outcomeLabels,key)&&
    (typeof value==="string"&&value||Array.isArray(value)&&value.length&&value.every(item=>typeof item==="string")));
  if(!url&&!fields.length)return null;
  return <div className="stack"><h4>Outcome</h4>
    {!!fields.length&&<dl className="payload">{fields.map(([key,value])=><div key={key}>
      <dt>{outcomeLabels[key]}</dt><dd className="preline">{key==="verification"&&confirmation?confirmation:valueText(value)}</dd>
    </div>)}</dl>}
    {url&&<a href={url}>Open result</a>}
  </div>;
}

function destination(step:ReviewedStep) {
  const p=step.payload;
  if(p.file)return actionLabel(step.tool)+" · "+(p.file.displayPath??p.file.path);
  if(step.tool==="calendar.create"||step.tool==="calendar.delete")return actionLabel(step.tool)+" · "+(p.title??"Calendar");
  if(p.repository)return actionLabel(step.tool)+" · "+p.repository+(p.number?" #"+p.number:"");
  if(p.to)return actionLabel(step.tool)+" · "+p.to;
  return actionLabel(step.tool);
}

function CodingPatch({run}:{run:Run}) {
  const diff=typeof run.outcome?.diff==="string"?run.outcome.diff:"";
  if(!diff)return null;
  // Older runners cut the string at 500,000 characters without recording completeness.
  const incomplete=diff.length>=500000;
  return <details><summary>Suggested code changes</summary>
    <pre className="review-diff">{diff}</pre>
    {incomplete?<p className="muted">These changes may be incomplete. Try a smaller coding task to download the result.</p>:
      <Button variant="outline" onClick={()=>{
        const href=URL.createObjectURL(new Blob([diff],{type:"text/x-diff"}));
        const link=document.createElement("a");link.href=href;link.download="continuum-"+run.id+".patch";link.click();setTimeout(()=>URL.revokeObjectURL(href),1000);
      }}>Download patch</Button>}
  </details>;
}

export function RunReview({id,publish,chat=false,standalone=false}:{id:string;publish?:()=>void;chat?:boolean;standalone?:boolean}) {
  const [error,setError]=useState(""),[busy,setBusy]=useState(false);
  const q=useQuery({queryKey:["run",id],queryFn:()=>api<Run>("runs/"+id),refetchInterval:1800});
  const client=useQueryClient();
  const run=q.data;
  const state=run?runState(run):"";
  async function decide(decision:string) {
    setBusy(true);setError("");
    try {await api("runs/"+id+"/"+decision,"POST",{hash:run?.payload_hash});await client.invalidateQueries();}
    catch(e){setError(e instanceof Error?e.message:"Could not update the action");}
    finally{setBusy(false);}
  }
  return <div className="stack">
    {q.isPending&&<p role="status">Loading action…</p>}
    {(error||q.error)&&<p role="alert" className="form-error">{error||q.error?.message}</p>}
    {run&&<ActionReview title={run.payload.subject||run.payload.title||actionLabel(run.tool)} state={state} steps={[{...run,state}]} version={1} expires={run.execute_until} chat={chat} standalone={standalone}
      body={run.provider==="demo"&&<span className="pill demo-pill">Simulation</span>}
      controls={<>
        {state==="approval"&&<>
          <Button disabled={busy} onClick={()=>void decide("approve")}>Approve</Button>
          <Button variant="outline" disabled={busy} onClick={()=>void decide("reject")}>Reject</Button>
          <small>To edit this single action, reject it and prepare a fresh proposal.</small>
        </>}
        {run.can_reconcile&&<Button variant="outline" disabled={busy} onClick={()=>void decide("reconcile")}>Check outcome</Button>}
        {(run.state==="queued"||run.state==="executing"&&run.tool==="coding.run")&&<Button variant="outline" disabled={busy} onClick={()=>void decide("cancel")}>Cancel run</Button>}
        {run.tool==="coding.run"&&run.state==="observed"&&publish&&<Button variant="outline" onClick={publish}>Propose GitHub comment</Button>}
      </>}
    />}
    {state==="uncertain"&&run&&!run.can_reconcile&&["gmail","calendar","github"].includes(run.provider??"")&&<p className="muted">Check the original account before making another request.</p>}
  </div>;
}
