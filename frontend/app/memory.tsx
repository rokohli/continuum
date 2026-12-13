"use client";

import {useEffect, useLayoutEffect, useRef, useState, type FormEvent} from "react";
import {useQuery, useQueryClient} from "@tanstack/react-query";
import {Button, Input, Textarea} from "../components/ui";
import {api, date, pretty, safeLink, type Memory, type Source} from "./api";
import {ImportedConversation, ProjectTimelines, RetrievalLog} from "./imports";
import "./memory.css";

const views=["Browse","Graph","Timeline","Agent memory"] as const;
type MemoryViewName=(typeof views)[number];
type MemoryQuery={question:string;provider:string;entity:string;recentEntity?:string;from?:string;to?:string};
type CloudDisclosure={endpoint:string;payload:string;token:string};
type SearchAnswer={
  answer:string; citations:Source[]; results:Source[]; status:string; warning:string;
  cloudDisclosure?:CloudDisclosure;
  context:{ambiguous?:boolean;projects?:{id:string;name:string}[]};
};

const categories=["semantic","episodic","operational","preference"];
const providers={files:"Local files",chatgpt:"ChatGPT",claude:"Claude",github:"GitHub",gmail:"Gmail",calendar:"Calendar"};

function Problem({error}:{error:unknown}) {
  return error?<p role="alert" className="form-error">{error instanceof Error?error.message:"Memory is unavailable"}</p>:null;
}

export function MemoryView({notify,open,initialQuery}:{notify:(message:string)=>void;open:(id:string)=>void;initialQuery:string}) {
  const [location,setLocation]=useState({source:"",conversation:"",project:""});
  const [view,setView]=useState<MemoryViewName>("Browse");
  const [project,setProject]=useState("");
  const [memoryRevision,setMemoryRevision]=useState(0);
  useEffect(()=>{
    const params=new URLSearchParams(window.location.search);
    const requested=params.get("project")??"";
    const project=/^[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}$/i.test(requested)?requested:"";
    setLocation({source:params.get("source")??"",conversation:params.get("conversation")??"",project});
    if(project){setProject(project);setView("Timeline");}
  },[]);
  return <div className="memory-explorer stack">
    <div className="tabs memory-views" role="group" aria-label="Memory views">{views.map(name=><Button key={name}
      aria-pressed={view===name} variant={view===name?"outline":"ghost"} onClick={()=>setView(name)}>{name}</Button>)}</div>
    {view==="Agent memory"?<section className="stack" aria-label="Agent memory">
      <p>See when a connected agent retrieved your context. Review its contributions in the project timeline.</p>
      <div className="inline"><Button variant="outline" onClick={()=>setView("Timeline")}>Project timeline</Button><a href="/?view=settings#connections">Manage agent access</a></div>
      <RetrievalLog/>
    </section>:<>
      <MemorySearch key={memoryRevision} project={project} initialQuery={initialQuery}/>
      {(location.source||location.conversation)&&<ImportedConversation source={location.source} conversation={location.conversation} onChanged={()=>setMemoryRevision(revision=>revision+1)}/>}
      {view==="Browse"?<MemoryRecords notify={notify} onMutation={()=>setMemoryRevision(revision=>revision+1)}/>:
        <ProjectTimelines open={open} project={project} onProject={setProject} view={view} onChanged={()=>setMemoryRevision(revision=>revision+1)}/>}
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

function MemoryRecords({notify,onMutation}:{notify:(message:string)=>void;onMutation:()=>void}) {
  const [category,setCategory]=useState(""),[history,setHistory]=useState(false),[filters,setFilters]=useState(false);
  const [selected,setSelected]=useState("");
  const [evidence,setEvidence]=useState(false);
  const [mode,setMode]=useState<"add"|"correct"|"delete"|"deleteSource">();
  const [busy,setBusy]=useState(false),[error,setError]=useState<unknown>();
  const client=useQueryClient();
  const records=useQuery({queryKey:["memory",category,history],queryFn:()=>api<Memory[]>("memory?"+new URLSearchParams({category,history:String(history)})),enabled:category!=="entities"});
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
    const statement=new FormData(event.currentTarget).get("statement");
    setBusy(true);
    setError(undefined);
    try {
      const result=await api<Memory>(mode==="add"?"memory":"memory/"+current?.id,mode==="add"?"POST":"PATCH",{statement});
      if(mode==="add")setCategory("");
      select(result?.id??"");
      onMutation();
      await client.invalidateQueries();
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
      await client.invalidateQueries();
      notify("Data deleted");
    } catch(error) {setError(error);} finally {setBusy(false);}
  }
  const statementEditor=<form className="stack" onSubmit={save}>
    <label className="field">Statement<Textarea key={mode} name="statement" maxLength={3000} defaultValue={mode==="add"?"":current?.statement} required autoFocus/></label>
    <div className="inline"><Button disabled={busy} type="submit">Save memory</Button><Button variant="ghost" disabled={busy} type="button" onClick={()=>setMode(undefined)}>Cancel</Button></div>
  </form>;
  return <section className="stack" aria-label="Browse memory">
    <div className="memory-project-heading">
      <h2>Saved knowledge</h2>
      <div className="inline">
        <Button variant="ghost" aria-expanded={filters} onClick={()=>setFilters(!filters)}>Browse filters{(category||history)?" (active)":""}</Button>
        <Button variant="ghost" disabled={busy} onClick={()=>{select("");setMode("add");}}>Add preference</Button>
      </div>
    </div>
    {filters&&<div className="inline memory-filters">
      <label className="field">Memory category<select value={category} onChange={event=>{setCategory(event.target.value);select("");}}>
        <option value="">All categories</option>{categories.map(category=><option key={category} value={category}>{pretty(category)}</option>)}
        <option value="entities">Entities</option>
      </select></label>
      {category!=="entities"&&<label className="check"><input type="checkbox" checked={history} onChange={event=>{setHistory(event.target.checked);select("");}}/> Include history</label>}
    </div>}
    {mode==="add"&&<div className="memory-detail stack">{statementEditor}</div>}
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
      {records.data?.length===0&&<p className="muted">No memories match this view.</p>}
      <div className="memory-browse">
        <ul className="memory-items">{records.data?.map(memory=><li key={memory.id}>
          <button type="button" className="memory-item" aria-expanded={selected===memory.id} aria-controls={selected===memory.id?"memory-inspector":undefined} disabled={busy}
            onClick={event=>{
              selectionTrigger.current=event.currentTarget;
              select(selected===memory.id?"":memory.id);
            }}>
            <span>{memory.statement}</span>
            <small>{pretty(memory.category)} · {date(memory.occurred_at??memory.created_at)}{memory.invalidated_at?" · Historical":""}</small>
          </button>
        </li>)}</ul>
        {current&&<aside className="memory-inspector stack" ref={inspector} id="memory-inspector" tabIndex={-1} role="region" aria-label="Selected memory">
          <div className="memory-project-heading">
            <p className="eyebrow">{pretty(current.category)}{current.invalidated_at?" · Historical":""}</p>
            <Button variant="ghost" disabled={busy} onClick={()=>{select("");selectionTrigger.current?.focus();}}>Close details</Button>
          </div>
          <h3 className="preline">{current.statement}</h3>
          {current.source_title&&<p className="muted">{current.source_title}</p>}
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
          {current.source&&evidence&&<ImportedConversation key={current.source} source={current.source} conversation="" onChanged={onMutation}/>}
        </aside>}
      </div>
    </>}
  </section>;
}
