"use client";

import { useId, useState, type FormEvent, type ReactNode } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Choices, Disclosure } from "../components/choices";
import { Button, Input } from "../components/ui";
import { api, date, type Action } from "./api";
import { invalidateProactive } from "./query-keys";

const providers = {
  gmail: "Gmail", github: "GitHub", calendar: "Google Calendar", files: "Local files", tasks: "Confirmed commitments",
};
export type MonitoringProvider = keyof typeof providers;
type Provider = MonitoringProvider;
export type MonitoringConfig = {
  enabled: boolean; sources: Provider[]; minutes: number; quietStart: string; quietEnd: string;
  dailyLimit: number; confidence: number; mode: "observe" | "prepare"; proposalLimit: number; perScanLimit:number; attemptLimit:number; prepare: boolean; notifications: boolean;
  observationTrial?: boolean; observationBatch?: number; personalizeHome?: boolean;
};
type Suggestion = {
  id: string; title: string; provider: Provider; reason: keyof typeof reasons; classification: "confirmed" | "likely" | "informational";
  confidence: number; due_at?: string; task?: string; task_status?: string; accepted_at?: string;
  source?: string; related?: string; workflow?: string; project: string; file_path?: string;
  observation_trial?: boolean; trial_feedback?: string; prior_schedule?: string; feedback_revision?: string | null;
  ranking_reason?: string; baseline_rank?: number;
};
export type Briefing = {
  mode?: "observe" | "prepare"; unhealthy?: boolean;
  enabled: boolean; lastScan?: string; notify: boolean; suggestions: Suggestion[];
};
export type BriefingPlan = {
  suggestion: string; task?: string; source?: string; goal: string; tool: string; payload: Action;
};
const reasons = {
  mail_reply: "An incoming message explicitly requests action.",
  mail_commitment: "A sent message includes a commitment.",
  mail_followup: "A recent request you sent may still need a reply.",
  github_attention: "An open issue or pull request is assigned to you or requests your review.",
  github_blocker: "An assigned issue or review explicitly reports a blocker.",
  calendar_moved: "An upcoming event’s schedule changed.",
  file_blocker: "A project document explicitly marks a blocker.",
  calendar_conflict: "Two upcoming events overlap.",
  calendar_deadline: "An upcoming event is explicitly labeled as a deadline.",
  file_note: "A project document includes a TODO or blocker.",
  task_blocked: "This confirmed commitment is blocked or has an unfinished dependency.",
  task_due: "This confirmed commitment has an upcoming or overdue deadline.",
  task_stalled: "This confirmed commitment has had no status or task update for a week.",
  task_priority: "This confirmed commitment is marked high priority.",
};
const errorMessage = (e: unknown) => e instanceof Error ? e.message : "Could not complete the request.";

export function useBriefing(enabled: boolean) {
  return useQuery({ queryKey: ["briefing"], queryFn: () => api<Briefing>("proactive/briefing"), enabled, refetchInterval: 15000 });
}

function prepareFrom(item: Suggestion): BriefingPlan | undefined {
  const plan = {
    suggestion: item.id, source: item.source,
    task: item.classification === "confirmed" && (item.task_status === "open" || item.task_status === "in_progress" || item.task_status === "waiting" || item.task_status === "awaiting_review") ? item.task : undefined,
  };
  if (item.reason === "mail_reply" || item.reason === "mail_followup") {
    return { ...plan, goal: (item.reason === "mail_followup" ? "Draft a follow-up for " : "Draft a reply for ") + item.title, tool: "email.draft", payload: {} };
  }
  if (item.reason === "file_note" && item.file_path) {
    return { ...plan, goal: "Update " + item.title, tool: "file.edit", payload: { file: { path: item.file_path } } };
  }
  if ((item.reason === "task_due" || item.reason === "calendar_deadline" || item.reason === "mail_commitment") && item.due_at) {
    const deadline = new Date(item.due_at).getTime();
    const start = Math.ceil((Date.now() + 30 * 60000) / (30 * 60000)) * (30 * 60000);
    const end = start + 30 * 60000;
    if (end < deadline) {
      return { ...plan, goal: "Set aside time for " + item.title, tool: "calendar.create",
        payload: { title: "Work on " + item.title, start: new Date(start).toISOString(), end: new Date(end).toISOString() } };
    }
  }
  if (item.reason === "github_attention" && item.project) {
    return { ...plan, goal: "Review follow-up work for " + item.title, tool: "github.issue",
      payload: { repository: item.project } };
  }
  if (!item.source && !plan.task) return;
  return { ...plan, goal: "Follow up on " + item.title, tool: "", payload: {} };
}

export function BriefingGroups({data,error,openTask,prepare,reviewWorkflow,covered,extra,compact=false,askNoticed}:{
  data?:Briefing; error:unknown; openTask:(id:string)=>void; prepare:(plan:BriefingPlan)=>void;
  reviewWorkflow?:(id:string)=>void; covered:{id:string;task?:string}[]; extra?:ReactNode; compact?:boolean; askNoticed?:(question:string,projectName:string)=>void;
}) {
  const client = useQueryClient();
  const [busy, setBusy] = useState("");
  const [feedbackError, setFeedbackError] = useState("");
  const [selected,setSelected]=useState("");
  const [deferredTrials,setDeferredTrials]=useState<string[]>([]);
  async function feedback(id: string, decision: string, revision?: string | null) {
    setBusy(id);
    setFeedbackError("");
    try {
      await api("proactive/suggestions/" + id, "POST", { decision, revision: revision ?? undefined });
      await invalidateProactive(client);
    } catch (e) {
      setFeedbackError(errorMessage(e));
      if (revision) void client.invalidateQueries({queryKey:["briefing"]});
    } finally {
      setBusy("");
    }
  }

  const seen = new Set<string>();
  const items = (data?.suggestions ?? []).filter(item=>{
    if(covered.some(row=>row.id===item.workflow||!!item.task&&row.task===item.task))return false;
    const key=item.task??item.id;
    if(seen.has(key))return false;
    seen.add(key);
    return true;
  });
  function primary(item:Suggestion,full=false) {
    const plan=item.observation_trial||item.workflow||item.classification==="informational"?undefined:prepareFrom(item);
    if(item.workflow&&reviewWorkflow)return <Button variant="outline" onClick={()=>reviewWorkflow(item.workflow!)}>{full?"Review prepared work":"Review"}</Button>;
    if(plan)return <Button variant="outline" onClick={()=>prepare(plan)}>{full?"Plan next action":"Prepare"}</Button>;
    if(item.task)return <Button variant="outline" onClick={()=>openTask(item.task!)}>Open</Button>;
    if(item.source)return <a className="finding-action" href={"/?view=memory&source="+item.source}>Open</a>;
    return askNoticed&&<Button variant="outline" onClick={()=>askNoticed("Tell me more about "+item.title,item.project)}>Ask about this</Button>;
  }
  function details(item:Suggestion) {
    const trial=item.observation_trial;
    const rate=(decision:string)=>feedback(item.id,decision,trial?item.feedback_revision:undefined);
    return <div className="stack">
      <p>{reasons[item.reason]}</p>
      {item.ranking_reason&&<p>{item.ranking_reason}. Usual briefing position {item.baseline_rank}.</p>}
      {trial&&item.project&&<p>Project · {item.project}</p>}
      {item.prior_schedule&&<p>Previous start · {date(item.prior_schedule,true)}</p>}
      <div className="inline">
        {item.source&&<a href={"/?view=memory&source="+item.source}>Inspect source</a>}
        {item.related&&<a href={"/?view=memory&source="+item.related}>Inspect overlapping event</a>}
        {item.task&&<Button variant="ghost" onClick={()=>openTask(item.task!)}>View commitment</Button>}
      </div>
      <div>{primary(item,true)}</div>
      <div className="inline" aria-label={trial?"Observation feedback":"Finding feedback"}>
        {(trial?item.trial_feedback==="useful":!!item.accepted_at)?<span>Marked useful</span>:<Button variant="ghost" disabled={!!busy} onClick={()=>rate(trial?"useful":"accept")}>{!trial&&item.classification==="likely"&&item.task?"Confirm commitment":"Useful"}</Button>}
        <Button variant="ghost" disabled={!!busy} onClick={()=>rate("irrelevant")}>Not useful</Button>
      </div>
      <details className="finding-feedback"><summary>More feedback</summary><div className="stack">
        {!trial&&<Button variant="ghost" disabled={!!busy} onClick={()=>rate("snooze")}>Snooze 24 hours</Button>}
        <Button variant="ghost" disabled={!!busy} onClick={()=>rate("false_positive")}>Incorrect</Button>
        {(trial||item.task)&&<Button variant="ghost" disabled={!!busy} onClick={()=>rate(trial?"resolved":"completed")}>Already resolved</Button>}
        {!trial&&<Button variant="ghost" disabled={!!busy} onClick={()=>rate("dismiss")}>Don’t suggest again</Button>}
      </div></details>
    </div>;
  }
  const selectedItem=items.find(item=>item.id===selected);
  const rowTitle=(item:Suggestion)=><>
    <strong>{item.title}</strong>{item.due_at&&<small> · {item.reason==="calendar_conflict"?"Overlap ":"Due "}{date(item.due_at,true)}</small>}
  </>;
  const list=(informational:boolean)=>{
    const rows=items.filter(item=>(item.classification==="informational")===informational);
    const visible=compact?rows.filter(item=>!deferredTrials.includes(item.id)):rows;
    return <>
      <ul className="briefing-list">{visible.slice(0,compact?3:undefined).map(item=><li key={item.id}>
        {compact?<div className="activity-row-main">
          <div>{rowTitle(item)}<small>{providers[item.provider]}</small></div>
          <div className="inline">{primary(item)}
            <Button variant="ghost" disabled={!!busy} onClick={()=>item.observation_trial?setDeferredTrials(current=>[...current,item.id]):void feedback(item.id,"snooze")}>Not now</Button>
          </div>
        </div>:<button type="button" className="memory-item" aria-pressed={selected===item.id} onClick={()=>setSelected(item.id)}>
          {rowTitle(item)}<small>{providers[item.provider]}</small>
        </button>}
      </li>)}</ul>
      {compact&&rows.length>Math.min(visible.length,3)&&<a className="finding-action" href="/?view=prepare">{rows.length-Math.min(visible.length,3)} more {informational?"updates":"noticed"} →</a>}
    </>;
  };
  const groups=<>    <section className="stack home-group" id="daily-briefing" tabIndex={-1} aria-label="You might want to act">
      <h2>{compact?"Noticed":"You might want to act"}</h2>
      {(error||feedbackError)&&<p className="form-error" role="alert">{feedbackError||errorMessage(error)}</p>}
      {extra}{list(false)}
      {!extra&&!items.some(item=>item.classification!=="informational")&&<p className="muted">No suggested actions right now.</p>}
    </section>
    <section className="stack home-group" aria-label="Worth knowing">
      <h2>{compact?"Resurfaced":"Worth knowing"}</h2>
      {list(true)}
      {!items.some(item=>item.classification==="informational")&&<p className="muted">No updates right now.</p>}
    </section>
  </>;
  return compact?groups:<div className="project-overview prepare-overview">
    <div className="stack">{groups}</div>
    <aside className="project-aside stack" aria-label="Finding details">
      {selectedItem?<><div>
        <p className="eyebrow">{providers[selectedItem.provider]}</p>
        <h2>{selectedItem.title}</h2>
      </div>{details(selectedItem)}</>:<MonitoringSummary data={data}/>}
    </aside>
  </div>;
}

const metricLabels: Record<string, string> = {
  generated: "Suggestions surfaced", accepted: "Suggestions accepted", dismissed: "Suggestions dismissed",
  duplicates: "Duplicate candidates skipped", falsePositives: "False positives reported", workflowsApproved: "Workflows approved",
  workflowsCompleted: "Workflows completed", executionFailures: "Workflow failures or uncertain outcomes",
  modelCalls: "Background model calls", modelTokens: "Background model tokens", averageLatencyMs: "Average scan (ms)",
  scans: "Monitor scans", inspected: "Source revisions inspected",
  trialShown: "Trial observations surfaced", trialUseful: "Trial observations marked useful",
  trialIrrelevant: "Trial observations marked irrelevant", trialIncorrect: "Trial observations marked incorrect",
  trialResolved: "Trial observations marked already resolved", trialScans: "Trial scans", trialInspected: "Trial source revisions inspected",
  trialBytes: "Trial title and body bytes inspected", trialDuplicates: "Trial duplicate candidates skipped",
  trialAverageMs: "Average trial scan (ms)", trialMaxMs: "Slowest trial scan (ms)",
  proposals: "Automatic proposals", proposalsApproved: "Automatic proposals approved",
  proposalsDismissed: "Automatic proposals rejected", averagePlanningMs: "Average preparation (ms)", proposalsPerScan: "Proposals per scan",
};

function ObservationRatings() {
  const client=useQueryClient();
  const [open,setOpen]=useState(false),[page,setPage]=useState(0),[busy,setBusy]=useState(false),[error,setError]=useState("");
  type Rating = {id:string;title:string;provider:Provider;shown_at:string;trial_feedback:string;trial_feedback_at:string|null;rating_revision:string};
  const ratings=useQuery({queryKey:["observation-feedback",page],queryFn:()=>api<Rating[]>("proactive/feedback?offset="+page*50),enabled:open});
  async function rate(item:Rating,decision:string) {
    setBusy(true);setError("");
    try {
      await api("proactive/suggestions/"+item.id,"POST",{decision,ratingRevision:item.rating_revision});
      await Promise.all(["observation-feedback","observation-priority-preview","proactive-metrics","briefing"].map(key=>client.invalidateQueries({queryKey:[key]})));
    } catch (e) {
      setError(errorMessage(e));
      void client.invalidateQueries({queryKey:["observation-feedback"]});
    }
    finally {setBusy(false);}
  }
  return <Disclosure label="Observation ratings" onOpenChange={setOpen}>
    {(error||ratings.error)&&<p role="alert" className="form-error">{error||errorMessage(ratings.error)}</p>}
    {ratings.data?.length===0&&<p className="muted">No ratings on this page.</p>}
    <ul className="history">{ratings.data?.map(item=><li key={item.id}><div className="stack observation-rating">
      <small>Shown {date(item.shown_at,true)} · {item.trial_feedback_at?"Rated "+date(item.trial_feedback_at,true):"Rating date unavailable"}</small>
      <Choices label={item.title||providers[item.provider]+" observation"} value={item.trial_feedback} disabled={busy}
        onChange={value=>void rate(item,value)} options={[["useful","Useful"],["irrelevant","Irrelevant"],["false_positive","Incorrect"],
          ["resolved","Already resolved"],["clear","Clear rating"]]}/>
    </div></li>)}</ul>
    <div className="inline">
      {page>0&&<Button variant="outline" disabled={busy} onClick={()=>setPage(page-1)}>Previous ratings</Button>}
      {ratings.data?.length===50&&<Button variant="outline" disabled={busy} onClick={()=>setPage(page+1)}>Next ratings</Button>}
    </div>
  </Disclosure>;
}

function ObservationPriorityPreview() {
  const [open,setOpen]=useState(false);
  type Rank = {id:string;title:string;baseline:number;contextual:number;personalized:number;explanations:string[]};
  const preview=useQuery({queryKey:["observation-priority-preview"],queryFn:()=>api<Rank[]>("proactive/priority-preview"),enabled:open});
  return <Disclosure label="Preview observation ranking" onOpenChange={setOpen}>
    <p className="muted">Compare the trial order with context and ratings recorded before each observation was shown. Home keeps the trial order.</p>
    {preview.isPending&&<p role="status">Loading comparison…</p>}
    {preview.error&&<p role="alert" className="form-error">{errorMessage(preview.error)}</p>}
    {preview.data?.length===0&&<p>No trial observations are available to compare.</p>}
    {!!preview.data?.length&&<ol className="history">{preview.data.map(item=><li key={item.id}>
      <div><strong>{item.title||"Trial observation"}</strong>
        <p>Trial {item.baseline} · With context {item.contextual} · With ratings {item.personalized}</p>
        <small>{item.explanations.join(" · ")}</small></div>
    </li>)}</ol>}
  </Disclosure>;
}

export function useMonitoringSettings() {
  const client = useQueryClient();
  const config = useQuery({ queryKey: ["proactive-settings"], queryFn: () => api<MonitoringConfig>("proactive/settings") });
  const [updating,setUpdating] = useState<MonitoringConfig>();
  const busy=!!updating;
  const [error, setError] = useState("");
  const [saved, setSaved] = useState(false);
  async function update(next: MonitoringConfig) {
    setUpdating(next);
    setSaved(false);
    setError("");
    try {
      await api("proactive/settings", "PUT", next);
      await invalidateProactive(client, true);
      setSaved(true);
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setUpdating(undefined);
    }
  }
  return {config:updating??config.data,busy,error:error||(config.error&&errorMessage(config.error)),saved,update};
}

export function MonitoringSummary({data}:{data?:Briefing}) {
  const {config,error}=useMonitoringSettings();
  return <section className="settings-inspector stack" aria-label="What Continuum watches">
    <h2>What Continuum watches</h2>
    {error&&<p role="alert">{error}</p>}
    {config&&<dl className="model-usage">
      <div><dt>Monitored sources</dt><dd>{config.sources.map(source=>providers[source]).join(" · ")||"None selected"}</dd></div>
      <div><dt>Scan cadence</dt><dd>{config.enabled?"Every "+config.minutes+" minutes":"Paused"}</dd></div>
      <div><dt>Quiet hours</dt><dd>{config.quietStart&&config.quietEnd?config.quietStart+"–"+config.quietEnd:"None set"}</dd></div>
      <div><dt>Daily limit</dt><dd>{config.dailyLimit} findings</dd></div>
      <div><dt>Last scan</dt><dd>{data?.lastScan?date(data.lastScan,true):"No scan recorded"}</dd></div>
      {data&&<div><dt>Current briefing</dt><dd>{data.suggestions.length} findings</dd></div>}
    </dl>}
    <div className="inline"><a href="/?view=agent&tab=automations">Automations</a><a href="/?view=settings#monitoring">Monitoring settings</a></div>
  </section>;
}

export function ProactiveSettings({embedded=false}:{embedded?:boolean}) {
  const {config:p,busy,error,saved,update}=useMonitoringSettings();
  return <section className="settings-section stack" id="monitoring" aria-label="Proactive assistance">
    <h2>Proactive assistance</h2>
    {error&&<p role="alert" className="form-error">{error}</p>}
    {p&&<>
      <label className="check"><input type="checkbox" role="switch" checked={p.enabled} disabled={busy||!p.sources.length}
        onChange={event=>void update({...p,enabled:event.target.checked})}/> Proactive assistance</label>
      <p className="muted">{p.sources.length?"Continuum can check sources you’ve allowed while the app is closed.":"Allow at least one source before turning on proactive assistance."} <a href={embedded?"/?view=settings#connections":"#connections"}>Manage sources</a></p>
      <Choices label="What Continuum can do" disabled={busy}
        value={p.mode==="prepare"?"prepare":p.prepare||p.observationTrial?"":"observe"}
        options={[["observe","Surface important updates"],["prepare","Surface updates and prepare actions for my review"]]}
        onChange={mode=>void update({...p,mode:mode==="prepare"?"prepare":"observe",prepare:false,observationTrial:false})}/>
      <p className="muted">Actions still require your approval before they run.</p>
      <label className="check"><input type="checkbox" checked={!!p.personalizeHome} disabled={busy}
        onChange={event=>void update({...p,personalizeHome:event.target.checked})}/> Use my ratings to rank routine Home suggestions</label>
      {p.observationTrial&&<p>Your observation trial is selected. <a href={embedded?"/?view=settings#advanced":"#advanced"}>Manage it in Advanced</a>.</p>}
      {p.prepare&&<p>Your earlier setting allows Gmail acknowledgment drafts. Choose an option above to change it.</p>}
      {saved&&<p role="status">Assistance settings updated.</p>}
    </>}
  </section>;
}

export function AdvancedMonitoring() {
  const {config:p,busy,error,saved,update}=useMonitoringSettings();
  const [metricsOpen,setMetricsOpen]=useState(false);
  const minutesId=useId();
  const minutesHelpId=useId();
  const metrics=useQuery({queryKey:["proactive-metrics"],queryFn:()=>api<Record<string,number>>("proactive/metrics"),enabled:metricsOpen});
  function saveSchedule(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    if(!p)return;
    const form = new FormData(e.currentTarget);
    void update({
      ...p, minutes: Number(form.get("minutes")),
      quietStart: String(form.get("quietStart")), quietEnd: String(form.get("quietEnd")), dailyLimit: Number(form.get("dailyLimit")),
      confidence: Number(form.get("confidence")), proposalLimit:Number(form.get("proposalLimit")),
      perScanLimit:Number(form.get("perScanLimit")), attemptLimit:Number(form.get("attemptLimit")),
      notifications: form.has("notifications"), observationBatch: Number(form.get("observationBatch")),
    });
  }
  return <section className="settings-section stack" aria-label="Advanced monitoring">
    <h2>Monitoring schedule and limits</h2>
    {error&&<p role="alert" className="form-error">{error}</p>}
    {p&&<>
      <label className="check"><input type="checkbox" checked={!!p.observationTrial} disabled={busy}
        onChange={event=>void update({...p,observationTrial:event.target.checked,mode:event.target.checked?"observe":p.mode,prepare:event.target.checked?false:p.prepare})}/> Run the observation trial</label>
      <form className="stack" onSubmit={saveSchedule}><div className="form-grid">
        <div className="field">
          <label htmlFor={minutesId}>Proactive check interval (minutes)</label>
          <Input id={minutesId} type="number" name="minutes" min={5} max={1440} defaultValue={p.minutes} aria-describedby={minutesHelpId} required/>
          <small id={minutesHelpId} className="muted">Only affects proactive monitoring checks, not background source sync.</small>
        </div>
        <label className="field"><span>Maximum new suggestions per day</span><Input type="number" name="dailyLimit" min={1} max={20} defaultValue={p.dailyLimit} required/></label>
        <label className="field"><span>Maximum proposals per day</span><Input type="number" name="proposalLimit" min={1} max={5} defaultValue={p.proposalLimit} required/></label>
        <label className="field"><span>Maximum source revisions per trial scan</span><Input type="number" name="observationBatch" min={10} max={200} defaultValue={p.observationBatch??100} required/></label>
        <label className="field"><span>Maximum candidates per scan</span><Input type="number" name="perScanLimit" min={1} max={3} defaultValue={p.perScanLimit} required/></label>
        <label className="field"><span>Preparation attempts per candidate</span><Input type="number" name="attemptLimit" min={1} max={3} defaultValue={p.attemptLimit} required/></label>
        <label className="field"><span>Minimum confidence (1–100)</span><Input type="number" name="confidence" min={1} max={100} defaultValue={p.confidence} required/></label>
        <label className="field"><span>Quiet hours start</span><Input type="time" name="quietStart" defaultValue={p.quietStart}/></label>
        <label className="field"><span>Quiet hours end</span><Input type="time" name="quietEnd" defaultValue={p.quietEnd}/></label>
      </div>
      <p className="muted">Quiet hours use the workspace time zone. Clear both times to disable quiet hours.</p>

      <label className="check"><input type="checkbox" name="notifications" defaultChecked={p.notifications}/> Show an in-app notification for new suggestions</label>
      <Button type="submit" disabled={busy}>Apply schedule and limits</Button>
      </form>
      {saved && <p role="status">Monitoring settings updated.</p>}
    </>}
    <ObservationRatings/>
    <ObservationPriorityPreview/>
    <Disclosure label="Private feedback and processing metrics" onOpenChange={setMetricsOpen}>
      {metrics.isError&&<p role="alert" className="form-error">{errorMessage(metrics.error)}</p>}
      {metricsOpen&&metrics.isPending&&<p>Loading metrics…</p>}
      {metrics.data&&<dl className="payload">{Object.entries(metricLabels).map(([key,label])=><div key={key}><dt>{label}</dt><dd>{metrics.data![key]?.toLocaleString(undefined,{maximumFractionDigits:2})}</dd></div>)}</dl>}
    </Disclosure>
  </section>;
}
