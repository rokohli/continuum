"use client";

import { useState, type ReactNode } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Button } from "../components/ui";
import { actionStatus, api, date, pretty, runState, safeLink, tools, type Run } from "./api";

export const actionLabel = (tool:string) => ({
  "file.create":"Create document", "file.edit":"Edit document", "file.replace":"Replace document",
  "file.rename":"Rename document", "file.move":"Move document", "file.mkdir":"Create directory",
  "file.restore":"Restore document",
} as Record<string,string>)[tool] ?? tools[tool] ?? tool;

type ReviewedStep = Run & {workflow_step?:number; started_at?:string; finished_at?:string};
const fieldLabels:Record<string,string> = {
  to:"Recipient",subject:"Subject",start:"Starts",end:"Ends",timezone:"Time zone",repository:"Repository",
  calendar:"Calendar",thread:"Gmail thread",replyTo:"Reply reference",number:"Issue or pull request",
  base:"Approved base commit",agent:"Provider",model:"Provider model",
  wireModel:"Gemini model",
  fallbackAgent:"Pre-start fallback provider",fallbackModel:"Fallback model",
  projectContext:"Project handoffs (agent-reported)",
};
function calendarTime(value:string,timezone?:string) {
  try {
    return new Intl.DateTimeFormat(undefined,{
      weekday:"short",month:"short",day:"numeric",year:"numeric",hour:"numeric",minute:"2-digit",
      timeZone:timezone,timeZoneName:"short",
    }).format(new Date(value));
  } catch {return value;}
}

const fieldName = (key:string) => fieldLabels[key] ?? pretty(key.replace(/([A-Z])/g," $1"));
const valueText = (value:unknown) => typeof value==="string"?value:Array.isArray(value)&&value.every(x=>typeof x==="string")?value.join(", "):JSON.stringify(value,null,2);

export function ActionReview({title,state,steps,version,expires,body,controls,technical,unavailable}:{
  title:string;state:string;steps:ReviewedStep[];version:number;expires?:string;body?:ReactNode;
  controls?:ReactNode;technical?:ReactNode;unavailable?:boolean;
}) {
  const approval = state==="approval"||state==="awaiting_approval";
  const coding = steps.length>0&&steps.every(step=>step.tool==="coding.run");
  const stepStatus = (step:ReviewedStep) => actionStatus(!approval&&step.workflow_step&&step.state==="approval"?"planned":step.state);
  return <article className="panel stack workflow-review" aria-label="Action review">
    <div className="review-heading"><div><h3>{title}</h3><small>Version {version}{approval&&expires&&" · Expires "+date(expires,true)}</small></div>
      <span role="status" className={"pill state-"+state}>{unavailable?"Unavailable":actionStatus(state)}</span>
    </div>
    {body}
    <div className="review-order">
      <h4>{coding?(steps.length===1?"1 coding run":steps.length+" coding runs, in this order"):(steps.length===1?"1 change":steps.length+" changes, in this order")}</h4>
      <ol>{steps.map(step=><li key={step.id}>{destination(step)}{!approval&&step.state&&<> · <strong>{stepStatus(step)}</strong></>}</li>)}</ol>
    </div>
    <div className="stack">{steps.map((step,index)=><details key={step.id} open={approval||steps.length===1||["uncertain","failed"].includes(step.state)||undefined} className="review-step">
      <summary>{index+1}. {actionLabel(step.tool)}{!approval&&step.state&&" · "+stepStatus(step)}</summary>
      <div className="stack">
        {step.account&&<p className="muted">Account · {step.account}</p>}
        {step.payload.file&&<><p className="preline">{step.payload.file.displayPath??step.payload.file.path}{step.payload.file.displayDestination&&" → "+step.payload.file.displayDestination}</p>
          <p>{step.payload.file.consequence}</p>
          <p className="muted">Folder access · Write permission required</p>
          {step.payload.file.diff&&<pre className="review-diff" aria-label="File diff">{step.payload.file.diff.split("\n").map((line,i)=><span key={i} className={line.startsWith("+")?"diff-add":line.startsWith("-")?"diff-remove":undefined}>{line}{"\n"}</span>)}</pre>}
          {step.payload.body!==undefined&&<details><summary>Exact proposed file contents</summary><pre className="preline">{step.payload.body}</pre></details>}
          <details><summary>Technical file details</summary><dl className="payload">{Object.entries(step.payload.file).filter(([key])=>!["grant","diff","consequence","parent","destinationParent"].includes(key)).map(([key,value])=>
            <div key={key}><dt>{fieldName(key)}</dt><dd className="preline">{valueText(value)}</dd></div>)}</dl></details>
        </>}
        {step.tool==="email.draft"&&<p>Gmail will save this message as a draft.</p>}
        <dl className="payload">{Object.entries(step.payload).filter(([key])=>key!=="file"&&!(step.payload.file&&key==="body")&&key!=="calendar"&&key!=="attendees"&&!["requestId","start","end"].includes(key)).map(([key,value])=><div key={key}>
          <dt>{step.tool==="email.draft"&&key==="body"?"Full draft":fieldName(key)}</dt><dd className="preline">{valueText(value)}</dd></div>)}
          {step.tool==="calendar.create"&&<>
            <div><dt>Calendar</dt><dd>{!step.payload.calendar||step.payload.calendar==="primary"?"Primary calendar":step.payload.calendar}</dd></div>
            {step.payload.start&&<div><dt>Starts</dt><dd><time dateTime={step.payload.start}>{calendarTime(step.payload.start,step.payload.timezone)}</time></dd></div>}
            {step.payload.end&&<div><dt>Ends</dt><dd><time dateTime={step.payload.end}>{calendarTime(step.payload.end,step.payload.timezone)}</time></dd></div>}
            <div><dt>Attendees</dt><dd>{step.payload.attendees?.join(", ")||"None"}</dd></div>
            <div><dt>Notifications</dt><dd>{step.payload.attendees?.length?"Google Calendar will notify the listed attendees.":"No attendee notifications"}</dd></div>
          </>}
        </dl>
        {step.started_at&&<p>Started {date(step.started_at,true)}{step.finished_at&&" · Updated "+date(step.finished_at,true)}</p>}
        {!!step.outcome&&Object.keys(step.outcome).length>0&&<div><h4>Outcome</h4><dl className="payload">{Object.entries(step.outcome).map(([key,value])=><div key={key}>
          <dt>{fieldName(key)}</dt><dd className="preline">{key==="url"&&safeLink(String(value))?<a href={safeLink(String(value))}>Open provider receipt</a>:valueText(value)}</dd></div>)}</dl></div>}
        {step.tool==="coding.run"&&<CodingPatch run={step}/>}
        {(step.provider_ref||!!step.events?.length||step.tool==="calendar.create"||"requestId" in step.payload)&&<details><summary>Technical receipt details</summary>
          {step.provider_ref&&<p>Receipt ID · {step.provider_ref}</p>}
          {step.tool==="calendar.create"&&<p className="preline">Calendar ID · {step.payload.calendar??"primary"}<br/>Starts · {step.payload.start}<br/>Ends · {step.payload.end}</p>}
          {"requestId" in step.payload&&<p>Request ID · {String(step.payload.requestId)}</p>}
          {!!step.events?.length&&<ul className="history">{step.events.map(event=><li key={event.id}><span>{actionStatus(event.stage)}</span><small>{date(event.created_at,true)}</small></li>)}</ul>}
        </details>}
      </div>
    </details>)}</div>
    {controls&&<div className="inline workflow-decisions">{controls}</div>}
    {technical&&<details><summary>Technical details</summary>{technical}</details>}
  </article>;
}

function destination(step:ReviewedStep) {
  const p=step.payload;
  if(p.file)return actionLabel(step.tool)+" · "+(p.file.displayPath??p.file.path);
  if(step.tool==="calendar.create")return actionLabel(step.tool)+" · "+(p.title??"Calendar");
  if(p.repository)return actionLabel(step.tool)+" · "+p.repository+(p.number?" #"+p.number:"");
  if(p.to)return actionLabel(step.tool)+" · "+p.to;
  return actionLabel(step.tool);
}

function CodingPatch({run}:{run:Run}) {
  const diff=typeof run.outcome?.diff==="string"?run.outcome.diff:"";
  // Older runners cut the string at 500,000 characters without recording completeness.
  if(diff.length>=500000)return <p className="muted">The stored result may contain an incomplete patch. Prepare a smaller coding run for a downloadable patch.</p>;
  if(!diff)return null;
  return <Button variant="outline" onClick={()=>{
    const href=URL.createObjectURL(new Blob([diff],{type:"text/x-diff"}));
    const link=document.createElement("a");link.href=href;link.download="continuum-"+run.id+".patch";link.click();setTimeout(()=>URL.revokeObjectURL(href),1000);
  }}>Download patch</Button>;
}

export function RunReview({id,publish}:{id:string;publish?:()=>void}) {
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
    {run&&<ActionReview title={run.payload.subject||run.payload.title||actionLabel(run.tool)} state={state} steps={[{...run,state}]} version={1} expires={run.execute_until}
      body={run.provider==="demo"&&<span className="pill demo-pill">Simulation</span>}
      controls={<>
        {state==="approval"&&<>
          <Button disabled={busy} onClick={()=>void decide("approve")}>Approve version 1</Button>
          <Button variant="outline" disabled>Revise</Button>
          <Button variant="outline" disabled={busy} onClick={()=>void decide("reject")}>Reject</Button>
          <small>To edit this single action, reject it and prepare a fresh proposal.</small>
        </>}
        {(run.state==="queued"||run.state==="executing"&&run.tool==="coding.run")&&<Button variant="outline" disabled={busy} onClick={()=>void decide("cancel")}>Cancel run</Button>}
        {run.tool==="coding.run"&&run.state==="observed"&&publish&&<Button variant="outline" onClick={publish}>Propose GitHub comment</Button>}
      </>}
      technical={<p className="preline">Action ID {id}<br/>Payload hash {run.payload_hash}</p>}
    />}
    {/* TODO: Standalone runs need versioned replacement and read-only reconciliation endpoints. */}
    {state==="uncertain"&&run?.tool==="calendar.create"&&<p className="muted">Open the reviewed calendar to confirm this event before requesting another.</p>}
  </div>;
}
