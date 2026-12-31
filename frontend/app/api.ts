export class ApiError extends Error {
  constructor(public status:number,message:string,public code?:string){super(message);}
}
export async function api<T>(path:string, method="GET", value?:unknown):Promise<T>{
  const response = await fetch("/api/"+path,{
    method,
    headers:value === undefined || value instanceof Blob ? undefined : {"Content-Type":"application/json"},
    body:value === undefined || value instanceof Blob ? value as Blob | undefined : JSON.stringify(value),
  });
  const data = await response.json().catch(()=>null);
  if(!response.ok)throw new ApiError(response.status,data?.error ?? "Continuum is unavailable",data?.code);
  return data as T;
}

import { generatedTools } from "./tool-specs.generated";

export const statuses = ["suggested","open","in_progress","waiting","awaiting_review","blocked","completed","dismissed"];
export const kinds=["general","communication","scheduling","coding","review","triage"];
export const tools: Record<string,string> = generatedTools;
export type View = "home" | "threads" | "prepare" | "loops" | "memory" | "agent" | "coding" | "connections" | "settings";
export type Task = {id:string;title:string;activity_title?:string;description:string;origin:string;kind:string;project:string;status:string;priority:number;confidence:number;due_at?:string;updated_at:string};
export type Source = {id:string;title:string;body:string;url:string;kind:string;provider?:string;occurred_at:string;evidence?:{text:string;category:string}[]};
export type TaskDetail = Task & {evidence:Source[];workflows:{id:string;goal:string;state:string}[];dependencies:Pick<Task,"id"|"title"|"status">[];review_evidence:Source[];related:Pick<Task,"id"|"title"|"status"|"origin">[];history:{id:number;status:string;reason:string;created_at:string}[]};
export type Summary = {open:number;waiting:number;approval:number;done:number;demo:boolean;hasSources:boolean};
export type FileAction = {path:string;destination?:string;displayPath?:string;displayDestination?:string;diff?:string;consequence?:string};
export type Action = {file?:FileAction;status?:string;title?:string;subject?:string;body?:string;to?:string;thread?:string;eventId?:string;start?:string;end?:string;timezone?:string;calendar?:string;attendees?:string[];repository?:string;number?:string;prompt?:string;agent?:string;model?:string;wireModel?:string;fallbackAgent?:string;fallbackModel?:string;projectContext?:string;intent?:string;base?:string;minutes?:number;sourceRunId?:string;artifactDigest?:string;artifactBytes?:number;artifactFiles?:string[];url?:string;hostId?:string;profileId?:string;observationRunId?:string;domHash?:string;targetSelector?:string;formValues?:Record<string,string>;actionHash?:string};
export type ActivityGroup = "approval"|"running"|"attention"|"history";
export type AssistantThread = {id:string;title:string;project?:string|null;project_name?:string|null;created_at?:string;updated_at?:string;turn_count?:number};
export type Run = {id:string;title?:string;activity_group?:ActivityGroup;phase?:string|null;task?:string;account?:string;started_at?:string;completed_at?:string;tool:string;payload:Action;payload_hash:string;provider?:string;state:string;created_at:string;execute_until:string;provider_ref:string;can_reconcile?:boolean;outcome?:Record<string,unknown>;has_outcome?:boolean;events?:{id:number;stage:string;data:Record<string,unknown>;created_at:string}[]};
export type Memory = {id:string;source?:string;source_title?:string;url?:string;statement:string;provenance:string;confidence:number;category:string;created_at:string;occurred_at?:string;invalidated_at?:string;resolution?:string;fact_type?:string;fact_project?:string;fact_topic?:string;owner_confirmed?:boolean};
export type Connection = {id:string;provider:string;account:string;scopes:string;status:string;last_sync?:string;error:string;sync_warning?:string;sync_state?:"syncing"|"retrying"|"queued"|"scheduled";sync_at?:string;sync_attempts?:number;backfill_pending?:boolean;indexed_count?:number;initial_indexing?:boolean;needs_reconnect?:boolean;config:{selected?:string[];exclude?:string[];historyDays?:number;writeFolders?:Record<string,boolean>;hostSync?:boolean}};
export type Settings = {timezone:string;inference:string;model:string;embeddingModel:string;retentionDays:number;syncMinutes:number;dailyCents:number;codingProvider:string;codingMinutes:number;approvalPolicy?:"ask"|"local"|"full";weekdayHours?:{start:string;end:string}};
export const date = (v?:string, withTime=false) => v ? new Intl.DateTimeFormat(undefined, withTime ? {dateStyle:"medium",timeStyle:"short"} : {month:"short",day:"numeric"}).format(new Date(v)) : "—";
export const pretty = (v:string) => v.replaceAll("_"," ").replace(/^./,x=>x.toUpperCase());
export function safeLink(value?:string) {
  if (!value) return;
  if (/^\/\?view=memory&(?:source|conversation)=[a-f0-9-]{36}$/.test(value)) return value;
  try {const u = new URL(value); if(u.protocol==="https:" && ["github.com","mail.google.com","www.google.com","calendar.google.com"].includes(u.hostname)) return u.toString();} catch {}
}

export function actionStatus(state:string, tool?:string) {
  if (state === "observed" && tool === "browser.inspect") return "Inspected";
  if (state === "verified" && tool === "browser.submit") return "Submitted & verified";
  return ({
    planned:"Prepared", pending:"Prepared", approval:"Waiting for approval", awaiting_approval:"Waiting for approval",
    queued:"Running", executing:"Running", running:"Running", verified:"Verified",
    completed:"Complete", reports_ready:"Reports ready", observed:"Awaiting review", partially_completed:"Partially complete",
    waiting:"Awaiting check", uncertain:"Awaiting check", failed:"Needs attention",
    owner_takeover_required:"Owner takeover required",
    cancelling:"Stopping",
  } as Record<string,string>)[state] ?? pretty(state);
}

export function runState(run:Run) {
  if(run.state==="approval"&&Date.parse(run.execute_until)<=Date.now())return "expired";
  const hasOutcome=run.has_outcome??(Object.keys(run.outcome??{}).length>0);
  if(run.state==="cancelled"&&(run.tool==="coding.run"||run.tool==="coding.apply")&&run.started_at&&(run.activity_group?run.activity_group==="running":!hasOutcome))return "cancelling";
  return run.state;
}
