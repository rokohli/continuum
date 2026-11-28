"use client";

import { useState, type FormEvent, type ReactNode } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Button, Input } from "../components/ui";
import { api, date, type Action } from "./api";

const providers = {
  gmail: "Gmail", github: "GitHub", calendar: "Google Calendar", files: "Local files", tasks: "Confirmed Open Loops",
};
type Provider = keyof typeof providers;
type Config = {
  enabled: boolean; sources: Provider[]; minutes: number; quietStart: string; quietEnd: string;
  dailyLimit: number; confidence: number; mode: "observe" | "prepare"; proposalLimit: number; perScanLimit:number; attemptLimit:number; prepare: boolean; notifications: boolean;
};
type Suggestion = {
  id: string; title: string; provider: Provider; reason: keyof typeof reasons; classification: "confirmed" | "likely" | "informational";
  confidence: number; due_at?: string; task?: string; task_status?: string; accepted_at?: string;
  source?: string; related?: string; workflow?: string; project: string; file_path?: string;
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
  calendar_conflict: "Two upcoming events overlap.",
  calendar_deadline: "An upcoming event is explicitly labeled as a deadline.",
  file_note: "A project document includes a TODO or blocker.",
  task_blocked: "This confirmed Open Loop is blocked or has an unfinished dependency.",
  task_due: "This confirmed Open Loop has an upcoming or overdue deadline.",
  task_stalled: "This confirmed Open Loop has had no status or task update for a week.",
  task_priority: "This confirmed Open Loop is marked high priority.",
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

export function DailyBriefing({ data, error, openTask, prepare, icon }: {
  data?: Briefing; error: unknown; openTask: (id: string) => void;
  prepare: (plan: BriefingPlan) => void; icon: ReactNode;
}) {
  const client = useQueryClient();
  const [busy, setBusy] = useState("");
  const [feedbackError, setFeedbackError] = useState("");
  async function feedback(id: string, decision: string) {
    setBusy(id);
    setFeedbackError("");
    try {
      await api("proactive/suggestions/" + id, "POST", { decision });
      await client.invalidateQueries();
    } catch (e) {
      setFeedbackError(errorMessage(e));
    } finally {
      setBusy("");
    }
  }

  const items = (data?.suggestions ?? []).filter(item => !item.workflow && !(item.classification==="likely" && item.task && item.task_status==="suggested"));
  return <section className="panel assistant-card" id="daily-briefing" tabIndex={-1} aria-label="Daily briefing">
    <h2>{icon}Daily briefing</h2>
    {(error || feedbackError) && <p className="form-error" role="alert">{feedbackError || errorMessage(error)}</p>}
    {data && !data.enabled && <p className="muted">Proactive monitoring is off.</p>}
    {data?.enabled && !data.lastScan && <p className="muted">Waiting for the first monitor scan.</p>}
    {data?.enabled && data.lastScan && !items.length && <p>No new work needs your attention.</p>}
    {!!items.length && <ul className="briefing-list stack">{items.map(item => {
      const plan = prepareFrom(item);
      return <li key={item.id} className="stack">
        <details>
          <summary><strong>{item.title}</strong>{item.due_at && <small> · {item.reason === "calendar_conflict" ? "Overlap " : "Due "}{date(item.due_at, true)}</small>}</summary>
          <div className="stack">
            <p>{reasons[item.reason]}</p>
            <div className="inline">
              {item.source && <a href={"/?view=memory&source=" + item.source}>Inspect source</a>}
              {item.related && <a href={"/?view=memory&source=" + item.related}>Inspect overlapping event</a>}
              {item.task && <Button variant="ghost" onClick={() => openTask(item.task!)}>Inspect Open Loop</Button>}
            </div>
            {plan && <div><Button variant="outline" onClick={() => prepare(plan)}>Plan next action</Button></div>}
            <div className="inline">
              {item.accepted_at ? <span>Marked useful</span> : <Button variant="ghost" disabled={!!busy} onClick={() => feedback(item.id, "accept")}>
                {item.classification === "likely" && item.task ? "Confirm Open Loop" : "Mark useful"}</Button>}
              <Button variant="ghost" disabled={!!busy} onClick={() => feedback(item.id, "snooze")}>Snooze 24 hours</Button>
              <Button variant="ghost" disabled={!!busy} onClick={() => feedback(item.id, "irrelevant")}>Not relevant</Button>
              <Button variant="ghost" disabled={!!busy} onClick={() => feedback(item.id, "dismiss")}>Don’t suggest again</Button>
              <Button variant="ghost" disabled={!!busy} onClick={() => feedback(item.id, "false_positive")}>Incorrect</Button>
              {item.task && <Button variant="ghost" disabled={!!busy} onClick={() => feedback(item.id, "completed")}>Already completed</Button>}
            </div>
          </div>
        </details>
      </li>;
    })}</ul>}
  </section>;
}

const metricLabels: Record<string, string> = {
  generated: "Suggestions surfaced", accepted: "Suggestions accepted", dismissed: "Suggestions dismissed",
  duplicates: "Duplicate candidates skipped", falsePositives: "False positives reported", workflowsApproved: "Workflows approved",
  workflowsCompleted: "Workflows completed", executionFailures: "Workflow failures or uncertain outcomes",
  modelCalls: "Background model calls", modelTokens: "Background model tokens", averageLatencyMs: "Average scan (ms)",
  scans: "Monitor scans", inspected: "Source revisions inspected",
  proposals: "Automatic proposals", proposalsApproved: "Automatic proposals approved",
  proposalsDismissed: "Automatic proposals rejected", averagePlanningMs: "Average preparation (ms)", proposalsPerScan: "Proposals per scan",
};

export function ProactiveSettings() {
  const client = useQueryClient();
  const config = useQuery({ queryKey: ["proactive-settings"], queryFn: () => api<Config>("proactive/settings") });
  const metrics = useQuery({ queryKey: ["proactive-metrics"], queryFn: () => api<Record<string, number>>("proactive/metrics") });
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [saved, setSaved] = useState(false);
  const [formVersion,setFormVersion] = useState(0);
  async function update(next: Config) {
    setBusy(true);
    setSaved(false);
    setError("");
    try {
      await api("proactive/settings", "PUT", next);
      await client.invalidateQueries();
      setSaved(true);
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setBusy(false);
    }
  }
  function save(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    const form = new FormData(e.currentTarget);
    void update({
      enabled: form.has("enabled"), sources: form.getAll("sources") as Provider[], minutes: Number(form.get("minutes")),
      quietStart: String(form.get("quietStart")), quietEnd: String(form.get("quietEnd")), dailyLimit: Number(form.get("dailyLimit")),
      confidence: Number(form.get("confidence")), mode: form.get("mode") as Config["mode"], proposalLimit:Number(form.get("proposalLimit")),
      perScanLimit:Number(form.get("perScanLimit")), attemptLimit:Number(form.get("attemptLimit")),
      prepare:false, notifications: form.has("notifications"),
    });
  }
  const p = config.data;
  return <section className="panel stack personal-actions" aria-label="Proactive monitoring">
    <div className="panel-head"><div><h2>Proactive monitoring</h2><p>Monitoring runs with the backend, even with this tab closed. It pauses when the backend stops.</p></div></div>
    {(error || config.error || metrics.error) && <p role="alert" className="form-error">{error || errorMessage(config.error || metrics.error)}</p>}
    {p?.enabled && <div className="inline">
      <Button variant="outline" disabled={busy} onClick={async()=>{await update({...p,enabled:false});setFormVersion(v=>v+1);}}>Pause monitoring</Button>
      {(p.mode==="prepare"||p.prepare)&&<Button variant="outline" disabled={busy} onClick={async()=>{await update({...p,mode:"observe",prepare:false});setFormVersion(v=>v+1);}}>Pause preparation</Button>}
    </div>}
    {p && <form key={formVersion} className="stack" onSubmit={save}>
      <label className="check"><input type="checkbox" name="enabled" defaultChecked={p.enabled}/> Enable proactive monitoring</label>
      <label className="field"><span>Autonomy level</span><select name="mode" defaultValue={p.mode}>
        <option value="observe">Observe</option><option value="prepare">Prepare</option>
      </select></label>
      <p className="muted">Observe builds your briefing. Prepare adds private proposals for review. Changes to files or accounts require your approval.</p>
      {p.prepare&&<p className="muted">Your earlier Gmail acknowledgment setting is active until you save a mode or pause preparation.</p>}
      <fieldset className="stack"><legend>Sources to monitor</legend>
        {Object.entries(providers).map(([id, label]) => <label className="check" key={id}>
          <input type="checkbox" name="sources" value={id} defaultChecked={p.sources.includes(id as Provider)}/>{label}
        </label>)}
      </fieldset>
      <details><summary>Schedule and limits</summary><div className="stack"><div className="form-grid">
        <label className="field"><span>Scan interval (minutes)</span><Input type="number" name="minutes" min={5} max={1440} defaultValue={p.minutes} required/></label>
        <label className="field"><span>Maximum new suggestions per day</span><Input type="number" name="dailyLimit" min={1} max={20} defaultValue={p.dailyLimit} required/></label>
        <label className="field"><span>Maximum proposals per day</span><Input type="number" name="proposalLimit" min={1} max={5} defaultValue={p.proposalLimit} required/></label>
        <label className="field"><span>Maximum candidates per scan</span><Input type="number" name="perScanLimit" min={1} max={3} defaultValue={p.perScanLimit} required/></label>
        <label className="field"><span>Preparation attempts per candidate</span><Input type="number" name="attemptLimit" min={1} max={3} defaultValue={p.attemptLimit} required/></label>
        <label className="field"><span>Minimum confidence (1–100)</span><Input type="number" name="confidence" min={1} max={100} defaultValue={p.confidence} required/></label>
        <label className="field"><span>Quiet hours start</span><Input type="time" name="quietStart" defaultValue={p.quietStart}/></label>
        <label className="field"><span>Quiet hours end</span><Input type="time" name="quietEnd" defaultValue={p.quietEnd}/></label>
      </div>
      <p className="muted">Quiet hours use the workspace time zone. Clear both times to disable quiet hours.</p>

      <label className="check"><input type="checkbox" name="notifications" defaultChecked={p.notifications}/> Show an in-app notification for new suggestions</label>
      </div></details>
      <Button type="submit" disabled={busy}>Save monitoring settings</Button>
      {saved && <p role="status">Monitoring settings saved.</p>}
    </form>}
    {metrics.data && <details><summary>Private feedback and processing metrics</summary>
      <dl className="payload">{Object.entries(metricLabels).map(([key,label]) => <div key={key}><dt>{label}</dt><dd>{metrics.data![key]?.toLocaleString(undefined,{maximumFractionDigits:2})}</dd></div>)}</dl>
    </details>}
  </section>;
}
