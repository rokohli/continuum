"use client";

import { useState, type FormEvent } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Button, Input, Textarea } from "../components/ui";
import { api, date, pretty, safeLink, type Memory, type Source, type Task } from "./api";

type Batch = {
  id: string; provider: string; filename: string; status: string; created_at: string; started_at?: string;
  completed_at?: string; raw_expires?: string; error: string; skipped_files: number; conversations: number; selected: number;
  messages_selected: number; messages_processed: number; memories: number; entities: number; tasks: number;
  duplicates: number; input_tokens: number; output_tokens: number; reserved_cents: number; embedding_operations: number;
  failed_attempts: number; failures: number; extract: boolean; inference: string; model: string;
};
type ImportItem = {
  id: string; title: string; category: string; messages: number; reference_messages: number;
  created_at?: string; updated_at?: string; selected: boolean;
};
type ImportMemory = Memory & {fact_type: string; decision_state: string; resolution?: string; corroboration: number; similar?: string};
type ImportedSource = Source & {conversation_id: string; projects: string[]; metadata: {FilePath?:string; FileSection?:number; FilePage?:number}};
type Message = {
  id: string; body: string; ordinal: number; part: number;
  metadata: {ID: string; Node: string; Parent: string; Role: string; Created?: string; Updated?: string; ContentType: string; ExcludedBranch: boolean; References?: unknown[]; Metadata?: unknown};
};
type Conversation = {title: string; provider: string; current_node: string; created_at?: string; messages: Message[]};
type Project = {id: string; name: string; evidence_count: number; first_discussed?: string};
type Timeline = {
  name: string; first_discussed?: string; known_status?: string;
  events: {source: string; title: string; body: string; url: string; kind: string; occurred_at?: string; memory?: string; statement?: string; fact_type?: string; resolution?: string}[];
  tasks: Pick<Task,"id"|"title"|"status">[];
};

const providerName = (value: string) => value === "chatgpt" ? "ChatGPT" : "Claude";
const message = (error: unknown) => error instanceof Error ? error.message : "Operation failed";
const processing = (status?: string) => status === "queued" || status === "running";

function Problem({error}:{error:unknown}) {
  return error ? <p role="alert" className="form-error">{message(error)}</p> : null;
}

function Pages({page, size, count, setPage}:{page:number; size:number; count:number; setPage:(page:number)=>void}) {
  return <div className="inline">
    <Button variant="outline" disabled={page===0} onClick={()=>setPage(page-1)}>Previous</Button>
    <span>Page {page+1}</span>
    <Button variant="outline" disabled={count<size} onClick={()=>setPage(page+1)}>Next</Button>
  </div>;
}

export function ImportSettings({notify}:{notify:(text:string)=>void}) {
  const client=useQueryClient();
  const [batch,setBatch]=useState("");
  const [mode,setMode]=useState("file");
  const [busy,setBusy]=useState(false);
  const [error,setError]=useState<unknown>();
  const [page,setPage]=useState(0);
  const history=useQuery({queryKey:["imports",page],queryFn:()=>api<Batch[]>("imports?offset="+page*50),refetchInterval:query=>query.state.data?.some(b=>processing(b.status))?3000:false});

  async function preview(event:FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const values=new FormData(event.currentTarget);
    const file=values.get("file");
    const body=mode==="text" ? String(values.get("summary")??"") : file;
    if(typeof body!=="string" && !(body instanceof File && body.size)) return;
    const params=new URLSearchParams({provider:String(values.get("provider")),filename:body instanceof File?body.name:"memory.txt",
      summary:String(mode!=="file"),retain:String(values.get("retain")??0)});
    setBusy(true);setError(undefined);
    try {
      const result=await api<{id:string}>("imports?"+params,"POST",body instanceof File?body:new Blob([body],{type:"text/plain"}));
      setBatch(result.id);setPage(0);await client.invalidateQueries({queryKey:["imports"]});
    } catch(e) {setError(e);} finally {setBusy(false);}
  }

  return <section className="panel below" id="data-memory">
    <div className="panel-head"><div><h2>Data &amp; Memory</h2><p>Import AI conversations and memory summaries.</p></div></div>
    <form className="settings-form stack" onSubmit={preview} aria-label="Preview an AI import">
      <h3>Import</h3>
      <div className="form-grid">
        <label className="field"><span>Provider</span><select name="provider"><option value="chatgpt">ChatGPT</option><option value="claude">Claude</option></select></label>
        <label className="field"><span>Data</span><select aria-label="Data" value={mode} onChange={e=>setMode(e.target.value)}><option value="file">Conversation export</option><option value="summary">Memory summary file</option><option value="text">Paste a memory summary</option></select></label>
        <label className="field"><span>Keep the encrypted original</span><select name="retain"><option value="0">Discard after preview</option><option value="7">7 days</option><option value="30">30 days</option></select></label>
      </div>
      {mode==="text"?<label className="field"><span>Memory summary</span><Textarea name="summary" required maxLength={500000}/></label>:
        <label className="field"><span>{mode==="file"?"Export ZIP or JSON":"Memory summary file"}</span><Input type="file" name="file" required accept={mode==="file"?".zip,.json":".txt,.md,.json"}/></label>}
      <Problem error={error}/>
      <Button type="submit" disabled={busy}>{busy?"Reading export…":"Preview import"}</Button>
    </form>
    {batch&&<ImportBatch key={batch} id={batch} notify={notify} close={()=>setBatch("")}/>}
    <div className="settings-form stack">
      <h3>Import history</h3>
      <Problem error={history.error}/>
      {history.data?.length===0&&<p>No imports yet.</p>}
      <ul className="history">{history.data?.map(b=><li key={b.id}>
        <div><strong>{providerName(b.provider)} · {b.filename}</strong><br/><small>{date(b.created_at,true)} · {pretty(b.status)} · {b.conversations} conversations or summaries · {b.memories} memories · {b.failed_attempts} failed attempts · {b.reserved_cents}¢ estimated</small></div>
        <Button variant="outline" onClick={()=>setBatch(b.id)}>View import</Button>
      </li>)}</ul>
      {(page>0||(history.data?.length??0)>=50)&&<Pages page={page} size={50} count={history.data?.length??0} setPage={setPage}/>}
    </div>
  </section>;
}

function ImportBatch({id,notify,close}:{id:string;notify:(text:string)=>void;close:()=>void}) {
  const client=useQueryClient();
  const [page,setPage]=useState(0),[reviewPage,setReviewPage]=useState(0);
  const [category,setCategory]=useState(""),[all,setAll]=useState(true),[exceptions,setExceptions]=useState<string[]>([]);
  const [busy,setBusy]=useState(false),[review,setReview]=useState(false),[deleting,setDeleting]=useState(false),[reprocess,setReprocess]=useState(false);
  const [inference,setInference]=useState("off"),[error,setError]=useState<unknown>();
  const [editing,setEditing]=useState<ImportMemory>();
  const batch=useQuery({queryKey:["import",id,page,category],queryFn:()=>api<Batch&{items:ImportItem[]}>(`imports/${id}?offset=${page*100}&category=${category}`),
    refetchInterval:query=>processing(query.state.data?.status)?1500:false});
  const memories=useQuery({queryKey:["import-memories",id,reviewPage],queryFn:()=>api<ImportMemory[]>(`imports/${id}/memories?offset=${reviewPage*50}`),enabled:review});
  const b=batch.data;
  const canConfigure=b&&(b.status==="preview"||reprocess);
  const canRetry=b&&["cancelled","failed","paused","pending"].includes(b.status);
  const shownItems=b?.items.filter(item=>b.status==="preview"||item.selected)??[];
  async function mutate(path:string,method:string,body:unknown,success:string) {
    setBusy(true);setError(undefined);
    try {await api(path,method,body);await client.invalidateQueries();notify(success);return true;}
    catch(e){setError(e);return false;}finally{setBusy(false);}
  }
  async function configure(event:FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const data=new FormData(event.currentTarget);
    const action=b?.status==="preview"?"start":canRetry&&!reprocess?"retry":"reprocess";
    const opts={all,category,exclude:exceptions,extract:data.has("extract"),inference,model:String(data.get("model")??""),
      cloudConsent:data.has("cloudConsent"),tokenBudget:Number(data.get("tokenBudget")??0),costBudget:Number(data.get("costBudget")??0)};
    if(await mutate(`imports/${id}/${action}`,"POST",opts,"Import queued")) setReprocess(false);
  }
  return <div className="settings-form stack import-detail">
    <div className="inline"><h3>{b?.filename??"Import details"}</h3><Button variant="ghost" onClick={close}>Close details</Button></div>
    <Problem error={batch.error||error}/>
    {b&&<>
      <p role="status">{providerName(b.provider)} · {pretty(b.status)}{b.error&&" · "+b.error}</p>
      <dl className="import-stats">
        <div><dt>Detected</dt><dd>{b.conversations}</dd></div>
        <div><dt>Messages processed</dt><dd>{b.messages_processed} / {b.messages_selected}</dd></div>
        <div><dt>Memories</dt><dd>{b.memories}</dd></div><div><dt>Entities</dt><dd>{b.entities}</dd></div>
        <div><dt>Potential tasks</dt><dd>{b.tasks}</dd></div><div><dt>Duplicate messages</dt><dd>{b.duplicates}</dd></div>
        <div><dt>Processing failures</dt><dd>{b.failures} excerpts · {b.failed_attempts} attempts</dd></div>
        <div><dt>Input / output tokens</dt><dd>{b.input_tokens} / {b.output_tokens}</dd></div>
        <div><dt>Embedding operations</dt><dd>{b.embedding_operations}</dd></div><div><dt>Estimated cost</dt><dd>{b.reserved_cents}¢</dd></div>
        {b.started_at&&b.completed_at&&<div><dt>Elapsed</dt><dd>{Math.round((Date.parse(b.completed_at)-Date.parse(b.started_at))/1000)}s</dd></div>}
      </dl>
      {processing(b.status)&&b.messages_selected>0&&<progress aria-label="Messages processed" value={b.messages_processed} max={b.messages_selected}/>}
      {b.skipped_files>0&&<p>{b.skipped_files} archive entries were outside the supported formats. Original attachments and binaries are excluded.</p>}
      {b.raw_expires&&<p>Encrypted original retained until {date(b.raw_expires,true)}.</p>}
      <div className="inline">
        <label className="field"><span>Category</span><select value={category} onChange={e=>{setCategory(e.target.value);setPage(0);setExceptions([]);}}>
          <option value="">All data</option><option value="conversation">Conversations</option><option value="summary">Memory summaries</option>
        </select></label>
        {b.status==="preview"&&<label><input type="checkbox" checked={all} onChange={e=>{setAll(e.target.checked);setExceptions([]);}}/> Select all in this category</label>}
      </div>
      <ul className="history">{shownItems.map(item=><li key={item.id}>
        <div>{b.status==="preview"?<label><input type="checkbox" checked={all!==exceptions.includes(item.id)} onChange={()=>setExceptions(prior=>prior.includes(item.id)?prior.filter(key=>key!==item.id):[...prior,item.id])}/> {item.title}</label>:
          <a href={`/?view=memory&conversation=${item.id}`}>{item.title}</a>}
          <br/><small>{pretty(item.category)} · {item.messages} messages · {date(item.created_at,true)}{item.reference_messages>0&&` · ${item.reference_messages} with content references`}</small></div>
      </li>)}</ul>
      {(page>0||b.items.length>=100)&&<Pages page={page} size={100} count={b.items.length} setPage={setPage}/>}
      {canConfigure&&<form className="stack" onSubmit={configure}>
        <label><input name="extract" type="checkbox" defaultChecked={b.extract}/> Extract memories and historical task suggestions</label>
        <div className="form-grid">
          <label className="field"><span>Extraction</span><select value={inference} onChange={e=>setInference(e.target.value)}>
            <option value="off">Local rules</option><option value="ollama">Local Ollama and rules</option><option value="cloud">Cloud model and local rules</option>
          </select></label>
          {inference!=="off"&&<><label className="field"><span>Model override</span><Input name="model" defaultValue={b.model} placeholder="Use settings model"/></label>
            <label className="field"><span>Import token budget (0 for unlimited)</span><Input name="tokenBudget" type="number" min={0} max={1000000000} defaultValue={0}/></label></>}
          {inference==="cloud"&&<label className="field"><span>Import cost budget (cents)</span><Input name="costBudget" type="number" min={1} required/></label>}
        </div>
        {inference==="cloud"&&<label><input name="cloudConsent" type="checkbox" required/> Send selected chat excerpts and preceding turns to the configured cloud model for this import.</label>}
        <Button type="submit" disabled={busy||(!all&&!exceptions.length&&b.status==="preview")}>{b.status==="preview"?"Start import":canRetry?"Resume processing":"Reprocess import"}</Button>
      </form>}
      <div className="inline">
        {processing(b.status)&&<Button variant="outline" disabled={busy} onClick={()=>void mutate(`imports/${id}/cancel`,"POST",undefined,"Import cancelled")}>Cancel processing</Button>}
        {!processing(b.status)&&b.status!=="preview"&&<Button variant="outline" onClick={()=>{setInference(b.inference);setReprocess(value=>!value);}}>{canRetry?"Retry / change model":"Reprocess"}</Button>}
        {b.status!=="preview"&&<Button variant="outline" onClick={()=>setReview(value=>!value)}>{review?"Hide extracted memories":"Review extracted memories"}</Button>}
        <Button variant="danger" onClick={()=>setDeleting(value=>!value)}>Delete import</Button>
      </div>
      {deleting&&<div className="stack"><p>Delete this import and data supported only by it? Evidence shared with other imports will be retained.</p>
        <div className="inline"><Button variant="danger" disabled={busy} onClick={async()=>{if(await mutate(`imports/${id}/delete`,"POST",undefined,"Import deleted"))close();}}>Confirm deletion</Button>
          <Button variant="outline" onClick={()=>setDeleting(false)}>Keep import</Button></div></div>}
      {review&&<div className="stack">
        <Problem error={memories.error}/>
        {memories.data?.length===0&&<p>No extracted memories yet.</p>}
        <ul className="history">{memories.data?.map(m=><li key={m.id}>
          <div><strong>{m.statement}</strong><br/><small>{pretty(m.fact_type||m.category)}{m.resolution&&" · "+pretty(m.resolution)}{m.corroboration>0&&` · ${m.corroboration} other matching observations`}{m.invalidated_at&&" · Prior version"}</small>
          <br/>{safeLink(m.url)&&<a href={safeLink(m.url)}>View source</a>}{safeLink(m.similar)&&<> · <a href={safeLink(m.similar)}>Compare similar source</a></>}</div>
          {!m.invalidated_at&&<div className="inline"><Button variant="ghost" onClick={()=>setEditing(m)}>Correct</Button>
            <Button variant="ghost" disabled={busy} onClick={()=>void mutate("memory/"+m.id,"DELETE",undefined,"Memory dismissed")}>Dismiss</Button></div>}
        </li>)}</ul>
        {(reviewPage>0||(memories.data?.length??0)>=50)&&<Pages page={reviewPage} size={50} count={memories.data?.length??0} setPage={setReviewPage}/>}
      </div>}
      {editing&&<form className="stack" onSubmit={async e=>{e.preventDefault();const statement=String(new FormData(e.currentTarget).get("statement")??"");
        if(await mutate("memory/"+editing.id,"PATCH",{statement},"Memory corrected"))setEditing(undefined);}}>
        <label className="field"><span>Corrected memory</span><Textarea name="statement" required maxLength={3000} defaultValue={editing.statement}/></label>
        <div className="inline"><Button type="submit" disabled={busy}>Save correction</Button><Button type="button" variant="outline" onClick={()=>setEditing(undefined)}>Cancel correction</Button></div>
      </form>}
    </>}
  </div>;
}

export function ImportedConversation({source,conversation}:{source:string;conversation:string}) {
  const client=useQueryClient();
  const [page,setPage]=useState(0),[error,setError]=useState<unknown>(),[busy,setBusy]=useState(false);
  const evidence=useQuery({queryKey:["import-source",source],queryFn:()=>api<ImportedSource>("sources/"+source),enabled:!!source});
  const id=conversation||evidence.data?.conversation_id;
  const thread=useQuery({queryKey:["import-conversation",id,page],queryFn:()=>api<Conversation>(`import-conversations/${id}?offset=${page*100}`),enabled:!!id});
  const selected=evidence.data;
  async function correctProject(e:FormEvent<HTMLFormElement>) {
    e.preventDefault();setBusy(true);setError(undefined);
    try {await api("sources/"+source+"/project","PATCH",{project:new FormData(e.currentTarget).get("project")});await client.invalidateQueries();}
    catch(e){setError(e);}finally{setBusy(false);}
  }
  const c=thread.data;
  return <section className="panel below">
    <div className="panel-head"><div><h2>{c?.title??selected?.title??"Source evidence"}</h2>{c&&<p>{providerName(c.provider)} · {date(c.created_at,true)}</p>}</div></div>
    <div className="settings-form stack">
      <Problem error={evidence.error||thread.error||error}/>
      {selected&&<>{selected.metadata.FilePath&&<p>{selected.metadata.FilePath} · {selected.metadata.FilePage?"Page "+selected.metadata.FilePage:"Section "+selected.metadata.FileSection}</p>}<h3>Cited excerpt</h3><p className="preline">{selected.body||"This turn contains only context or content references."}</p>
        {(selected.kind.startsWith("ai_")||selected.kind==="local_file")&&<form className="inline" onSubmit={correctProject}><label className="field"><span>Project association</span><Input key={selected.projects.join(",")} name="project" maxLength={120}
          defaultValue={selected.projects.join(", ")} placeholder="Leave empty to remove association"/></label><Button disabled={busy} type="submit" variant="outline">Save association</Button></form>}</>}
      {c&&<><h3>Conversation turns</h3><ul className="source-list">{c.messages.map(m=><li key={m.id} className="stack">
        <strong>{pretty(m.metadata.Role||"unknown")} · {date(m.metadata.Created,true)}{m.metadata.ExcludedBranch&&" · Alternate branch"}</strong>
        <p className="preline">{m.body||"Content reference or conversation node"}</p>
        <details><summary>Message details</summary><small>Node {m.metadata.Node}{m.metadata.Parent&&" · Parent "+m.metadata.Parent}{m.part>0&&" · Section "+(m.part+1)}</small>
          <pre className="preline">{JSON.stringify(m.metadata,null,2)}</pre></details>
      </li>)}</ul>
      {(page>0||c.messages.length>=100)&&<Pages page={page} size={100} count={c.messages.length} setPage={setPage}/>}</>}
    </div>
  </section>;
}

export function ProjectTimelines({open}:{open:(id:string)=>void}) {
  const [id,setId]=useState(""),[page,setPage]=useState(0),[projectPage,setProjectPage]=useState(0);
  const projects=useQuery({queryKey:["projects",projectPage],queryFn:()=>api<Project[]>("projects?offset="+projectPage*100)});
  const timeline=useQuery({queryKey:["project",id,page],queryFn:()=>api<Timeline>(`projects/${id}?offset=${page*50}`),enabled:!!id});
  const p=timeline.data;
  return <section className="panel below">
    <div className="panel-head"><h2>Project timelines</h2></div>
    <div className="settings-form stack">
      <Problem error={projects.error||timeline.error}/>
      {projects.data?.length===0&&<p>No projects have linked evidence yet.</p>}
      {!!projects.data?.length&&<label className="field"><span>Project</span><select value={id} onChange={e=>{setId(e.target.value);setPage(0);}}><option value="">Select a project</option>
        {projects.data.map(item=><option key={item.id} value={item.id}>{item.name} ({item.evidence_count})</option>)}
      </select></label>}
      {(projectPage>0||(projects.data?.length??0)>=100)&&<Pages page={projectPage} size={100} count={projects.data?.length??0} setPage={next=>{setProjectPage(next);setId("");}}/>}
      {p&&<><h3>{p.name}</h3><p>First dated evidence · {date(p.first_discussed,true)}</p>
        {p.known_status&&<p>{p.known_status}</p>}
        {!!p.tasks.length&&<ul className="history">{p.tasks.map(t=><li key={t.id}><Button variant="ghost" onClick={()=>open(t.id)}>{t.title}</Button><small>{pretty(t.status)}</small></li>)}</ul>}
        <ul className="history">{p.events.map(ev=><li key={ev.source+ev.memory}>
          <div><strong>{ev.statement||ev.title}</strong><br/>
            <small>{date(ev.occurred_at,true)}{ev.fact_type&&" · "+pretty(ev.fact_type)}{ev.resolution&&" · "+pretty(ev.resolution)}</small>
            {safeLink(ev.url)&&<><br/><a href={safeLink(ev.url)}>View evidence</a></>}
          </div>
        </li>)}</ul>
        {(page>0||p.events.length>=50)&&<Pages page={page} size={50} count={p.events.length} setPage={setPage}/>}
      </>}
    </div>
  </section>;
}
