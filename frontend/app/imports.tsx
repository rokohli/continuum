"use client";

import { useEffect, useRef, useState, type FormEvent, type ReactNode } from "react";
import { useQueries, useQuery, useQueryClient } from "@tanstack/react-query";
import { Choices, Disclosure } from "../components/choices";
import { Modal } from "../components/modal";
import { Button, Input, Textarea } from "../components/ui";
import { api, date, pretty, safeLink, type AssistantThread, type Memory, type Source, type Task } from "./api";
import { invalidateImports, invalidateMemory } from "./query-keys";

type Batch = {
  id: string; provider: string; filename: string; status: string; created_at: string; started_at?: string;
  completed_at?: string; raw_expires?: string; error: string; skipped_files: number; conversations: number; selected: number;
  messages_selected: number; messages_processed: number; memories: number; tasks: number;
  duplicates: number; reserved_cents: number;
  failed_attempts: number; failures: number; extract: boolean; inference: string; model: string;
};
type ImportItem = {
  id: string; title: string; category: string; messages: number; reference_messages: number;
  created_at?: string; updated_at?: string; selected: boolean;
};
type ImportMemory = Memory & {fact_type: string; decision_state: string; resolution?: string; corroboration: number; similar?: string};
type ImportedSource = Source & {conversation_id: string; projects: string[]; metadata: {FilePath?:string; FileType?:string; FileSection?:number; FilePage?:number; Origin?:string; Role?:string; ThreadID?:string; TurnID?:number}};
type NoteLink = {id:string;path:string};
type NoteDetails = {properties:Record<string,string[]>|null;links:NoteLink[];backlinks:NoteLink[];attachments:string[]|null};
type Message = {
  id: string; body: string;
  metadata: {Role: string; Created?: string; ExcludedBranch: boolean};
};
type Conversation = {title: string; provider: string; created_at?: string; messages: Message[]};
type Project = {id: string; name: string; evidence_count: number; first_discussed?: string};
type ProjectTask = Pick<Task,"id"|"title"|"status"|"due_at"> & {has_prerequisite?:boolean};
type ProjectEvidence = {source:string;title:string;occurred_at?:string};
type Timeline = {
  name: string; first_discussed?: string; known_status?: string; status_source?: string;
  blockers?:{memory:string;source:string;statement:string;title:string;occurred_at?:string}[];
  objectives:{source:string;statement:string}[];
  events: {
    source:string; title:string; body:string; url:string; kind:string; agent?:string; agent_session?:string; agent_state?:string;
    sections?:{source:string;section:number|null;page:number|null;excerpt:string}[]|null;
    handoff?:{
      summary:string; goal?:string; observations?:string[]; decisions?:string[];
      artifacts?:string[]; tests?:string[]; refs?:string[]; blockers?:string[];
      remaining?:string; next_action?:string;
    };
    occurred_at?:string; memory?:string; statement?:string; fact_type?:string; resolution?:string; owner_confirmed?:boolean;
  }[];
  tasks: ProjectTask[];
  next_tasks?: ProjectTask[];
  blocked_tasks?: ProjectTask[];
  open_pulls?: ProjectEvidence[];
  reported_follow_ups?: (ProjectEvidence&{follow_up:string;agent:string;agent_state:string})[];
  backlog_items?: (ProjectEvidence&{memory:string;statement:string})[];
  open_task_count?: number;
  related?: GraphNode[];
};

const providerName = (value: string) => value === "chatgpt" ? "ChatGPT" : "Claude";
const message = (error: unknown) => error instanceof Error ? error.message : "Operation failed";
const decisionStatus:Record<string,string>={proposal:"Proposed",current:"Current",superseded:"Superseded",needs_review:"Uncertain"};
const processing = (status?: string) => status === "queued" || status === "running";

function Problem({error}:{error:unknown}) {
  if (!error) return null;
  return <p role="alert" className="form-error">{typeof error==="string"?error:message(error)}</p>;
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
  const [importing,setImporting]=useState(false);
  const [retaining,setRetaining]=useState(false);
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
      setBatch(result.id);setImporting(false);setRetaining(false);setMode("file");setPage(0);await client.invalidateQueries({queryKey:["imports"]});
    } catch(e) {setError(e);} finally {setBusy(false);}
  }

  return <section className="settings-section stack" id="data-memory" aria-label="Imported data">
    <div className="settings-row">
      <div><h2>Imported data</h2><p className="muted">Bring in AI conversations and memory summaries.</p></div>
      <Button variant="outline" aria-expanded={importing} disabled={busy} onClick={()=>{setBatch("");setImporting(value=>!value);}}>{importing?"Cancel import":"Import data"}</Button>
    </div>
    {importing&&<form className="stack" onSubmit={preview} aria-label="Preview an AI import">
      <div className="form-grid">
        <Choices label="Source app" name="provider" defaultValue="chatgpt" options={[["chatgpt","ChatGPT"],["claude","Claude"]]}/>
        <Choices label="Data" value={mode} onChange={setMode}
          options={[["file","Conversation export"],["summary","Memory summary file"],["text","Paste a memory summary"]]}/>

      </div>
      {mode==="text"?<label className="field"><span>Memory summary</span><Textarea name="summary" required maxLength={500000}/></label>:
        <label className="field"><span>{mode==="file"?"Conversation export file":"Memory summary file"}</span><Input type="file" name="file" required accept={mode==="file"?".zip,.json":".txt,.md,.json"}/></label>}
      <label className="check"><input type="checkbox" checked={retaining} onChange={e=>setRetaining(e.target.checked)}/> Keep an encrypted copy of the original</label>
      {retaining&&<Choices label="Keep the encrypted original for" name="retain" defaultValue="7" options={[["7","7 days"],["30","30 days"]]}/>}
      <Problem error={error}/>
      <div><Button type="submit" disabled={busy}>{busy?"Reading export…":"Preview import"}</Button></div>
    </form>}
    {batch&&<ImportBatch key={batch} id={batch} notify={notify} close={()=>setBatch("")}/>}
    <div className="stack">
      <Problem error={history.error}/>
      {history.data?.length===0&&<p>No imports yet.</p>}
      <ul className="history">{history.data?.map(b=><li key={b.id}>
        <div><strong>{providerName(b.provider)} · {b.filename}</strong><br/><small>{date(b.created_at,true)} · {pretty(b.status)} · {b.conversations} items · {b.memories} memories</small></div>
        <Button variant="outline" onClick={()=>{setBatch(b.id);setImporting(false);}}>View import</Button>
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
  const [processingDetails,setProcessingDetails]=useState(false),[processingOptions,setProcessingOptions]=useState(false);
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
    try {await api(path,method,body);await invalidateImports(client);notify(success);return true;}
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
  return <div className="connection-detail stack import-detail" role="region" aria-label="Import details">
    <div className="inline"><h3>{b?.filename??"Import details"}</h3><Button variant="ghost" onClick={close}>Close details</Button></div>
    <Problem error={batch.error||error}/>
    {b&&<>
      <p role="status">{providerName(b.provider)} · {pretty(b.status)}{b.error&&" · "+b.error}</p>
      <p>{b.conversations} items · {b.memories} memories{b.failed_attempts>0&&" · "+b.failed_attempts+" attempts failed"}</p>
      {b.status!=="preview"&&<div><Button variant="ghost" aria-expanded={processingDetails} onClick={()=>setProcessingDetails(value=>!value)}>{processingDetails?"Hide processing details":"Processing details"}</Button></div>}
      {processingDetails&&<dl className="import-stats">
        <div><dt>Messages processed</dt><dd>{b.messages_processed} / {b.messages_selected}</dd></div>
        <div><dt>Suggested tasks</dt><dd>{b.tasks}</dd></div>
        <div><dt>Duplicate messages</dt><dd>{b.duplicates}</dd></div>
        <div><dt>Processing failures</dt><dd>{b.failures} excerpts · {b.failed_attempts} attempts</dd></div>
        <div><dt>Estimated cost</dt><dd>{b.reserved_cents}¢</dd></div>
        {b.started_at&&b.completed_at&&<div><dt>Elapsed</dt><dd>{Math.round((Date.parse(b.completed_at)-Date.parse(b.started_at))/1000)}s</dd></div>}
      </dl>}
      {processing(b.status)&&b.messages_selected>0&&<progress aria-label="Messages processed" value={b.messages_processed} max={b.messages_selected}/>}
      {b.skipped_files>0&&<p>{b.skipped_files} files were skipped. Attachments and unsupported files are excluded.</p>}
      {b.raw_expires&&<p>Encrypted original retained until {date(b.raw_expires,true)}.</p>}
      <div className="inline">
        <Choices label="Category" value={category} onChange={value=>{setCategory(value);setPage(0);setExceptions([]);}}
          options={[["","All data"],["conversation","Conversations"],["summary","Memory summaries"]]}/>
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
        <div><Button type="button" variant="ghost" aria-expanded={processingOptions} onClick={()=>setProcessingOptions(value=>!value)}>{processingOptions?"Hide processing options":"Processing options"}</Button></div>
        <div className="form-grid" hidden={!processingOptions&&inference==="off"}>
          <Choices label="Extraction" value={inference} onChange={setInference}
            options={[["off","Local rules"],["ollama","Local Ollama and rules"],["cloud","Cloud model and local rules"]]}/>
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

export function ImportedConversation({source,conversation,onChanged}:{source:string;conversation:string;onChanged:()=>void}) {
  const client=useQueryClient();
  const [page,setPage]=useState(0),[error,setError]=useState<unknown>(),[busy,setBusy]=useState(false);
  const evidence=useQuery({queryKey:["import-source",source],queryFn:()=>api<ImportedSource>("sources/"+source),enabled:!!source});
  const id=conversation||evidence.data?.conversation_id;
  const thread=useQuery({queryKey:["import-conversation",id,page],queryFn:()=>api<Conversation>(`import-conversations/${id}?offset=${page*100}`),enabled:!!id});
  const selected=evidence.data;
  const note=useQuery({queryKey:["file-note",source],queryFn:()=>api<NoteDetails>("sources/"+source+"/note"),enabled:selected?.metadata.FileType==="markdown"}).data;
  async function correctProject(e:FormEvent<HTMLFormElement>) {
    e.preventDefault();setBusy(true);setError(undefined);
    try {await api("sources/"+source+"/project","PATCH",{project:new FormData(e.currentTarget).get("project")});onChanged();await invalidateMemory(client);}
    catch(e){setError(e);}finally{setBusy(false);}
  }
  const c=thread.data;
  return <section className="flat-section below">
    <div className="flat-section-head"><h2>{c?.title??selected?.title??"Source evidence"}</h2>
      {c?<p>{providerName(c.provider)} · {date(c.created_at,true)}</p>:selected&&<p className="muted">
        {pretty(selected.provider??selected.kind)}{selected.occurred_at&&" · "+date(selected.occurred_at,true)}
      </p>}
    </div>
    <div className="settings-form stack">
      <Problem error={evidence.error||thread.error||error}/>
      {source&&evidence.isPending&&<p role="status">Loading source evidence…</p>}
      {selected&&<>{selected.metadata.FilePath&&<p>{selected.metadata.FilePath} · {selected.metadata.FilePage?"Page "+selected.metadata.FilePage:"Section "+selected.metadata.FileSection}</p>}<h3>Excerpt</h3><p className="preline">{selected.body||"This excerpt has no text."}</p>
        {safeLink(selected.url)&&!selected.url.startsWith("/")&&<a href={safeLink(selected.url)} target="_blank" rel="noreferrer">Open original</a>}
        {note&&(note.links.length>0||note.backlinks.length>0||!!note.attachments?.length||note.properties)&&<details>
          <summary>Note properties and relationships</summary>
          {note.properties&&<dl>{Object.entries(note.properties).map(([key,values])=><div key={key}><dt>{key}</dt><dd>{values.join(", ")}</dd></div>)}</dl>}
          {([["Linked notes",note.links],["Backlinks",note.backlinks]] as const).map(([label,links])=>links.length>0&&<div key={label}>
            <h3>{label}</h3><ul>{links.map(link=><li key={link.id}><a href={"/?view=memory&source="+link.id}>{link.path}</a></li>)}</ul>
          </div>)}
          {!!note.attachments?.length&&<div><h3>Attachment references</h3><ul>{note.attachments.map(path=><li key={path}>{path}</li>)}</ul></div>}
        </details>}
        {selected.kind==="user_note"&&selected.metadata.Origin&&<p className="muted">{selected.metadata.Origin==="home_remember"?"Remembered in Home":selected.metadata.Origin==="home_promote"?"Saved from conversation":"Authored note"}</p>}
        {(selected.kind.startsWith("ai_")||selected.kind==="local_file"||selected.kind==="user_note")&&<form className="inline" onSubmit={correctProject}><label className="field"><span>Related project</span><Input key={selected.projects.join(",")} name="project" maxLength={120}
          defaultValue={selected.projects.join(", ")} placeholder="Leave blank to clear"/></label><Button disabled={busy} type="submit" variant="outline">Save project</Button></form>}</>}
      {c&&<><h3>Messages</h3><ul className="source-list">{c.messages.map(m=><li key={m.id} className="stack">
        <strong>{pretty(m.metadata.Role||"unknown")} · {date(m.metadata.Created,true)}{m.metadata.ExcludedBranch&&" · Alternate reply"}</strong>
        <p className="preline">{m.body||"No message text available."}</p>
      </li>)}</ul>
      {(page>0||c.messages.length>=100)&&<Pages page={page} size={100} count={c.messages.length} setPage={setPage}/>}</>}
    </div>
  </section>;
}

const memoryAgents:Record<string,string> = {codex:"Codex", "claude-code":"Claude Code", cursor:"Cursor / Grok Build"};

const relatedEntityTypes = {"":"All entity types",person:"People",project:"Projects",repository:"Repositories"};
const relatedSourceLinks:Record<string,string> = {
  "":"All source links",confirmed:"Confirmed association",references:"Source reference",import:"Extracted association",agent_reported:"Agent report",
};

type GraphNode = {id:string;name:string;kind?:string};
type RelatedPage = {related:(GraphNode&{relationship:string;source:string;source_title:string;occurred_at?:string;evidence_confidence?:number;evidence_conflict?:boolean})[];has_more:boolean};

function RelatedEntities({project,ask}:{project:GraphNode;ask?:(project:string,question:string)=>void}) {
  const [options,setOptions]=useState(false),[page,setPage]=useState(0),[list,setList]=useState(false);
  const [kind,setKind]=useState(""),[relationship,setRelationship]=useState(""),[name,setName]=useState("");
  const [trail,setTrail]=useState([project]);
  const heading=useRef<HTMLHeadingElement>(null);
  const [selected,setSelected]=useState("");
  const node=trail[trail.length-1];
  const root=node.id===project.id;
  const relations=useQuery({
    queryKey:["related-entities",node.id,page,kind,relationship,name],
    queryFn:()=>api<RelatedPage>("entities/"+node.id+"/related?"+new URLSearchParams({
      offset:String(page*12),entity_kind:kind,relationship,entity_query:name,
    })),
  });
  function explore(next:GraphNode) {
    const existing=trail.findIndex(item=>item.id===next.id);
    setTrail(existing<0?[...trail,next]:trail.slice(0,existing+1));
    setKind("");setRelationship("");setName("");setPage(0);
    heading.current?.focus({preventScroll:true});
    setSelected("");
  }
  const items=relations.data?.related??[];
  const focused=items.find(item=>item.id===selected);
  const nodes=items.map((item,index)=>{
    const angle=(index/items.length)*2*Math.PI-(items.length>2?Math.PI/2:0);
    return {item,x:50+36*Math.cos(angle),y:50+37*Math.sin(angle)};
  });
  return <div className="stack">
      {trail.length>1&&<div className="inline" aria-label="Relationship path">
        {trail.slice(0,-1).map(item=><Button key={item.id} variant="ghost" onClick={()=>explore(item)}>Back to {item.name}</Button>)}
      </div>}
      <div><Button variant="ghost" aria-expanded={options} onClick={()=>setOptions(!options)}>Graph filters</Button></div>
      {options&&<div className="stack"><form className="inline" onSubmit={event=>{
        event.preventDefault();
        setName(String(new FormData(event.currentTarget).get("entity")??"").trim());setPage(0);
      }}>
        <label className="field">Entity name<Input key={node.id} name="entity" defaultValue={name} maxLength={60}/></label>
        <Button variant="outline" type="submit">Search entities</Button>
      </form>
      <div className="inline">
        <label className="field">Entity type<select value={kind} onChange={event=>{setKind(event.target.value);setPage(0);}}>
          {Object.entries(relatedEntityTypes).map(([value,label])=><option key={value} value={value}>{label}</option>)}
        </select></label>
        <label className="field">Source link<select value={relationship} onChange={event=>{setRelationship(event.target.value);setPage(0);}}>
          {Object.entries(relatedSourceLinks).map(([value,label])=><option key={value} value={value}>{label}</option>)}
        </select></label>
      </div>
      </div>}
      <div className="project-overview entity-workspace" role="group" aria-label={root?"Project entities that share evidence":"Entities that share evidence with "+node.name}>
        <div className="stack">
          <div className="memory-project-heading"><h3 ref={heading} tabIndex={-1}>{node.name}</h3>
            <Button variant="ghost" aria-pressed={list} onClick={()=>setList(!list)}>{list?"Graph view":"List view"}</Button>
          </div>
          <Problem error={relations.error}/>
          {relations.isPending?<p role="status">Loading related entities…</p>:items.length?(list?<ul className="memory-items">
            {items.map(item=><li key={item.id}><button className="memory-item" aria-pressed={item.id===selected} onClick={()=>setSelected(item.id)}>
              {item.name}<small>{pretty(item.kind??"Related entity")}</small></button></li>)}
          </ul>:<div className="entity-canvas">
            <svg viewBox="0 0 100 100" preserveAspectRatio="none" aria-hidden="true">
              {nodes.map(({item,x,y})=><line key={item.id} x1="50" y1="50" x2={x} y2={y} vectorEffect="non-scaling-stroke"/>)}
            </svg>
            <div className="entity-node entity-root" data-kind={node.kind??"project"}><i aria-hidden="true"/><span>{node.name}</span></div>
            {nodes.map(({item,x,y})=><button key={item.id} type="button" className="entity-node" data-kind={item.kind} style={{left:x+"%",top:y+"%"}}
              aria-label={"Explore "+item.name} aria-pressed={item.id===selected} onClick={()=>setSelected(item.id)} title={item.name}>
              <i aria-hidden="true"/><span>{item.name}</span>
            </button>)}
          </div>):relations.data&&<p className="muted">No related entities match these filters.</p>}
        </div>
        <aside className="project-aside stack" aria-label="Entity Inspector">
          <h3>{focused?.name??node.name}</h3><p className="eyebrow">{pretty(focused?.kind??node.kind??"project")}</p>
          {focused?<><h4>Connected to {node.name}</h4>
            <p>{relatedSourceLinks[focused.relationship]??pretty(focused.relationship)}</p>
            <a href={"/?view=memory&source="+focused.source}>{focused.source_title}</a>
            {focused.occurred_at&&<small>{date(focused.occurred_at,true)}</small>}
            {typeof focused.evidence_confidence==="number"&&<p>Evidence confidence {Math.round(focused.evidence_confidence*100)}%</p>}
            {focused.evidence_conflict&&<p className="warning-text">Decision conflict in source</p>}
            <div><Button variant="outline" onClick={()=>explore(focused)}>Explore connections</Button></div>
          </>:<p className="muted">{items.length} related entities on this page</p>}
          {(!focused||["project","repository"].includes(focused.kind??""))&&<a href={"/?view=memory&project="+(focused?.id??node.id)+"&panel=overview#project-memory"}>Open project</a>}
          {ask&&<Button variant="ghost" onClick={()=>ask(project.id,"What should I know about "+(focused?.name??node.name)+"?")}>Ask about this</Button>}
        </aside>
      </div>
      {(page>0||relations.data?.has_more)&&<Pages page={page} size={1} count={relations.data?.has_more?1:0} setPage={setPage}/>}
    </div>;
}

export function DecisionResolution({id,chosen,onChanged,expanded=false,inline=false,dates}:{id:string;chosen:boolean;onChanged:()=>void;expanded?:boolean;inline?:boolean;dates?:Map<string,string>}) {
  const client=useQueryClient();
  const [review,setReview]=useState(expanded),[choice,setChoice]=useState(id),[busy,setBusy]=useState(false),[error,setError]=useState<unknown>();
  const path="memory/"+id+"/resolution";
  const query=useQuery({queryKey:["decision-resolution",id],queryFn:()=>api<{id:string;statement:string;source:string;title:string}[]>(path),enabled:review&&!chosen,staleTime:0});
  const missingDates=[...new Set(query.data?.filter(item=>item.source&&!dates?.has(item.id)).map(item=>item.source))];
  const sourceDates=useQueries({queries:missingDates.map(source=>({
    queryKey:["import-source",source],queryFn:()=>api<ImportedSource>("sources/"+source),enabled:review,
  }))});
  const dateBySource=new Map(missingDates.map((source,i)=>[source,sourceDates[i]?.data?.occurred_at]));
  async function save() {
    setBusy(true);setError(undefined);
    try {
      const target=chosen?undefined:choice===id?(query.data??[]):await api<{id:string;statement:string;source:string;title:string}[]>("memory/"+choice+"/resolution");
      await api(chosen?path:"memory/"+choice+"/resolution",chosen?"DELETE":"POST",chosen?undefined:{supersede:target?.filter(item=>item.id!==choice).map(item=>item.id)});
      onChanged();
      setReview(false);
      await invalidateMemory(client);
    } catch(e) {
      setError(e);
      if(!chosen)void query.refetch();
    } finally {setBusy(false);}
  }
  return <>
    {!inline&&<div><Button variant="outline" onClick={()=>setReview(!review)} aria-expanded={review}>{chosen?"Restore conflicting decisions":"Review conflicting decisions"}</Button></div>}
    {review&&<div className="stack">
      <Problem error={error??query.error}/>
      {chosen?<p>Make the previously displaced decisions eligible for review again.</p>:
        query.isPending?<p role="status">Loading competing decisions…</p>:<fieldset className="conflict-options">
          <legend>Which decision should stay current?</legend>
          {query.data?.map(item=>{
            const occurred=dateBySource.get(item.source);
            const when=dates?.get(item.id)??(occurred?date(occurred,true):undefined);
            return <div className="conflict-option" key={item.id}>
            <label><input type="radio" name={"decision-"+id} value={item.id} checked={choice===item.id} disabled={busy} onChange={()=>setChoice(item.id)}/><span>{item.statement}</span></label>
            <a href={"/?view=memory&source="+item.source}>{item.title}</a>
            {when&&<small>{when}</small>}
          </div>;})}
        </fieldset>}
      <div className="inline">
        <Button disabled={busy||(!chosen&&(query.isFetching||!!query.error||(query.data?.length??0)<2||!query.data?.some(item=>item.id===choice)))} onClick={()=>void save()}>{chosen?"Restore conflict":"Confirm current decision"}</Button>
        {!inline&&<Button variant="ghost" disabled={busy} onClick={()=>{setReview(false);setError(undefined);}}>Cancel</Button>}
      </div>
    </div>}
  </>;
}

const projectPanels=[
  {id:"overview",label:"Overview"},{id:"work",label:"Work"},
  {id:"timeline",label:"Timeline"},{id:"files",label:"Files"},
] as const;
type ProjectPanel=typeof projectPanels[number]["id"];
const decisionSentences=typeof Intl.Segmenter==="function"?new Intl.Segmenter(undefined,{granularity:"sentence"}):undefined;

function decisionPreview(statement:string) {
  const text=statement.trim();
  const first=decisionSentences?.segment(text).containing(0)?.segment.trim();
  return first&&first!==text?first+" …":text;
}

function ProjectFilter({label,value,apply}:{label:string;value:string;apply:(value:string)=>void}) {
  const input=useRef<HTMLInputElement>(null);
  return <form className="inline project-filter" aria-label={label} onSubmit={event=>{
    event.preventDefault();
    apply(String(new FormData(event.currentTarget).get("query")??"").trim());
  }}>
    <Input ref={input} type="search" name="query" aria-label={label} placeholder={label} defaultValue={value} maxLength={240}/>
    <Button type="submit" variant="outline">Filter</Button>
    {value&&<Button type="button" variant="ghost" onClick={()=>{
      if(input.current){input.current.value="";input.current.focus();}
      apply("");
    }}>Clear filter</Button>}
  </form>;
}

export function SourceEvidenceLink({source,inspect,children,className}:{source:string;inspect?:(source:string)=>void;children:ReactNode;className?:string}) {
  return <a className={className} href={"/?view=memory&source="+encodeURIComponent(source)} onClick={inspect?event=>{
    if(event.metaKey||event.ctrlKey||event.shiftKey||event.altKey||event.button!==0)return;
    event.preventDefault();
    inspect(source);
  }:undefined}>{children}</a>;
}

export function SourceEvidenceDialog({source,close,onChanged}:{source:string;close:()=>void;onChanged?:()=>void}) {
  return <Modal title="Source evidence" close={close}>
    <ImportedConversation source={source} conversation="" onChanged={()=>onChanged?.()}/>
  </Modal>;
}

export function ProjectTimelines({open,project,onProject,view,onChanged,initialPanel="timeline",search,ask}:{
  open:(id:string)=>void; project:string; onProject:(id:string)=>void; onChanged?:()=>void; view:"Graph"|"Timeline";
  initialPanel?:ProjectPanel; search?:(project:string)=>ReactNode; ask?:(project:string,question:string)=>void;
}) {
  const client=useQueryClient();
  const [page,setPage]=useState(0),[projectPage,setProjectPage]=useState(0);
  const [taskPage,setTaskPage]=useState(0);
  const [timelineView,setTimelineView]=useState("");
  const [entryQuery,setEntryQuery]=useState(""),[taskQuery,setTaskQuery]=useState("");
  const [panel,setPanel]=useState(initialPanel);
  const [showGraph,setShowGraph]=useState(false);
  const [choose,setChoose]=useState(false),[showExport,setShowExport]=useState(false);
  const [entry,setEntry]=useState("");
  const [evidence,setEvidence]=useState("");
  const [reviewBusy,setReviewBusy]=useState(false),[reviewError,setReviewError]=useState<unknown>();
  const projects=useQuery({queryKey:["projects",projectPage],queryFn:()=>api<Project[]>("projects?offset="+projectPage*100)});
  const selected=project||projects.data?.[0]?.id||"";
  const filter=panel==="overview"?"current-decisions":panel==="work"?"agents":panel==="files"?"files":timelineView;
  const taskOffset=panel==="work"?taskPage*25:0;
  const timeline=useQuery({
    queryKey:["project",selected,page,filter,taskOffset,entryQuery,taskQuery],
    queryFn:()=>api<Timeline>(`projects/${selected}?`+new URLSearchParams({
      offset:String(page*50),view:filter,task_offset:String(taskOffset),entry_query:entryQuery,task_query:taskQuery,
    })),
    enabled:!!selected,
  });
  const p=timeline.data;
  const files=useQuery({queryKey:["project",selected,0,"files"],queryFn:()=>api<Timeline>("projects/"+selected+"?offset=0&view=files"),enabled:!!selected&&panel==="work"&&view==="Timeline"});
  const openTasks=(p?.tasks??[]).filter(task=>["open","in_progress","waiting","blocked","awaiting_review"].includes(task.status));
  const decisions=(p?.events??[]).filter(event=>event.resolution==="current");
  const context=(p?.related??[]).filter(item=>item.kind==="person"||item.kind==="repository");
  const taskList=(items:ProjectTask[])=><ul className="memory-items">{items.map(task=><li key={task.id}>
    <button type="button" className="memory-item" onClick={()=>open(task.id)}><span>{task.title}</span>
      <small>{pretty(task.status)}{task.has_prerequisite&&" · Prerequisite pending"}{task.due_at&&" · Due "+date(task.due_at)}</small>
    </button>
  </li>)}</ul>;
  function showPanel(next:ProjectPanel,filter="") {
    setPanel(next);
    setTimelineView(filter);
    setPage(0);
    setTaskPage(0);
    setEntryQuery("");
    setTaskQuery("");
    setEntry("");
  }
  function select(id:string) {
    onProject(id);
    setPage(0);
    setTaskPage(0);
    setEntryQuery("");
    setTaskQuery("");
    setChoose(false);
    setEntry("");
  }
  async function reviewContribution(source:string, decision:"approve"|"verify"|"reject") {
    setReviewBusy(true);setReviewError(undefined);
    try {
      await api(`agent-contributions/${source}/${decision}`,"POST");
      if(decision==="reject") setEntry("");
      await invalidateContributions(client);
    } catch(e) { setReviewError(e); } finally { setReviewBusy(false); }
  }
  return <section id="project-memory" className="stack memory-project" aria-label="Project memory">
    <Problem error={projects.error||timeline.error||reviewError}/>
    {(projects.isPending||selected&&timeline.isPending)&&<p role="status">Loading project…</p>}
    {!selected&&projects.data?.length===0&&<p className="muted">No projects have linked evidence yet.</p>}
    {selected&&<header className="project-title">
      <div className="memory-project-heading">
        <h2>{p?.name??projects.data?.find(item=>item.id===selected)?.name??"Project"}</h2>
        <Button variant="ghost" aria-expanded={choose} onClick={()=>setChoose(!choose)}>Change project</Button>
      </div>
    </header>}
    {choose&&<div className="stack memory-project-picker" aria-label="Choose a project">
      <ul className="memory-items">{projects.data?.map(item=><li key={item.id}>
        <button type="button" className="memory-item" aria-pressed={selected===item.id} onClick={()=>select(item.id)}>{item.name}</button>
      </li>)}</ul>
      {(projectPage>0||(projects.data?.length??0)>=100)&&<Pages page={projectPage} size={100} count={projects.data?.length??0} setPage={setProjectPage}/>}
    </div>}
    {selected&&view==="Timeline"&&<div className="tabs memory-views" role="group" aria-label="Project views">
      {projectPanels.map(item=><Button key={item.id} variant={panel===item.id?"outline":"ghost"} aria-pressed={panel===item.id}
        onClick={()=>{if(panel!==item.id)showPanel(item.id,timelineView);}}>{item.label}</Button>)}
    </div>}
    {selected&&view==="Timeline"&&panel==="timeline"&&<>
      <div className="memory-project-heading">
        <label className="field"><span>Timeline entries</span><select value={timelineView} onChange={event=>{setTimelineView(event.target.value);setPage(0);setEntry("");}}>
          <option value="">All entries</option><option value="decisions">Decisions</option><option value="current-decisions">Current decisions</option>
          <option value="blockers">Recorded blockers</option><option value="backlog-items">Backlog items</option><option value="sources">Sources</option>
        </select></label>
        <Button variant="ghost" aria-expanded={showExport} onClick={()=>setShowExport(!showExport)}>Export project memory</Button>
      </div>
      {showExport&&<div className="inline">
        <a href={"/api/projects/"+selected+"/export?format=json"}>Download JSON</a>
        <a href={"/api/projects/"+selected+"/export?format=markdown"}>Download Markdown</a>
      </div>}
      {search?.(selected)}
    </>}
    {selected&&view==="Timeline"&&(panel==="timeline"||panel==="files")&&
      <ProjectFilter key={selected+panel} label={panel==="timeline"?"Filter timeline":"Filter linked sources"} value={entryQuery}
        apply={value=>{setEntryQuery(value);setPage(0);setEntry("");}}/>}
    {selected&&view==="Timeline"&&panel==="work"&&
      <ProjectFilter key={selected} label="Filter commitments" value={taskQuery} apply={value=>{setTaskQuery(value);setTaskPage(0);}}/>}
    {p&&view==="Graph"&&<RelatedEntities key={selected} project={{id:selected,name:p.name,kind:"project"}} ask={ask}/>}
    {p&&view==="Timeline"&&panel==="overview"&&<nav className="inline project-jumps" aria-label="Project overview sections">
      <a href="#project-decisions">Current decisions</a>
      <a href="#project-blockers">Blockers</a>
      <a href="#project-next-tasks">Next tasks</a>
    </nav>}
    {p&&view==="Timeline"&&panel==="overview"&&<>
      {p.known_status&&<section className="project-status" aria-label="Project status">
        <h3>Status</h3>
        {p.status_source?<SourceEvidenceLink className="memory-item" source={p.status_source} inspect={setEvidence}>
          <span>{p.known_status.replace(/^status:\s*/i,"")}</span>
        </SourceEvidenceLink>:<p>{p.known_status.replace(/^status:\s*/i,"")}</p>}
      </section>}
      <div className="project-summary">
        <section id="project-decisions" tabIndex={-1} aria-label="Current decisions">
          <h3>Current decisions</h3>
          {decisions.length?<ul className="memory-items">{decisions.slice(0,2).map(event=><li key={event.memory}>
            <SourceEvidenceLink className="memory-item" source={event.source} inspect={setEvidence}>
              <span>{decisionPreview(event.statement??event.title)}</span>
            </SourceEvidenceLink>
          </li>)}</ul>:<p className="muted">No decisions recorded.</p>}
          <Button variant="ghost" onClick={()=>showPanel("timeline",decisions.length>2?"current-decisions":decisions.length?"decisions":"sources")}>
            {decisions.length>2?"View current decisions":decisions.length?"Decision history":"Browse sources"}
          </Button>
        </section>
        <section id="project-blockers" tabIndex={-1} aria-label="Blockers">
          <h3>Blockers</h3>
          {!!p.blocked_tasks?.length&&taskList(p.blocked_tasks.slice(0,2))}
          {!p.blocked_tasks?.length&&!p.blockers?.length&&<p className="muted">No blockers recorded.</p>}
          {!!p.blockers?.length&&<ul className="memory-items">{p.blockers.slice(0,2).map(item=><li key={item.memory}>
              <SourceEvidenceLink className="memory-item" source={item.source} inspect={setEvidence}>
                <span>{item.statement.replace(/^blocker:\s*/i,"")}</span>
              </SourceEvidenceLink>
            </li>)}</ul>}
          {(p.blockers?.length??0)>2&&<Button variant="ghost" onClick={()=>showPanel("timeline","blockers")}>View recorded blockers</Button>}
          {(p.blocked_tasks?.length??0)>2&&<Button variant="ghost" onClick={()=>showPanel("work")}>View blocked tasks</Button>}
        </section>
        <section id="project-next-tasks" tabIndex={-1} aria-label="Next tasks">
          <h3>Next tasks</h3>
          {p.next_tasks?.length?taskList(p.next_tasks.slice(0,2)):<p className="muted">No ready tasks.</p>}
          {!!(p.open_task_count??openTasks.length)&&<Button variant="ghost" onClick={()=>showPanel("work")}>View open commitments</Button>}
          {!!p.backlog_items?.length&&<Button variant="ghost" onClick={()=>showPanel("timeline","backlog-items")}>View backlog</Button>}
        </section>
      </div>
      {ask&&<form className="project-handoff prompt-handoff" onSubmit={event=>{
        event.preventDefault();
        const question=String(new FormData(event.currentTarget).get("question")??"").trim();
        if(question)ask(selected,question);
      }}><Input name="question" aria-label={"Ask about "+p.name} placeholder="Ask about this project…" maxLength={3000} required/>
        <Button type="submit" aria-label="Continue in Threads">↑</Button></form>}
    </>}
    {p&&view==="Timeline"&&panel!=="overview"&&<>
      {panel==="timeline"&&<>
        <details className="project-graph-disclosure" open={showGraph} onToggle={event=>setShowGraph(event.currentTarget.open)}>
          <summary>Explore project graph</summary>{showGraph&&<RelatedEntities key={selected} project={{id:selected,name:p.name,kind:"project"}} ask={ask}/>}
        </details>
        {timelineView===""&&!entryQuery&&!!p.tasks.length&&<section><h3>Commitments</h3>{taskList(p.tasks)}</section>}
      </>}
      <div className={panel==="work"?"project-overview":"stack"}>
      {panel==="work"&&<div className="stack">
        <section className="stack" aria-label="Goals"><h3>Goals</h3>{p.objectives?.length?<ul className="project-goals">{p.objectives.map(item=><li key={item.source+item.statement}>
          <p>{item.statement}</p><SourceEvidenceLink source={item.source} inspect={setEvidence}>View evidence</SourceEvidenceLink>
        </li>)}</ul>:<p className="muted">No sourced objectives yet.</p>}</section>
        <section className="stack"><h3>Open commitments <small>· {p.open_task_count??openTasks.length}</small></h3>
          {openTasks.length?["in_progress","blocked","waiting","awaiting_review","open"].map(status=>{
            const tasks=openTasks.filter(task=>task.status===status);
            return tasks.length?<div key={status}><h4 className="eyebrow">{pretty(status)}</h4>{taskList(tasks)}</div>:null;
          }):<p className="muted">{taskQuery?"No matching open commitments.":"No open commitments."}</p>}
          {(taskPage>0||(p.open_task_count??0)>25)&&<Pages page={taskPage} size={25}
            count={(p.open_task_count??0)>taskOffset+25?25:0} setPage={setTaskPage}/>}
        </section>
        <ProjectThreads project={selected}/>
        {!!p.reported_follow_ups?.length&&<section aria-label="Agent follow-ups">
          <h3>Agent follow-ups</h3>
          <ul className="memory-items">{p.reported_follow_ups.map(item=><li key={item.source}>
            <SourceEvidenceLink className="memory-item" source={item.source} inspect={setEvidence}>
              <span>{item.follow_up}</span>
              <small>{item.agent_state==="verified"?"Verified report":"Agent-reported"} · {memoryAgents[item.agent]??"Connected agent"}</small>
            </SourceEvidenceLink>
          </li>)}</ul>
        </section>}
      </div>}
      <div className={panel==="work"?"project-aside stack":"stack"}>
      {panel==="work"&&<>
        <section className="stack"><h3>Repository &amp; files</h3>
          <Problem error={files.error}/>
          {context.filter(item=>item.kind==="repository").map(item=><a key={item.id} href={"/?view=memory&project="+item.id+"&panel=overview"}>{item.name}</a>)}
          {files.data?.events.slice(0,5).map(event=><SourceEvidenceLink key={event.source} source={event.source} inspect={setEvidence}>{event.title}</SourceEvidenceLink>)}
          <Button variant="ghost" onClick={()=>showPanel("files")}>View linked sources</Button>
        </section>
        {!!p.open_pulls?.length&&<section aria-label="Open pull requests">
          <h3>Open pull requests</h3>
          <ul className="memory-items">{p.open_pulls.map(item=><li key={item.source}>
            <SourceEvidenceLink className="memory-item" source={item.source} inspect={setEvidence}>
              <span>{item.title}</span><small>Indexed from GitHub{item.occurred_at&&" · "+date(item.occurred_at)}</small>
            </SourceEvidenceLink>
          </li>)}</ul>
        </section>}
        <h3>Agent contributions</h3>
      </>}
      {panel==="files"&&<h3>Linked sources</h3>}
      {!p.events.length&&<p className="muted">{panel==="work"?"No linked agent contributions.":panel==="files"?"No linked file or repository records.":"No matching timeline entries on this page."}</p>}
      <ul className="memory-items">{p.events.map(ev=>{
        const key=ev.source+(ev.memory??"");
        const agentName=memoryAgents[ev.agent??""]??"connected agent";
        const agentTag=ev.kind==="agent_handoff"?(ev.agent_state==="verified"?"Verified agent report":"Agent report")+" from "+agentName
          :ev.kind==="agent_decision"?(ev.agent_state==="approved"?"Approved decision":"Proposed decision")+" from "+agentName:"";
        const details=[agentTag,ev.occurred_at&&date(ev.occurred_at,true),
          filter===""&&ev.fact_type&&pretty(ev.fact_type),
          filter!=="current-decisions"&&ev.resolution&&(decisionStatus[ev.resolution]??pretty(ev.resolution))].filter(Boolean).join(" · ");
        const sections=ev.sections;
        return <li key={key}>
          <button type="button" className="memory-item" aria-expanded={entry===key} onClick={()=>setEntry(entry===key?"":key)}>
            <span>{["sources","files","agents"].includes(filter)?ev.title:ev.statement||ev.title}</span>
            {sections?.length?<small>{sections.length} {entryQuery?"matching ":""}{sections.length===1?"section":"sections"}</small>:
              details&&<small>{details}</small>}
          </button>
          {entry===key&&(sections?.length?<div className="file-sections memory-detail" role="region" aria-label="File sections" tabIndex={0}>
            <ul className="memory-items">{sections.map((section,index)=><li key={section.source}>
              <SourceEvidenceLink className="memory-item" source={section.source} inspect={setEvidence}>
                <strong>{section.page&&"Page "+section.page+" · "}Section {section.section??index+1}</strong>
                {section.excerpt&&<span className="muted">{section.excerpt}</span>}
              </SourceEvidenceLink>
            </li>)}</ul>
          </div>:<ContributionDetails ev={ev} reviewBusy={reviewBusy} reviewContribution={reviewContribution} inspect={setEvidence}>
              {["decisions","current-decisions"].includes(filter)&&ev.memory&&(ev.resolution==="needs_review"||ev.owner_confirmed)&&
                <DecisionResolution id={ev.memory} chosen={!!ev.owner_confirmed} onChanged={()=>onChanged?.()}/>}
            </ContributionDetails>)}
        </li>;
      })}</ul>
      {(page>0||p.events.length>=50)&&<Pages page={page} size={50} count={p.events.length} setPage={next=>{setPage(next);setEntry("");}}/>}
      </div></div>
    </>}
    {evidence&&<SourceEvidenceDialog source={evidence} close={()=>setEvidence("")} onChanged={onChanged}/>}
  </section>;
}

function formatRetrievalEvent(event:string):string {
  if(event.includes(" (project)")) return "Project-only read";
  if(event.includes(" (all-projects)")) return "Workspace read";
  return event;
}

export function RetrievalLog({expanded=false}:{expanded?:boolean}) {
  const [open,setOpen]=useState(expanded);
  const [selected,setSelected]=useState<number>();
  const audit=useQuery({queryKey:["audit"],queryFn:()=>api<{id:number;event:string;created_at:string}[]>("audit"),enabled:open});
  const reads=audit.data?.flatMap(row=>{
    const agent=Object.values(memoryAgents).find(name=>row.event.startsWith(name+" read "));
    return agent?[{...row,agent}]:[];
  });
  return <section className="stack flat-section" aria-label="Coding agent retrieval log">
    {expanded?<h3>Coding agent retrieval log</h3>:<Button variant="ghost" aria-expanded={open} onClick={()=>setOpen(!open)}>Coding agent retrieval log</Button>}
    {open&&<>
      <Problem error={audit.error}/>
      {audit.isPending&&<p role="status">Loading retrievals…</p>}
      {reads?.length===0&&<p>No recent agent retrievals.</p>}
      {!!reads?.length&&<ul className="retrieval-entries">{reads.map(row=><li key={row.id}>
        <div className="activity-row-main"><span><time dateTime={row.created_at}>{date(row.created_at,true)}</time> · {row.agent} · <span>{formatRetrievalEvent(row.event.replace(row.agent+" ",""))}</span></span>
          <Button variant="ghost" aria-expanded={selected===row.id} onClick={()=>setSelected(selected===row.id?undefined:row.id)}>Inspect</Button></div>
        {selected===row.id&&<small>{row.event}</small>}
      </li>)}</ul>}
    </>}
  </section>;
}

function ProjectThreads({project}:{project:string}) {
  const threads=useQuery({queryKey:["assistant-threads",project],
    queryFn:()=>api<AssistantThread[]>("assistant/threads?project="+encodeURIComponent(project))});
  return <section aria-label="Project threads">
    <h3>Threads</h3>
    <Problem error={threads.error}/>
    {threads.isPending?<p className="muted">Loading threads…</p>:threads.data?.length?
      <ul className="project-evidence">{threads.data.map(item=><li key={item.id}>
        <a href={"/?view=threads&thread="+encodeURIComponent(item.id)}>{item.title}</a>
      </li>)}</ul>:<p className="muted">No threads linked to this project yet.</p>}
  </section>;
}

type ContributionDecision = "approve"|"verify"|"reject";
type Contribution = Timeline["events"][number] & {project:{id:string;name:string}};
type ContributionPage = {count:number;events:Contribution[]};

export function useAgentContributions(page=0,project="",enabled=true) {
  const params=new URLSearchParams({state:"pending",offset:String(page*50)});
  if(project)params.set("project",project);
  return useQuery({queryKey:["agent-contributions",page,project],queryFn:()=>api<ContributionPage>("agent-contributions?"+params),enabled});
}

function invalidateContributions(client:ReturnType<typeof useQueryClient>) {
  return Promise.all(["agent-contributions","project","projects","memory"].map(key=>client.invalidateQueries({queryKey:[key]})));
}

function ContributionDetails({ev,children,reviewBusy,reviewContribution,inspect}:{
  ev:Timeline["events"][number];children?:ReactNode;reviewBusy:boolean;
  reviewContribution?:(source:string,decision:ContributionDecision)=>Promise<void>;
  inspect?:(source:string)=>void;
}) {
  const canReview=(ev.kind==="agent_decision"&&ev.agent_state==="proposed")||(ev.kind==="agent_handoff"&&ev.agent_state==="agent_reported");
  return <div className="memory-detail stack">
    {ev.handoff?.goal&&<p className="preline"><strong>Goal</strong><br/>{ev.handoff.goal}</p>}
    <p className="preline">{ev.handoff?.summary??((ev.kind==="agent_handoff"||ev.kind==="agent_decision")?ev.body.split("\n").slice(1).join("\n")||ev.body:ev.body)}</p>
    {children}
    {!!ev.handoff?.observations?.length&&<div><h3>Observations</h3><ul>{ev.handoff.observations.map((item,i)=><li key={i}>{item}</li>)}</ul></div>}
    {!!ev.handoff?.decisions?.length&&<div><h3>Decisions</h3><ul>{ev.handoff.decisions.map((item,i)=><li key={i}>{item}</li>)}</ul></div>}
    {!!ev.handoff?.blockers?.length&&<div><h3>Blockers</h3><ul>{ev.handoff.blockers.map((item,i)=><li key={i}>{item}</li>)}</ul></div>}
    {!!ev.handoff?.artifacts?.length&&<div><h3>Artifacts</h3><ul>{ev.handoff.artifacts.map((artifact,i)=><li key={i}>{artifact}</li>)}</ul></div>}
    {!!ev.handoff?.tests?.length&&<div><h3>Reported checks</h3><ul>{ev.handoff.tests.map((check,i)=><li key={i}>{check}</li>)}</ul></div>}
    {!!ev.handoff?.refs?.length&&<div><h3>References</h3><ul>{ev.handoff.refs.map((ref,i)=><li key={i}>{ref}</li>)}</ul></div>}
    {ev.handoff?.remaining&&<p className="preline"><strong>Remaining work</strong><br/>{ev.handoff.remaining}</p>}
    {ev.handoff?.next_action&&<p className="preline"><strong>Next action</strong><br/>{ev.handoff.next_action}</p>}
    {canReview&&reviewContribution&&<div className="inline">
      <Button variant="outline" disabled={reviewBusy} onClick={()=>void reviewContribution(ev.source,ev.kind==="agent_decision"?"approve":"verify")}>
        {ev.kind==="agent_decision"?"Approve decision":"Verify handoff"}
      </Button>
      <Button variant="ghost" disabled={reviewBusy} onClick={()=>void reviewContribution(ev.source,"reject")}>Reject</Button>
    </div>}
    <div className="inline">
      <SourceEvidenceLink source={ev.source} inspect={inspect}>View evidence</SourceEvidenceLink>
      {safeLink(ev.url)&&!ev.url.startsWith("/")&&<a href={safeLink(ev.url)} target="_blank" rel="noreferrer">Open original</a>}
    </div>
  </div>;
}

export function AgentMemoryPanel({project,setProject}:{project:string;setProject:(id:string)=>void}) {
  const [page,setPage]=useState(0);
  const [reviewBusy,setReviewBusy]=useState(false);
  const [reviewError,setReviewError]=useState<unknown>();
  const client=useQueryClient();
  const pending=useAgentContributions(page,project);
  const count=pending.data?.count;
  useEffect(()=>{
    if(count!==undefined&&page*50>=count&&page>0)setPage(Math.max(0,Math.ceil(count/50)-1));
  },[count,page]);
  async function reviewContribution(source:string,decision:ContributionDecision) {
    setReviewBusy(true);setReviewError(undefined);
    try {
      await api(`agent-contributions/${source}/${decision}`,"POST");
      await invalidateContributions(client);
    }catch(e){setReviewError(e);}
    finally{setReviewBusy(false);}
  }
  const scopes=useQuery({queryKey:["agent-grants"],queryFn:()=>api<{agent:string;project:string|null;expires_at:string}[]>("agent-grants")});
  const projects=useQuery({queryKey:["projects",0],queryFn:()=>api<Project[]>("projects?offset=0")});
  const active=scopes.data?.filter(grant=>!grant.expires_at||new Date(grant.expires_at).getTime()>Date.now());
  return <div className="project-overview" aria-label="Agent memory">
    <div className="stack">
      <p className="muted">Review what connected agents contributed and see when they retrieved context.</p>
      <section className="stack" aria-label="Contribution review">
        <div className="memory-project-heading"><h2>Pending contributions</h2>
          <label className="field"><span>Project</span><select aria-label="Project" value={project} onChange={event=>{setProject(event.target.value);setPage(0);}}>
            <option value="">All projects</option>
            {projects.data?.map(item=><option key={item.id} value={item.id}>{item.name}</option>)}
          </select></label>
        </div>
        <Problem error={pending.error||reviewError}/>
        {pending.isPending&&<p role="status">Loading contributions…</p>}
        {count===0&&<p className="muted">No pending contributions.</p>}
        <ul className="memory-items">{pending.data?.events.map(ev=><li key={ev.source}>
          <div className="memory-item">
            <strong>{ev.title}</strong>
            <small>{ev.kind==="agent_decision"?"Proposed decision":"Agent report"} from {memoryAgents[ev.agent??""]??"connected agent"} · {date(ev.occurred_at,true)}</small>
            <a href={"/?view=memory&panel=overview&project="+encodeURIComponent(ev.project.id)+"#project-memory"}>{ev.project.name}</a>
          </div>
          <ContributionDetails ev={ev} reviewBusy={reviewBusy} reviewContribution={reviewContribution}/>
        </li>)}</ul>
        {(page>0||(count??0)>50)&&<Pages page={page} size={50} count={(count??0)-(page+1)*50>0?50:0} setPage={setPage}/>}
      </section>
      <RetrievalLog expanded/>
    </div>
    <aside className="project-aside stack" aria-label="Agent access">
      <h3>Connected agents</h3>
      <Problem error={scopes.error}/>
      {scopes.isPending&&<p role="status">Loading access…</p>}
      {active?.length===0&&<p className="muted">No active agent grants.</p>}
      {!!active?.length&&<ul className="memory-items">{active.map(grant=><li key={grant.agent+"|"+grant.project}>
        <div className="memory-item">{memoryAgents[grant.agent]??pretty(grant.agent)}
          <p className="muted">Reads project context and contributes reports for review. Personal sources are outside this grant.</p>
          <small>{grant.project?(projects.data?.find(item=>item.id===grant.project)?.name??"Project-only access"):"Workspace access"}{grant.expires_at?" · Expires "+date(grant.expires_at):""}</small>
        </div>
      </li>)}</ul>}
      <a href="/?view=settings#connections">Manage agent access</a>
    </aside>
  </div>;
}

function AgentSessions({project}:{project:string}) {
  const [open,setOpen]=useState(false),[page,setPage]=useState(0);
  const timeline=useQuery({
    queryKey:["project-agent-sessions",project,page],
    queryFn:()=>api<Timeline>(`projects/${project}?view=sources&offset=${page*50}`),
    enabled:open,
  });
  const events=timeline.data?.events??[];
  const sessions=events.filter(event=>event.agent_session);
  return <Disclosure label="Agent contribution details" onOpenChange={setOpen}>
    <Problem error={timeline.error}/>
    {open&&timeline.isPending&&<p role="status">Loading agent contributions…</p>}
    {timeline.data&&!sessions.length&&<p className="muted">No agent sessions on this page.</p>}
    <ul className="history">{sessions.map(event=><li key={event.source}>
      <a className="preline" href={"/?view=memory&source="+event.source}>{event.title}</a>
      <small>{event.agent_session}</small>
    </li>)}</ul>
    {(page>0||events.length>=50)&&<Pages page={page} size={50} count={events.length} setPage={setPage}/>}
  </Disclosure>;
}

export async function macLauncher<T>(path:string, body:unknown, timeoutMs=8000):Promise<T> {
  let response:Response;
  try {
    response=await fetch("http://127.0.0.1:8319/"+path,{method:"POST",headers:{"Content-Type":"application/json"},
      body:JSON.stringify(body),signal:AbortSignal.timeout(timeoutMs)});
  } catch {
    throw new Error("The local Mac helper isn’t running. Run python3 scripts/agent_launcher.py install in the Continuum folder.");
  }
  const data=await response.json().catch(()=>null);
  if(!response.ok)throw new Error(data?.error??"The Mac helper couldn't complete this request.");
  return data as T;
}

export function AgentConnections() {
  const client=useQueryClient();
  const [pair,setPair]=useState<{agent:string;hash:string}>();
  const [project,setProject]=useState(""),[projectPage,setProjectPage]=useState(0);
  const [advancedOpen,setAdvancedOpen]=useState(false);
  const grants=useQuery({queryKey:["agent-grants"],queryFn:()=>api<{agent:string;project:string|null;expires_at:string}[]>("agent-grants")});
  const projects=useQuery({queryKey:["projects",projectPage],queryFn:()=>api<Project[]>("projects?offset="+projectPage*100),enabled:!pair&&advancedOpen});
  const [notice,setNotice]=useState("");
  const [problem,setProblem]=useState<unknown>();
  const [busy,setBusy]=useState(false);
  const section=useRef<HTMLElement>(null);
  useEffect(()=>{
    const params=new URLSearchParams(window.location.search);
    const agent=params.get("connectAgent")??"", hash=params.get("connectHash")??"";
    if(params.get("connectScope")==="all"&&Object.hasOwn(memoryAgents,agent)&&/^[a-f0-9]{64}$/.test(hash)) {
      setPair({agent,hash});
      section.current?.focus();
    }
  },[]);
  function clearPair() {
    const url=new URL(window.location.href);
    for(const name of ["connectAgent","connectHash","connectScope"])url.searchParams.delete(name);
    window.history.replaceState(window.history.state,"",url);
    setPair(undefined);
  }
  async function connect(agent:string) {
    if(busy)return;
    setBusy(true);setProblem(undefined);setNotice("");
    try {
      const {tokenHash}=pair?{tokenHash:pair.hash}:await macLauncher<{tokenHash:string}>("prepare",{agent});
      await api(`agent-grants/${agent}`,"POST",{tokenHash});
      await client.invalidateQueries({queryKey:["agent-grants"]});
      if(pair) {
        clearPair();
        setNotice(memoryAgents[agent]+" MCP access approved. Return to your setup command.");
      } else {
        await macLauncher("launch",{tokenHash});
        setNotice(memoryAgents[agent]+" connected via MCP. Start any session—no extra terminal window needs to stay open.");
      }
    } catch(e) {setProblem(e);} finally {setBusy(false);}
  }
  async function disconnect(agent:string) {
    if(busy)return;
    setBusy(true);setProblem(undefined);setNotice("");
    try {
      await api(`agent-grants/${agent}`,"DELETE");
      await client.invalidateQueries({queryKey:["agent-grants"]});
      setNotice(memoryAgents[agent]+" disconnected.");
    } catch(e) {setProblem(e);} finally {setBusy(false);}
  }
  return <section className="flat-section stack agent-connections" tabIndex={-1} ref={section}>
    <h2>Connect coding agents</h2>
    <div className="stack">
      <p>Give your local Codex, Claude Code, or Cursor / Grok Build sessions persistent MCP access to read project memory and contribute handoffs across sessions.</p>
      {pair&&<p>Check that your setup command shows code <strong>{pair.hash.slice(-8)}</strong>.</p>}
      <Problem error={grants.error}/>
      <ul className="settings-list">
        {(pair?[pair.agent]:Object.keys(memoryAgents)).map(agent=>{
          const grant=grants.data?.find(item=>item.agent===agent&&!item.project);
          const active=!!grant&&Date.parse(grant.expires_at)>Date.now();
          const expired=!!grant&&!active;
          return <li key={agent} className="settings-row">
            <div>
              <h3>{memoryAgents[agent]}</h3>
              <small>{active?`Connected · Expires ${date(grant.expires_at,true)}`:expired?`Expired ${date(grant.expires_at,true)}`:"Not connected"}</small>
            </div>
            <div className="inline">
              {active&&!pair&&<span className="pill state-connected"><span/>Connected</span>}
              <Button variant={active?"outline":undefined} disabled={busy} onClick={()=>void connect(agent)}>
                {active&&!pair?`Reconnect ${memoryAgents[agent]}`:`Connect ${memoryAgents[agent]}`}
              </Button>
              {grant&&!pair&&<Button variant="ghost" disabled={busy} onClick={()=>void disconnect(agent)}>Disconnect {memoryAgents[agent]}</Button>}
              {pair&&<Button variant="outline" disabled={busy} onClick={clearPair}>Cancel</Button>}
            </div>
          </li>;
        })}
      </ul>
      {!pair&&<p className="muted">Configures persistent MCP access for your local CLI or IDE sessions—no terminal stays open. For autonomous coding runs, open Coding sessions in Agents.</p>}
      {notice&&<p role="status">{notice}</p>}
      <Problem error={problem}/>
      {!pair&&<Disclosure label="Manual & project-scoped tokens" onOpenChange={setAdvancedOpen}>
        {advancedOpen&&<div className="stack">
          <AgentMemoryGrant/>
          <Problem error={projects.error}/>
          {!!projects.data?.length&&<Choices label="Limit access to a project" value={project} onChange={setProject} list
            options={[["","No project selected"],...projects.data.map(item=>[item.id,item.name] as const)]}/>}
          {(projectPage>0||(projects.data?.length??0)>=100)&&<Pages page={projectPage} size={100} count={projects.data?.length??0}
            setPage={next=>{setProjectPage(next);setProject("");}}/>}
          {project&&<div key={project} className="stack"><AgentMemoryGrant project={project}/><AgentSessions project={project}/></div>}
        </div>}
      </Disclosure>}
    </div>
  </section>;
}

function AgentMemoryGrant({project}:{project?:string}) {
  const client=useQueryClient();
  const grants=useQuery({queryKey:["agent-grants"],queryFn:()=>api<{agent:string;project:string|null;expires_at:string}[]>("agent-grants")});
  const [agent,setAgent]=useState("codex");
  const [token,setToken]=useState(""),[notice,setNotice]=useState(""),[busy,setBusy]=useState(false);
  const [error,setError]=useState<unknown>();
  const port=typeof window!=="undefined"&&window.location.port?window.location.port:"3000";
  const command="python3 scripts/agent_memory.py connect "+agent;
  const mcpCommand=`python3 scripts/agent_memory.py mcp-install ${agent} --api-port ${port}${agent==="codex"||agent==="claude-code"||agent==="cursor"?" --apply":""}`;
  const grant=grants.data?.find(item=>item.agent===agent&&(item.project??undefined)===project);
  const active=!!grant&&Date.parse(grant.expires_at)>Date.now();
  async function copy(text:string, label:string) {
    try { await navigator.clipboard.writeText(text); setError(undefined); setNotice(label+" copied."); }
    catch { setError(new Error("Copy the text shown above.")); }
  }
  async function change(revoke:boolean) {
    setBusy(true);setError(undefined);setNotice("");
    try {
      const result=await api<{token:string}>(`${project?`projects/${project}/`:""}agent-grants/${agent}`,revoke?"DELETE":"POST");
      setToken(revoke?"":result.token);
      await client.invalidateQueries({queryKey:["agent-grants"]});
      setNotice(revoke?memoryAgents[agent]+" token revoked.":"Copy the token now. It is only shown once.");
    } catch(e) {setError(e);} finally {setBusy(false);}
  }
  return <section className="stack grant-card" aria-label={project?"Project-only access":"Workspace access"}>
    <h3>{project?"Project-only access":"Workspace access"}</h3>
    <p className="muted">{project?"Read and contribute handoffs for this project.":"Read and contribute handoffs across current and future projects."}</p>
    <Choices label="Agent" value={agent} disabled={busy} options={Object.entries(memoryAgents)}
      onChange={value=>{setAgent(value);setToken("");setNotice("");setError(undefined);}}/>
    <Problem error={grants.error}/>
    {grant?<p role="status">{active?"Expires":"Expired"} {date(grant.expires_at,true)}</p>:grants.data&&<p>Access is off.</p>}
    {!project&&<Disclosure label="Manual setup"><p>Register Continuum MCP automatically via browser pairing (persists across sessions):</p><code>{command}</code>
      <p>Or configure {memoryAgents[agent]} stdio MCP using a token below:</p><code>{mcpCommand}</code>
      <div className="inline">
        <Button variant="outline" onClick={()=>void copy(command,"MCP pair command")}>Copy pair command</Button>
        <Button variant="outline" onClick={()=>void copy(mcpCommand,"MCP command")}>Copy MCP command</Button>
      </div></Disclosure>}
    <div className="inline">
      <Button variant="outline" disabled={busy} onClick={()=>void change(false)}>{active?"Replace":"Issue"} {memoryAgents[agent]} token</Button>
      <Button variant="outline" disabled={busy||!grant} onClick={()=>void change(true)}>Revoke {memoryAgents[agent]} token</Button>
    </div>
    {token&&<div className="stack">
      <label className="field"><span>{memoryAgents[agent]} token</span><Input value={token} readOnly autoComplete="off" onFocus={event=>event.target.select()}/></label>
      <div className="inline">
        <Button variant="outline" onClick={()=>void copy(token,"Token")}>Copy token</Button>
        <Button variant="outline" onClick={()=>void copy(mcpCommand,"MCP command")}>Copy MCP setup</Button>
      </div>
      <small className="muted">Export <code>CONTINUUM_AGENT_TOKEN</code> in your shell and run <code>{mcpCommand}</code>.</small>
    </div>}
    {notice&&<p role="status">{notice}</p>}
    <Problem error={error}/>
  </section>;
}
