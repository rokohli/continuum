"use client";

import { useState, type ReactNode } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Disclosure } from "../components/choices";
import { Button } from "../components/ui";
import { actionStatus, api, date, pretty, runState, safeLink, tools, type Run } from "./api";
import { invalidateRuns } from "./query-keys";
import { generatedFileActionLabels } from "./tool-specs.generated";

export const actionLabel = (tool:string) => generatedFileActionLabels[tool] ?? tools[tool] ?? tool;

type ReviewedStep = Run & {workflow_step?:number; started_at?:string; finished_at?:string};
const fieldLabels:Record<string,string> = {
  to:"Recipient",subject:"Subject",title:"Title",body:"Message",status:"Task status",repository:"Repository",
  number:"Issue or pull request",agent:"Coding agent",model:"Model",
  fallbackAgent:"Backup agent",fallbackModel:"Backup model",
  sourceRunId:"Source coding run",artifactDigest:"Patch SHA-256 digest",artifactBytes:"Patch size (bytes)",artifactFiles:"Patch files",
  projectContext:"Context shared with the agent",minutes:"Time limit (minutes)",intent:"Task type",prompt:"Instructions",
  url:"Destination URL",hostId:"Paired host ID",profileId:"Isolated browser profile",
  observationRunId:"Bound inspection run",domHash:"Bound DOM snapshot hash",targetSelector:"Target form/control",
  formValues:"Submitted values",actionHash:"Approval seal SHA-256",
};
const outcomeLabels:Record<string,string> = {
  summary:"Summary",error:"What went wrong",reason:"Reason",verification:"Confirmation",
  provider:"Coding agent used",model:"Model used",files:"Changed files",tests:"Reported test results",
  patchUnavailable:"Suggested changes",artifactDigest:"Verified patch SHA-256",diffVerified:"Diff integrity verified",
  origin:"Authorized origin",url:"Inspected URL",resultUrl:"Resulting URL",title:"Page title",domHash:"DOM snapshot hash",
  preDomHash:"Pre-submit DOM hash",postDomHash:"Post-submit DOM hash",observationRunId:"Bound inspection run",
  targetSelector:"Target form/control",statusText:"Result status",confirmation:"Confirmation text",
  submittedFields:"Submitted values (redacted)",
  profileId:"Browser profile",runtime:"Browser runtime",blockedRequests:"Blocked requests",
  blockedReasons:"Blocked request types",takeoverRequired:"Takeover gate hit",takeoverReason:"Takeover gate reason",
};
const sensitiveFieldKeyRE = /(?:password|passwd|secret|token|cookie|otp|mfa|passcode|cvv|cvc|ssn|card|private[\s_-]*key|api[\s_-]*key|credential|authorization|screenshot)/i;
function redactedEntries(record:Record<string,unknown>) {
  return Object.entries(record).map(([k,v]) => [k, sensitiveFieldKeyRE.test(k) ? "[REDACTED]" : String(v)] as const);
}
const confirmations:Record<string,string> = {
  "github.issue":"Issue confirmed on GitHub.", "github.issue.update":"Issue update confirmed on GitHub.", "github.comment":"Comment confirmed on GitHub.",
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
const shortHash = (value?:string, len=12) => (value ? value.slice(0, len) : "");
function sealedOrigin(raw?:string) {
  if (!raw) return "";
  try { return new URL(raw).origin; } catch { return ""; }
}

function ChatStepRow({step,approval}:{step:ReviewedStep;approval:boolean}) {
  const p = step.payload;
  const calName = !p.calendar || p.calendar === "primary" ? "Primary calendar" : p.calendar;
  const err = typeof step.outcome?.error === "string" ? step.outcome.error : "";
  const summary = typeof step.outcome?.summary === "string" ? step.outcome.summary : "";
  const url = typeof step.outcome?.url === "string" ? safeLink(step.outcome.url) : undefined;
  const showState = !approval && step.state && step.state !== "verified";
  const state = !approval && step.workflow_step && step.state === "approval" ? "planned" : step.state;
  const extraFields=(["agent","model","fallbackAgent","fallbackModel","projectContext","minutes","prompt"] as const)
    .filter(field=>p[field]!==undefined);
  const target = p.file ? (p.file.displayPath ?? p.file.path) + ((p.file.displayDestination || p.file.destination) ? " → " + (p.file.displayDestination || p.file.destination) : "")
    : (step.tool === "calendar.create" || step.tool === "calendar.update" || step.tool === "calendar.delete") ? p.title
    : (step.tool === "email.draft" || step.tool === "email.send") ? p.subject
    : (step.tool === "github.issue" || step.tool === "github.issue.update" || step.tool === "github.comment") && p.repository ? p.repository + (p.number ? " #" + p.number : "") + (p.title ? " · " + p.title : "")
    : step.tool === "coding.run" && p.repository ? p.repository + (p.intent ? " · " + pretty(p.intent) : "") + (p.agent ? " · " + p.agent : "")
    : (step.tool === "browser.inspect" || step.tool === "browser.submit") && p.url ? p.url
    : "";
  return <li className="chat-step">
    <div className="chat-step-head">
      <p className="eyebrow">{actionLabel(step.tool)}{step.provider&&" · "+pretty(step.provider)}</p>
      {target&&<strong>{target}</strong>}
      {showState && <>{" "}<small className="chat-step-state">{actionStatus(state, step.tool)}</small></>}
    </div>
    {(step.tool === "calendar.create" || step.tool === "calendar.update" || step.tool === "calendar.delete") && <p className="chat-step-meta">
      {calName}
      {p.start && <> · <time dateTime={p.start}>{calendarTime(p.start,p.timezone)}</time>{p.end && <> – <time dateTime={p.end}>{endTime(p.end,p.timezone)}</time></>}</>}
      {(step.tool === "calendar.create" || step.tool === "calendar.update") && !!p.attendees?.length && <> · Attendees: {p.attendees.join(", ")}</>}
    </p>}
    {(step.tool === "email.draft" || step.tool === "email.send") && <p className="chat-step-meta">
      To {p.to}

    </p>}
    {approval&&p.body&&!p.file&&step.tool!=="task.update"&&<p className="preline chat-step-body">{p.body}</p>}
    {step.tool === "task.update" && p.status && <p className="chat-step-meta">Status: {pretty(p.status)}{p.body ? " · " + p.body : ""}</p>}
    {p.file && (approval || step.state === "failed") && <>
      {p.file.diff ? <pre className="review-diff" aria-label="Proposed file changes">{p.file.diff.split("\n").map((line,i)=><span key={i} className={line.startsWith("+")?"diff-add":line.startsWith("-")?"diff-remove":undefined}>{line}{"\n"}</span>)}</pre>
        : p.body !== undefined && <pre className="review-diff">{p.body}</pre>}
    </>}
    {approval&&(step.account||p.thread||p.eventId||p.base||p.file?.consequence||p.file?.diff&&p.body!==undefined||extraFields.length>0)&&<details className="chat-step-details">
      <summary>Exact action details</summary>
      <dl className="payload">
        {step.account&&<div><dt>Account</dt><dd>{step.account}</dd></div>}
        {p.thread&&<div><dt>Original conversation ID</dt><dd>{p.thread}</dd></div>}
        {p.eventId&&<div><dt>Event ID</dt><dd>{p.eventId}</dd></div>}
        {p.base&&<div><dt>Code version</dt><dd>{p.base}</dd></div>}
        {p.file?.consequence&&<div><dt>Effect</dt><dd>{p.file.consequence}</dd></div>}
        {p.file?.diff&&p.body!==undefined&&<div><dt>Full proposed file</dt><dd><pre className="preline">{p.body}</pre></dd></div>}
        {extraFields.map(field=><div key={field}><dt>{fieldLabels[field]}</dt><dd className="preline">{p[field]}</dd></div>)}
      </dl>
    </details>}
    {step.tool === "browser.submit" && approval && <div className="chat-step-meta stack">
      <dl className="payload" aria-label="Sealed browser submission details">
        {sealedOrigin(p.url) && <div><dt>Origin</dt><dd><code>{sealedOrigin(p.url)}</code></dd></div>}
        {p.url && <div><dt>URL</dt><dd><code>{p.url}</code></dd></div>}
        {p.targetSelector && <div><dt>Target control</dt><dd><code>{p.targetSelector}</code></dd></div>}
        {p.hostId && <div><dt>Host ID</dt><dd><code>{p.hostId}</code></dd></div>}
        {p.profileId && <div><dt>Profile ID</dt><dd><code>{p.profileId}</code></dd></div>}
        {p.domHash && <div><dt>Bound domHash</dt><dd><code title={p.domHash}>{shortHash(p.domHash)}</code></dd></div>}
        {p.observationRunId && <div><dt>Observation run</dt><dd><code>{p.observationRunId}</code></dd></div>}
        {p.formValues && Object.keys(p.formValues).length > 0 && redactedEntries(p.formValues).map(([k, v]) => <div key={k}><dt>Field · {k}</dt><dd>{v}</dd></div>)}
      </dl>
    </div>}
    {(step.tool === "browser.inspect" || step.tool === "browser.submit") && step.outcome && <p className="chat-step-meta">
      {typeof step.outcome.profileId === "string" && <>Profile: <code>{step.outcome.profileId}</code></>}
      {typeof step.outcome.preDomHash === "string" && typeof step.outcome.postDomHash === "string"
        ? <> · Hash: <code>{step.outcome.preDomHash.slice(0, 8)}</code> → <code>{step.outcome.postDomHash.slice(0, 8)}</code></>
        : typeof step.outcome.domHash === "string" && <> · Hash: <code>{step.outcome.domHash.slice(0, 12)}</code></>}
      {step.outcome.readBackVerified === true && <> · Read-back verified</>}
      {typeof step.outcome.statusText === "string" && step.outcome.statusText && <> · {step.outcome.statusText}</>}
      {typeof step.outcome.blockedRequests === "number" && step.outcome.blockedRequests > 0 && <> · Blocked: {step.outcome.blockedRequests}</>}
      {(step.outcome.takeoverRequired === true || step.state === "owner_takeover_required") && <> · Stopped at takeover gate{typeof step.outcome.takeoverReason === "string" && step.outcome.takeoverReason ? ` (${step.outcome.takeoverReason.replaceAll("_", " ")})` : ""}</>}
    </p>}
    {summary && <p className="chat-step-meta">{summary}</p>}
    {typeof step.outcome?.nextStep === "string" && step.outcome.nextStep && <p className="chat-step-meta">{step.outcome.nextStep}</p>}
    {err && <p className="form-error">{err}</p>}
    {url && <p className="chat-step-meta"><a href={url}>Open result</a></p>}
    {step.tool === "coding.run" && <CodingPatch run={step}/>}
  </li>;
}

export function ActionReview({title,state,steps,version,expires,body,controls,unavailable,chat=false,standalone=false}:{
  title:string;state:string;steps:ReviewedStep[];version:number;expires?:string;body?:ReactNode;
  controls?:ReactNode;unavailable?:boolean;chat?:boolean;standalone?:boolean;
}) {
  const [tab,setTab]=useState<"details"|"log"|"files">("details");
  const approval = state==="approval"||state==="awaiting_approval";
  const coding = steps.length>0&&steps.every(step=>step.tool==="coding.run");
  const actor = steps[0]?.events?.find(event=>event.stage==="queued")?.data.actor;
  const approvedBy = actor==="policy"?"Approved automatically":actor==="user"?"Approved by you":null;
  const stepStatus = (step:ReviewedStep) => {
    if (!approval && (step.tool==="browser.inspect"||step.tool==="browser.submit") && step.state==="waiting" && step.outcome?.takeoverRequired===true) return "Owner takeover required";
    return actionStatus(!approval&&step.workflow_step&&step.state==="approval"?"planned":step.state, step.tool);
  };
  const headerTakeover = steps.length===1 && (steps[0].tool==="browser.inspect"||steps[0].tool==="browser.submit") && (state==="owner_takeover_required" || (state==="waiting" && steps[0].outcome?.takeoverRequired===true));
  const headerStatus = unavailable ? "Unavailable" : headerTakeover ? "Owner takeover required" : actionStatus(state, steps.length===1?steps[0].tool:undefined);
  if (chat) {
    return <article className="stack chat-review" aria-label="Action review">
      <div className="chat-review-head">
        <span role="status" className={"pill state-"+state}>{headerStatus}</span>
        {version>1 && <small>Version {version}</small>}
        {approvedBy && <small>{approvedBy}</small>}
        {approval && expires && <small>Approve by {date(expires,true)}</small>}
      </div>
      {body}
      <ol className="chat-steps">{steps.map(step=><ChatStepRow key={step.id} step={step} approval={approval}/>)}</ol>
      {approval&&<p className="muted review-footer-note">Nothing runs without your approval.</p>}
      {controls && <div className="inline chat-decisions">{controls}</div>}
    </article>;
  }
  const recovering=["waiting","uncertain","failed","partially_completed","owner_takeover_required"].includes(state);
  const events=steps.flatMap(step=>(step.events??[]).map(event=>({...event,step}))).sort((a,b)=>a.created_at.localeCompare(b.created_at));
  const latestPhase=(step:ReviewedStep)=>{
    if(step.tool!=="coding.run"||!["queued","executing","running","cancelling"].includes(runState(step)))return undefined;
    const phase=step.events?.findLast(event=>event.stage==="provider"&&typeof event.data.phase==="string")?.data.phase;
    return step.phase??(typeof phase==="string"?phase:undefined);
  };
  const fileSteps=steps.filter(step=>step.payload.file||step.tool==="coding.run");
  return <article className={"stack workflow-review"+(standalone?" run-review-page":" flat-section")} aria-label="Action review">
    <div className="run-overview stack">
    <div className="review-heading"><div><h3>{title}</h3>{(version>1||approval&&expires)&&<small>
      {version>1&&"Version "+version}{approval&&expires&&(version>1?" · ":"")+"Approve by "+date(expires,true)}
    </small>}</div>
      <span role="status" className={"pill state-"+state}>{headerStatus}</span>
    </div>
    {approvedBy && <p className="muted">{approvedBy}</p>}
    {standalone&&recovering&&<section className="run-recovery-note stack" aria-label="Run recovery">
      <h4>{headerTakeover?"Owner takeover required":state==="waiting"||state==="uncertain"?"Outcome needs verification":"Run needs attention"}</h4>
      <p>{headerTakeover?"Complete the verification or sign-in gate directly in the browser. Re-inspect / Resume starts a fresh read-only inspection without replaying any submission.":state==="waiting"||state==="uncertain"?"Check the original result before repeating an action.":"Inspect the failed steps and verified results before continuing."}</p>
      {steps.filter(step=>["failed","uncertain","waiting","owner_takeover_required"].includes(step.state)).map(step=><p key={step.id}>
        {destination(step)}{typeof step.outcome?.error==="string"&&" · "+step.outcome.error}
      </p>)}
    </section>}
    {body&&<div className="review-context">{body}</div>}
    {(standalone||steps.length>1)&&<div className="review-order">
      <h4>{coding?"Coding steps":"Changes in order"}</h4>
      <ol>{standalone&&<li>Plan</li>}{steps.map(step=><li key={step.id}>{destination(step)}{!approval&&step.state&&<> · <strong>{latestPhase(step)??stepStatus(step)}</strong></>}</li>)}{standalone&&approval&&<li>Approval checkpoint</li>}</ol>
    </div>}
    </div>
    <div className={standalone?"run-inspector stack":"stack"}>
      {standalone&&<div className="tabs memory-views" role="group" aria-label="Run inspector">
        <Button variant="ghost" aria-pressed={tab==="details"} onClick={()=>setTab("details")}>{approval?"Approval":"Details"}</Button>
        <Button variant="ghost" aria-pressed={tab==="log"} onClick={()=>setTab("log")}>Log</Button>
        <Button variant="ghost" aria-pressed={tab==="files"} onClick={()=>setTab("files")}>Files</Button>
      </div>}
      {standalone&&tab==="log"&&<section className="stack" aria-label="Run log">
        {events.length?<ol className="run-event-list">{events.map(event=><li key={event.step.id+"-"+event.id}>
          <small><time dateTime={typeof event.data.at==="string"?event.data.at:event.created_at}>{date(typeof event.data.at==="string"?event.data.at:event.created_at,true)}</time></small>
          <p><strong>{typeof event.data.phase==="string"?event.data.phase:pretty(event.stage)+" · "+actionLabel(event.step.tool)}</strong></p>
          {typeof event.data.summary==="string"&&<p>{event.data.summary}</p>}
          {Object.keys(event.data??{}).length>0&&<Disclosure label="Technical details"><pre className="preline">{JSON.stringify(event.data,null,2)}</pre></Disclosure>}
        </li>)}</ol>:<p className="muted">No run events recorded.</p>}
      </section>}
      {standalone&&tab==="files"&&<section className="stack" aria-label="Run files">
        {fileSteps.length?fileSteps.map(step=><div className="stack" key={step.id}>
          <h4>{destination(step)}</h4>
          {step.payload.file?.diff&&<pre className="review-diff">{step.payload.file.diff}</pre>}
          {step.tool==="coding.run"&&<CodingPatch run={step}/>}
        </div>):<p className="muted">This run has no file actions.</p>}
      </section>}
    <div className="stack review-payload" hidden={standalone&&tab!=="details"}>{standalone&&<h4>{approval?"Approval checkpoint":"Step details"}</h4>}{steps.map(step=><section key={step.id} className="review-step stack">
      <h4>{actionLabel(step.tool)}{!approval&&step.state&&" · "+stepStatus(step)}</h4>
      <div className="stack">
        {step.account&&<p className="muted">Account · {step.account}</p>}
        {step.payload.file&&<><p className="preline">{step.payload.file.displayPath??step.payload.file.path}{(step.payload.file.displayDestination||step.payload.file.destination)&&" → "+(step.payload.file.displayDestination||step.payload.file.destination)}</p>
          <p>{step.payload.file.consequence}</p>
          {step.payload.file.diff&&<pre className="review-diff" aria-label="Proposed file changes">{step.payload.file.diff.split("\n").map((line,i)=><span key={i} className={line.startsWith("+")?"diff-add":line.startsWith("-")?"diff-remove":undefined}>{line}{"\n"}</span>)}</pre>}
          {step.payload.body!==undefined&&<Disclosure label="Full proposed file"><pre className="preline">{step.payload.body}</pre></Disclosure>}
        </>}
        {step.tool==="email.draft"&&<p>Gmail will save this message as a draft.</p>}
        <dl className="payload">
          {(step.tool==="browser.submit"||step.tool==="browser.inspect")&&sealedOrigin(step.payload.url)&&<div>
            <dt>Origin</dt><dd><code>{sealedOrigin(step.payload.url)}</code></dd>
          </div>}
          {Object.entries(step.payload).filter(([key])=>Object.hasOwn(fieldLabels,key)&&!(step.payload.file&&key==="body")&&key!=="formValues").map(([key,value])=><div key={key}>
            <dt>{key==="body"?(step.tool==="email.draft"?"Full draft":step.tool==="calendar.create"||step.tool==="calendar.update"||step.tool==="github.issue"||step.tool==="github.issue.update"?"Description":fieldLabels[key]):fieldLabels[key]}</dt>
            <dd className="preline">{key==="domHash"
              ? <code title={valueText(value)}>{shortHash(valueText(value))}</code>
              : key==="hostId"||key==="profileId"||key==="observationRunId"||key==="targetSelector"||key==="actionHash"
                ? <code>{valueText(value)}</code>
                : key==="status"||key==="intent"?pretty(valueText(value)):valueText(value)}</dd></div>)}
          {step.tool==="browser.submit"&&step.payload.formValues&&Object.keys(step.payload.formValues).length>0&&redactedEntries(step.payload.formValues).map(([k,v])=><div key={"fv-"+k}>
            <dt>Field · {k}</dt><dd className="preline">{v}</dd>
          </div>)}
          {(step.tool==="calendar.create"||step.tool==="calendar.update"||step.tool==="calendar.delete")&&<>
            <div><dt>Calendar</dt><dd>{!step.payload.calendar||step.payload.calendar==="primary"?"Primary calendar":step.payload.calendar}</dd></div>
            {step.payload.start&&<div><dt>Starts</dt><dd><time dateTime={step.payload.start}>{calendarTime(step.payload.start,step.payload.timezone)}</time></dd></div>}
            {step.payload.end&&<div><dt>Ends</dt><dd><time dateTime={step.payload.end}>{calendarTime(step.payload.end,step.payload.timezone)}</time></dd></div>}
            {(step.tool==="calendar.create"||step.tool==="calendar.update")&&<>
              <div><dt>Attendees</dt><dd>{step.payload.attendees?.join(", ")||"None"}</dd></div>
              <div><dt>Notifications</dt><dd>{step.payload.attendees?.length?"Google Calendar will notify the listed attendees.":"No attendee notifications"}</dd></div>
            </>}
            {(step.tool==="calendar.delete"||step.tool==="calendar.update")&&step.payload.eventId&&<div><dt>Event ID</dt><dd><code>{step.payload.eventId}</code></dd></div>}
          </>}
        </dl>
        {step.payload.thread&&<p>Gmail will place this message in the <a href={safeLink("https://mail.google.com/mail/u/"+encodeURIComponent(step.account||"0")+"/#all/"+encodeURIComponent(step.payload.thread))}>original conversation</a>.</p>}
        {step.payload.base&&<p className="preline">Code version · <code>{step.payload.base}</code></p>}
        {step.started_at&&<p>Started {date(step.started_at,true)}{step.finished_at&&" · Updated "+date(step.finished_at,true)}</p>}
        {approval&&step.tool==="browser.submit"&&<p className="muted review-footer-note">Manual approval is required in Ask, Local, and Full modes. Nothing runs without your approval.</p>}
        <ActionOutcome step={step}/>
        {step.tool==="coding.run"&&<CodingPatch run={step}/>}
      </div>
    </section>)}</div>
    {controls&&<div className="inline workflow-decisions" hidden={standalone&&tab!=="details"&&!recovering}>{controls}</div>}
    </div>
  </article>;
}

function ActionOutcome({step}:{step:ReviewedStep}) {
  const outcome=step.outcome;
  if(!outcome)return null;
  const confirmation=outcome.simulation===true?"Demo action verified.":step.tool.startsWith("file.")?"File change confirmed.":confirmations[step.tool];
  const url=typeof outcome.url==="string"?safeLink(outcome.url):undefined;
  const fields=Object.entries(outcome).filter(([key,value])=>Object.hasOwn(outcomeLabels,key)&&
    (typeof value==="string"&&value||Array.isArray(value)&&value.length&&value.every(item=>typeof item==="string")||
      (key==="submittedFields"&&value&&typeof value==="object"&&!Array.isArray(value)&&Object.keys(value).length>0)));
  if(!url&&!fields.length)return null;
  return <div className="stack"><h4>Outcome</h4>
    {!!fields.length&&<dl className="payload">{fields.map(([key,value])=><div key={key}>
      <dt>{outcomeLabels[key]}</dt>
      <dd className="preline">{key==="verification"&&confirmation?confirmation:
        key==="submittedFields"&&value&&typeof value==="object"&&!Array.isArray(value)
          ? redactedEntries(value as Record<string,unknown>).map(([k,v])=>`${k}: ${v}`).join("\n")
          : valueText(value)}</dd>
    </div>)}</dl>}
    {url&&<a href={url}>Open result</a>}
  </div>;
}

function destination(step:ReviewedStep) {
  const p=step.payload;
  if(p.file)return actionLabel(step.tool)+" · "+(p.file.displayPath??p.file.path);
  if(step.tool==="calendar.create"||step.tool==="calendar.update"||step.tool==="calendar.delete")return actionLabel(step.tool)+" · "+(p.title??"Calendar");
  if(p.repository)return actionLabel(step.tool)+" · "+p.repository+(p.number?" #"+p.number:"");
  if(p.to)return actionLabel(step.tool)+" · "+p.to;
  return actionLabel(step.tool);
}

function CodingPatch({run}:{run:Run}) {
  const diff=typeof run.outcome?.diff==="string"?run.outcome.diff:"";
  if(!diff)return null;
  // Older runners cut the string at 500,000 characters without recording completeness.
  const incomplete=diff.length>=500000;
  return <Disclosure label="Suggested code changes">
    <pre className="review-diff">{diff}</pre>
    {incomplete?<p className="muted">These changes may be incomplete. Try a smaller coding task to download the result.</p>:
      <Button variant="outline" onClick={()=>{
        const href=URL.createObjectURL(new Blob([diff],{type:"text/x-diff"}));
        const link=document.createElement("a");link.href=href;link.download="continuum-"+run.id+".patch";link.click();setTimeout(()=>URL.revokeObjectURL(href),1000);
      }}>Download patch</Button>}
  </Disclosure>;
}

export function RunReview({id,publish,applyPatch,chat=false,standalone=false}:{id:string;publish?:()=>void;applyPatch?:()=>void;chat?:boolean;standalone?:boolean}) {
  const [error,setError]=useState(""),[busy,setBusy]=useState(false),[freshObsRun,setFreshObsRun]=useState(""),[reconcileRun,setReconcileRun]=useState("");
  const q=useQuery({queryKey:["run",id],queryFn:()=>api<Run>("runs/"+id),refetchInterval:1800});
  const client=useQueryClient();
  const run=q.data;
  const state=run?runState(run):"";
  const takeoverPaused = Boolean(run && (state==="owner_takeover_required" || (state==="waiting" && (run.tool==="browser.inspect"||run.tool==="browser.submit") && run.outcome?.takeoverRequired===true)));
  const linkedFreshObsRun = freshObsRun || (typeof run?.outcome?.freshObservationRunId==="string" ? run.outcome.freshObservationRunId : "");
  const linkedReconcileRun = reconcileRun || (typeof run?.outcome?.reconciliationRunId==="string" ? run.outcome.reconciliationRunId : "");
  async function decide(decision:string) {
    setBusy(true);setError("");
    try {
      const res=await api<{state?:string;freshObservationRunId?:string;reconciliationRunId?:string}>("runs/"+id+"/"+decision,"POST",{hash:run?.payload_hash});
      if(res?.freshObservationRunId)setFreshObsRun(res.freshObservationRunId);
      if(res?.reconciliationRunId)setReconcileRun(res.reconciliationRunId);
      await invalidateRuns(client, id);
    }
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
        {takeoverPaused&&<>
          <Button disabled={busy} onClick={()=>void decide("resume")}>Re-inspect / Resume</Button>
          <Button variant="outline" disabled={busy} onClick={()=>void decide("cancel")}>Cancel</Button>
          <small>Re-inspect / Resume runs a fresh read-only check instead of replaying a submit. Any later submission needs a fresh proposal and approval.</small>
        </>}
        {run.can_reconcile&&<Button variant="outline" disabled={busy} onClick={()=>void decide("reconcile")}>Check outcome</Button>}
        {(run.state==="queued"||run.state==="executing"&&(run.tool==="coding.run"||run.tool==="coding.apply"||run.tool==="browser.inspect"||run.tool==="browser.submit"))&&<Button variant="outline" disabled={busy} onClick={()=>void decide("cancel")}>Cancel run</Button>}
        {run.tool==="coding.run"&&run.state==="observed"&&publish&&<Button variant="outline" onClick={publish}>Propose GitHub comment</Button>}
        {run.tool==="coding.run"&&run.state==="observed"&&run.payload.intent==="coding"&&typeof run.outcome?.diff==="string"&&run.outcome.diff.length>0&&run.outcome.diff.length<500000&&applyPatch&&<Button variant="outline" onClick={applyPatch}>Prepare patch apply</Button>}
      </>}
    />}
    {run&&(run.tool==="browser.submit"||run.tool==="browser.inspect")&&(state==="queued"||state==="executing")&&<p className="muted" role="status">Pending execution and read-back verification before confirming the outcome.</p>}
    {linkedFreshObsRun&&linkedFreshObsRun!==id&&<div className="stack">
      <p className="muted">Fresh observation started: <a href={`/?view=agent&kind=run&action=${encodeURIComponent(linkedFreshObsRun)}`}>Open inspection run</a></p>
      <RunReview id={linkedFreshObsRun} chat={chat}/>
    </div>}
    {linkedReconcileRun&&linkedReconcileRun!==id&&<div className="stack">
      <p className="muted">Read-only outcome check started: <a href={`/?view=agent&kind=run&action=${encodeURIComponent(linkedReconcileRun)}`}>Open outcome check run</a></p>
      <RunReview id={linkedReconcileRun} chat={chat}/>
    </div>}
    {state==="uncertain"&&run&&!run.can_reconcile&&["gmail","calendar","github"].includes(run.provider??"")&&<p className="muted">Check the original account before making another request.</p>}
    {state==="uncertain"&&run&&!run.can_reconcile&&(run.tool==="coding.run"||run.tool==="coding.apply")&&<p className="muted">Inspect the runner receipt or repository state before making another request.</p>}
    {state==="uncertain"&&run&&(run.tool==="browser.submit"||run.tool==="browser.inspect")&&<p className="muted">Browser outcome is uncertain. Verify the target page before submitting again — do not blindly retry.</p>}
  </div>;
}
