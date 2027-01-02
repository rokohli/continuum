"use client";

import {useEffect, useLayoutEffect, useRef, useState, type FormEvent} from "react";
import {useQuery, useQueryClient} from "@tanstack/react-query";
import {Button, Input, Textarea} from "../components/ui";
import {api, date, pretty, safeLink, type Memory, type Source} from "./api";
import {Problem as SharedProblem} from "./components/shared";
import {DecisionResolution, ImportedConversation, ProjectTimelines, AgentMemoryPanel, RestoreSnapshotModal, useAgentContributions} from "./imports";
import {useAppNavigation} from "./navigation";
import {invalidateMemory} from "./query-keys";
import "./memory.css";

const views=["Timeline","Graph","Review","Agent memory"] as const;
type MemoryViewName=(typeof views)[number];
type MemoryQuery={question:string;provider:string;entity:string;recentEntity?:string;from?:string;to?:string};
type CloudDisclosure={endpoint:string;payload:string;token:string};
type SearchAnswer={
  answer:string; citations:Source[]; results:Source[]; status:string; warning:string;
  cloudDisclosure?:CloudDisclosure;
  context:{ambiguous?:boolean;projects?:{id:string;name:string}[]};
};

const conflicts=(items:Memory[])=>[...new Map(items.map(item=>[JSON.stringify([item.fact_project,item.fact_topic]),item])).values()];
const conflictKey=["memory","","false","review",0] as const;
const conflictPath="memory?category=&history=false&view=review&offset=0";
const providers={files:"Local files",chatgpt:"ChatGPT",claude:"Claude",github:"GitHub",gmail:"Gmail",calendar:"Calendar",continuum:"Saved notes"};
const provenanceLabel = (provenance?: string) => ({
  user: "Added by you",
  provider: "Verified outcome",
  observed_statement: "Observed in source",
  inference: "Inferred",
  assistant_claim: "Assistant note (unconfirmed)",
}[provenance ?? ""] ?? "Saved memory");

function Problem({error}:{error:unknown}) {
  return <SharedProblem error={error} fallback="Memory is unavailable"/>;
}

export function MemoryView({notify,open,initialQuery,ask}:{notify:(message:string)=>void;open:(id:string)=>void;initialQuery:string;ask:(project:string,name:string)=>void}) {
  const {memoryParams}=useAppNavigation();
  const [view,setView]=useState<MemoryViewName>("Timeline");
  const [project,setProject]=useState("");
  const [agentProject,setAgentProject]=useState("");
  const [memoryRevision,setMemoryRevision]=useState(0);
  useEffect(()=>{
    if(memoryParams.project)setProject(memoryParams.project);
    if(memoryParams.panel==="projects")setView("Graph");
  },[memoryParams.project,memoryParams.panel]);
  const changed=()=>setMemoryRevision(revision=>revision+1);
  const showingProject=!!memoryParams.project;
  const review=useQuery({queryKey:conflictKey,queryFn:()=>api<Memory[]>(conflictPath),enabled:!showingProject});
  const pending=useAgentContributions(0,"",!showingProject);
  const reviewCount=review.data?conflicts(review.data).length:0;
  const pendingCount=pending.data?.count??0;
  return <div className="memory-explorer stack">
    {!showingProject&&<div className="tabs memory-views" role="group" aria-label="Memory views">
      {views.map(name=><Button key={name} aria-pressed={view===name} variant={view===name?"outline":"ghost"} onClick={()=>{setProject("");setView(name);}}>
        {name}{name==="Review"&&reviewCount>0&&" · "+reviewCount+(review.data?.length===100?"+":"")}{name==="Agent memory"&&pendingCount>0&&<small> · {pendingCount}</small>}
      </Button>)}
    </div>}
    {(memoryParams.source||memoryParams.conversation)&&<ImportedConversation source={memoryParams.source} conversation={memoryParams.conversation} onChanged={changed}/>}
    {showingProject?<ProjectTimelines open={open} project={project} onProject={setProject} view="Timeline" onChanged={changed}
      initialPanel={memoryParams.panel==="overview"?"overview":"timeline"}
      ask={ask} search={scope=><MemorySearch key={memoryRevision} project={scope} initialQuery={initialQuery}/>}/>:
      view==="Agent memory"?<AgentMemoryPanel project={agentProject} setProject={setAgentProject}/>:
      view==="Review"?<MemoryRecords notify={notify} onMutation={changed} review/>:<>
        <MemorySearch key={memoryRevision} project={project} initialQuery={initialQuery}/>
        {view==="Timeline"?<MemoryRecords notify={notify} onMutation={changed} onRestored={setProject}/>:
          <ProjectTimelines open={open} project={project} onProject={setProject} view="Graph" onChanged={changed} ask={ask}/>}
      </>}
  </div>;
}

function MemorySearch({project,initialQuery}:{project:string;initialQuery:string}) {
  const [question,setQuestion]=useState(initialQuery),[filters,setFilters]=useState(false);
  const [provider,setProvider]=useState(""),[entity,setEntity]=useState(project),[from,setFrom]=useState(""),[to,setTo]=useState("");
  const [busy,setBusy]=useState(false),[error,setError]=useState<unknown>();
  const [review,setReview]=useState<{input:MemoryQuery;disclosure:CloudDisclosure}>();
  const [answer,setAnswer]=useState<SearchAnswer>();
  const [showResults,setShowResults]=useState(false);
  const projects=useQuery({queryKey:["project-filter"],queryFn:()=>api<{id:string;name:string}[]>("projects"),enabled:filters||!!entity});
  const scopedProject=projects.data?.find(item=>item.id===entity);
  const filterCount=Number(!!provider)+Number(!!entity)+Number(!!from)+Number(!!to);
  const searchGeneration=useRef(0);
  useLayoutEffect(()=>{
    searchGeneration.current++;
    setEntity(project);
    setAnswer(undefined);
    setReview(undefined);
    setError(undefined);
    setBusy(false);
  },[project]);
  async function search(input:MemoryQuery, cloudApproval?:string) {
    if (busy) return;
    const generation=++searchGeneration.current;
    setBusy(true);
    setError(undefined);
    setReview(undefined);
    try {
      const result=await api<SearchAnswer>("memory/search","POST",{...input,cloudApproval});
      if (generation!==searchGeneration.current) return;
      setAnswer(result);
      setShowResults(result.status==="sources");
      if(result.cloudDisclosure) setReview({input,disclosure:result.cloudDisclosure});
    } catch(error) {
      if (generation===searchGeneration.current) setError(error);
    } finally {
      if (generation===searchGeneration.current) setBusy(false);
    }
  }
  function submit(event:FormEvent<HTMLFormElement>) {
    event.preventDefault();
    void search({
      question,provider,entity,
      recentEntity:!answer?.context.ambiguous&&answer?.context.projects?.length===1?answer.context.projects[0].id:undefined,
      from:from?new Date(from+"T00:00:00").toISOString():undefined,
      to:to?new Date(to+"T00:00:00").toISOString():undefined,
    });
  }
  return <section className="stack" aria-label="Search memory">
    <form className="stack" onSubmit={submit}>
      <div className="search-form">
        <Input type="search" aria-label="Ask your memory" disabled={busy} value={question} onChange={event=>{setQuestion(event.target.value);setReview(undefined);}}
          placeholder="Search decisions, projects, and conversations" required maxLength={1000}/>
        <Button disabled={busy} type="submit">{busy?"Searching…":"Search"}</Button>
        <Button variant="ghost" type="button" aria-expanded={filters} onClick={()=>setFilters(!filters)}>Search filters{filterCount>0?" ("+filterCount+")":""}</Button>
      </div>
      {scopedProject&&!filters&&<p className="muted">Searching {scopedProject.name}</p>}
      {filters&&<div className="inline memory-filters">
        <label className="field">Source<select disabled={busy} value={provider} onChange={event=>{setProvider(event.target.value);setReview(undefined);}}>
          <option value="">All sources</option>{Object.entries(providers).map(([id,name])=><option key={id} value={id}>{name}</option>)}
        </select></label>
        {!!projects.data?.length&&<label className="field">Project<select disabled={busy} value={entity} onChange={event=>{setEntity(event.target.value);setReview(undefined);}}>
          <option value="">All projects</option>{projects.data.map(item=><option key={item.id} value={item.id}>{item.name}</option>)}
        </select></label>}
        <label className="field">From<Input type="date" disabled={busy} value={from} onChange={event=>{setFrom(event.target.value);setReview(undefined);}}/></label>
        <label className="field">Before<Input type="date" disabled={busy} value={to} onChange={event=>{setTo(event.target.value);setReview(undefined);}}/></label>
        <Problem error={projects.error}/>
      </div>}
    </form>
    {review&&<section className="answer stack" aria-label="Cloud disclosure review">
      <h2>Review cloud synthesis</h2>
      <p>This request will send the question and the passages below to {review.disclosure.endpoint} to order the supporting evidence.</p>
      <pre className="preline break-words">{review.disclosure.payload}</pre>
      <div className="inline">
        <Button type="button" onClick={()=>void search(review.input,review.disclosure.token)}>Approve this request</Button>
        <Button type="button" variant="ghost" onClick={()=>setReview(undefined)}>Keep local excerpts</Button>
      </div>
    </section>}
    <Problem error={error}/>
    {busy&&<p role="status" className="muted">Searching your memory…</p>}
    {answer&&<div className="answer stack" aria-live="polite">
      <h2>Answer</h2>
      <p className="preline">{answer.answer}</p>
      {answer.warning&&<p className="muted">{answer.warning}</p>}
      {!!answer.context.projects?.length&&<p className="muted">Project · {answer.context.projects.map(item=>item.name).join(", ")}</p>}
      {!!answer.citations.length&&<><h3>Supporting sources</h3><Evidence sources={answer.citations} cited/></>}
      {!!answer.results.length&&<div className="stack">
        <Button variant="ghost" aria-expanded={showResults} onClick={()=>setShowResults(!showResults)}>Related sources ({answer.results.length})</Button>
        {showResults&&<Evidence sources={answer.results}/>}
      </div>}
    </div>}
  </section>;
}

function Evidence({sources,cited=false}:{sources:Source[];cited?:boolean}) {
  return <ul className="memory-items source-evidence">{sources.map((source,index)=><li key={source.id}>
    <strong>{cited&&"["+(index+1)+"] "}{source.title}</strong>
    {(cited&&source.evidence?.length?source.evidence.map(span=>span.text):[source.body]).map((text,index)=><p className="preline" key={index}>{text}</p>)}
    <small>{date(source.occurred_at,true)}</small> · <a aria-label={"Open source "+source.title} href={safeLink(source.url)??"/?view=memory&source="+source.id}>Open source</a>
  </li>)}</ul>;
}

function MemoryRecords({notify,onMutation,onRestored,review=false}:{notify:(message:string)=>void;onMutation:()=>void;onRestored?:(projectId:string)=>void;review?:boolean}) {
  const [category,setCategory]=useState(""),[history,setHistory]=useState(false);
  const [restoreOpen,setRestoreOpen]=useState(false);
  const [selected,setSelected]=useState("");
  const [offset,setOffset]=useState(0);
  const [evidence,setEvidence]=useState(false);
  const [mode,setMode]=useState<"add"|"addNote"|"correct"|"delete"|"deleteSource">();
  const [busy,setBusy]=useState(false),[error,setError]=useState<unknown>();
  const client=useQueryClient();
  const recordView=review?"review":category==="decisions"?"decisions":"";
  const records=useQuery({queryKey:["memory",category,String(history),recordView,offset],queryFn:()=>api<Memory[]>("memory?"+new URLSearchParams({
    category:category==="decisions"?"":category,history:String(history),view:recordView,offset:String(offset),
  })),enabled:category!=="entities"});
  const projects=useQuery({queryKey:["project-filter"],queryFn:()=>api<{id:string;name:string}[]>("projects"),enabled:mode==="add"||mode==="addNote"});
  const entities=useQuery({
    queryKey:["entities"],queryFn:()=>api<{id:string;kind:string;name:string;evidence_count:number}[]>("entities"),enabled:category==="entities",
  });
  const current=records.data?.find(memory=>memory.id===selected);
  const inspector=useRef<HTMLElement>(null);
  const selectionTrigger=useRef<HTMLButtonElement>(null);
  useEffect(()=>{
    if(selected)inspector.current?.focus();
  },[selected]);
  function select(id:string) {
    setSelected(id);
    setMode(undefined);
    setError(undefined);
    setEvidence(false);
  }
  async function save(event:FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const form=new FormData(event.currentTarget);
    const statement=form.get("statement");
    const adding=mode==="add"||mode==="addNote";
    const payload=adding?{
      statement,
      title:String(form.get("title")??"").trim()||undefined,
      kind:String(form.get("kind")??"").trim()||undefined,
      project:String(form.get("project")??"").trim()||undefined,
    }:{statement};
    setBusy(true);
    setError(undefined);
    try {
      const result=await api<Memory>(adding?"memory":"memory/"+current?.id,adding?"POST":"PATCH",payload);
      if(adding)setCategory("");
      select(result?.id??"");
      onMutation();
      await invalidateMemory(client);
      notify("Memory saved");
    } catch(error) {setError(error);} finally {setBusy(false);}
  }
  async function remove() {
    if(!current)return;
    setBusy(true);
    setError(undefined);
    try {
      await api(mode==="deleteSource"?"sources/"+current.source:"memory/"+current.id,"DELETE");
      select("");
      onMutation();
      await invalidateMemory(client);
      notify("Data deleted");
    } catch(error) {setError(error);} finally {setBusy(false);}
  }
  const adding=mode==="add"||mode==="addNote";
  const statementEditor=<form className="stack" onSubmit={save}>
    {adding&&<div className="inline">
      <label className="field">Type<select name="kind" defaultValue={mode==="add"?"preference":"note"}>
        <option value="preference">Preference</option>
        <option value="note">Fact / Note</option>
        <option value="decision">Decision</option>
        <option value="commitment">Work / Commitment</option>
      </select></label>
      <label className="field">Title (optional)<Input name="title" maxLength={160} placeholder={mode==="add"?"Saved preference":"Note title"}/></label>
      {!!projects.data?.length&&<label className="field">Project (optional)<select name="project" defaultValue="">
        <option value="">Personal / All</option>
        {projects.data.map(item=><option key={item.id} value={item.id}>{item.name}</option>)}
      </select></label>}
    </div>}
    <label className="field">Statement<Textarea key={mode} name="statement" maxLength={3000} defaultValue={adding?"":current?.statement} required autoFocus/></label>
    <div className="inline"><Button disabled={busy} type="submit">Save memory</Button><Button variant="ghost" disabled={busy} type="button" onClick={()=>setMode(undefined)}>Cancel</Button></div>
  </form>;
  const today=new Date();
  const yesterday=new Date(today);
  yesterday.setDate(today.getDate()-1);
  const dayFormat=new Intl.DateTimeFormat(undefined,{dateStyle:"medium"});
  const datedRecords=records.data?.map((memory,index,all)=>{
    const day=new Date(memory.occurred_at??memory.created_at);
    const last=all[index-1];
    const previous=last&&new Date(last.occurred_at??last.created_at).toDateString();
    return {memory,heading:day.toDateString()===previous?null:day.toDateString()===today.toDateString()?"Today":
      day.toDateString()===yesterday.toDateString()?"Yesterday":dayFormat.format(day)};
  });
  return <section className="stack" aria-label={review?"Memory review":"Browse memory"}>
    <div className="memory-project-heading">
      <h2>{review?"Decision conflicts":"Saved knowledge"}</h2>
      {!review&&<div className="inline">
        {category!=="entities"&&<label className="check"><input type="checkbox" checked={history} onChange={event=>{setHistory(event.target.checked);setOffset(0);select("");}}/> Include history</label>}
        <Button variant="ghost" disabled={busy} onClick={()=>{select("");setMode("add");}}>Add preference</Button>
        <Button variant="ghost" disabled={busy} onClick={()=>{select("");setMode("addNote");}}>Add note</Button>
        <Button variant="ghost" disabled={busy} onClick={()=>setRestoreOpen(true)}>Restore snapshot</Button>
      </div>}
    </div>
    {restoreOpen&&<RestoreSnapshotModal onClose={()=>setRestoreOpen(false)} onRestored={projectId=>{onMutation();onRestored?.(projectId);}}/>}
    {review?<p className="muted">Compare competing decisions and choose which statement should stay current.</p>:
    <div className="tabs memory-facets" role="group" aria-label="Filter timeline">
      {[["","All"],["decisions","Decisions"],["entities","Entities"],["preference","Preferences"],["operational","Work"],["semantic","Facts"],["episodic","Events"]].map(([value,label])=>
        <Button key={value} variant="ghost" aria-pressed={category===value} onClick={()=>{setCategory(value);setOffset(0);select("");}}>{label}</Button>)}
    </div>}
    {adding&&<div className="memory-detail stack">{statementEditor}</div>}
    <Problem error={error||(category==="entities"?entities.error:records.error)}/>
    {category==="entities"?<>
      {entities.isPending&&<p role="status">Loading entities…</p>}
      {entities.data?.length===0&&<p className="muted">No entities yet.</p>}
      <ul className="memory-items">{entities.data?.map(entity=><li key={entity.id}>
        {entity.kind==="project"||entity.kind==="repository"?<a href={"/?view=memory&project="+entity.id+"#project-memory"}>{entity.name}</a>:<strong>{entity.name}</strong>}
        <p className="muted">{pretty(entity.kind)} · {entity.evidence_count} source references</p>
      </li>)}</ul>
    </>:<>
      {records.isPending&&<p role="status">Loading memory…</p>}
      {records.data?.length===0&&<p className="muted">{review?"No decision conflicts need review.":"No memories match this view."}</p>}
      {review?<div className="stack conflict-list">{conflicts(records.data??[]).map(memory=><article className="stack conflict-card" key={memory.id}>
        <header><p className="eyebrow">{memory.fact_project}</p><h3>{memory.fact_topic||"Decision conflict"}</h3></header>
        <DecisionResolution id={memory.id} chosen={false} expanded inline dates={new Map(records.data?.map(record=>[record.id,date(record.occurred_at??record.created_at)]))}
          onChanged={onMutation}/>
      </article>)}</div>:<div className="memory-browse">
        <ul className="memory-items memory-dated">{datedRecords?.map(({memory,heading})=><li key={memory.id}>
          {heading&&!review&&<p className="eyebrow memory-date">{heading}</p>}
          <button type="button" className="memory-item" aria-expanded={selected===memory.id} aria-controls={selected===memory.id?"memory-inspector":undefined} disabled={busy}
            onClick={event=>{
              selectionTrigger.current=event.currentTarget;
              select(selected===memory.id?"":memory.id);
            }}>
            <span className="eyebrow memory-kind">{memory.fact_type==="decision"?"Decision":memory.category==="preference"?"Preference":memory.category==="operational"?"Operational":"Fact"}</span>
            <span>{review&&memory.fact_topic?memory.fact_topic:memory.statement}</span>
            <small>{review?memory.fact_project:[memory.source_title,provenanceLabel(memory.provenance)].filter(Boolean).join(" · ")}{memory.invalidated_at?" · Historical":""}</small>
          </button>
        </li>)}</ul>
        {current&&<aside className="memory-inspector stack" ref={inspector} id="memory-inspector" tabIndex={-1} role="region" aria-label="Selected memory">
          <div className="memory-project-heading">
            <p className="eyebrow">{pretty(current.category)}{current.invalidated_at?" · Historical":""}</p>
            <Button variant="ghost" disabled={busy} onClick={()=>{select("");selectionTrigger.current?.focus();}}>Close details</Button>
          </div>
          <h3 className="preline">{current.statement}</h3>
          <p className="muted">{[provenanceLabel(current.provenance),current.source_title,current.fact_project].filter(Boolean).join(" · ")}</p>
          {mode==="correct"?statementEditor:mode==="delete"||mode==="deleteSource"?<div className="stack">
            <p>{mode==="deleteSource"?"Delete the source and its derived data from Continuum?":"Delete this memory from Continuum?"}</p>
            <div className="inline"><Button variant="danger" disabled={busy} onClick={()=>void remove()}>Confirm deletion</Button>
              <Button variant="ghost" disabled={busy} onClick={()=>setMode(undefined)}>Cancel</Button></div>
          </div>:<div className="inline">
            {current.source&&<Button variant="outline" aria-expanded={evidence} onClick={()=>setEvidence(!evidence)}>{evidence?"Close evidence":"View evidence"}</Button>}
            {safeLink(current.url)&&<a href={safeLink(current.url)} target="_blank" rel="noreferrer">Open original</a>}
            {!current.invalidated_at&&<Button variant="ghost" onClick={()=>setMode("correct")}>Correct</Button>}
            <Button variant="ghost" onClick={()=>setMode("delete")}>Delete memory</Button>
            {current.source&&<Button variant="ghost" onClick={()=>setMode("deleteSource")}>Delete source</Button>}
          </div>}
          {current.fact_type==="decision"&&(current.resolution==="needs_review"||current.owner_confirmed)&&
            <DecisionResolution key={current.id} id={current.id} chosen={!!current.owner_confirmed} expanded={review}
              onChanged={()=>{select("");onMutation();}}/>}
          {current.source&&evidence&&<dialog className="modal memory-evidence-dialog" aria-label="Memory evidence" ref={dialog=>{if(dialog&&!dialog.open)dialog.showModal();}} onClose={()=>setEvidence(false)}>
            <div className="panel-head"><h2>Memory evidence</h2><Button variant="ghost" onClick={event=>event.currentTarget.closest("dialog")?.close()}>Close evidence</Button></div>
            <div className="modal-body"><ImportedConversation key={current.source} source={current.source} conversation="" onChanged={onMutation}/></div>
          </dialog>}
        </aside>}
      </div>}
      {(offset>0||(records.data?.length??0)>=100)&&<div className="inline">
        <Button variant="outline" disabled={!offset||busy} onClick={()=>{setOffset(offset-100);select("");}}>Previous</Button>
        <Button variant="outline" disabled={(records.data?.length??0)<100||busy} onClick={()=>{setOffset(offset+100);select("");}}>Next</Button>
      </div>}
    </>}
  </section>;
}
