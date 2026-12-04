"use client";

import { useEffect, useState, type FormEvent, type ReactNode } from "react";
import { QueryClient, QueryClientProvider, useQuery, useQueryClient } from "@tanstack/react-query";
import { Activity, CalendarDays, Check, ChevronRight, Code2, Database, ExternalLink, GitPullRequest, Inbox, ListTodo, Mail, MessageSquareText, Plus, Search, Settings2, Sparkles, Unplug, X } from "lucide-react";
import { z } from "zod";
import { Button, Input, Textarea } from "../components/ui";
import { ApiError, api, date, kinds, pretty, runState, safeLink, statuses, tools, type Action, type Connection, type Memory, type Run, type Settings, type Source, type Summary, type Task, type TaskDetail, type View } from "./api";

import { ProactiveSettings, useBriefing, type BriefingPlan } from "./proactive";
import { ActionInbox, Assistant, type Turn } from "./assistant";
import { RunReview } from "./action-review";
import { PersonalActions } from "./personal-actions";
import { AgentConnections, ImportSettings, ImportedConversation, ProjectTimelines } from "./imports";

const nav = [
  {key:"home",name:"Home",icon:MessageSquareText}, {key:"agent",name:"Activity",icon:Activity},
  {key:"memory",name:"Memory",icon:Database}, {key:"settings",name:"Settings",icon:Settings2},
] as const;
const providerNames:Record<string,string> = {demo:"Demo",gmail:"Gmail",github:"GitHub",calendar:"Google Calendar",files:"Local files",chatgpt:"ChatGPT",claude:"Claude",manual:"Manual"};
const codingProviders={codex:"OpenAI Codex",claude:"Claude Code",grok:"Grok Build",antigravity:"Google Antigravity"} as const;
const labels:Record<View,{title:string; description:string}> = {
  home:{title:"Home",description:""},
  loops:{title:"Commitments",description:"Track commitments and suggested next steps."},
  memory:{title:"Memory",description:"Search decisions, conversations, and events with source evidence."},
  agent:{title:"Activity",description:"Track work in progress, review outcomes, and recover interrupted actions."},
  coding:{title:"Coding sessions",description:"Review coding runs and their receipts."},
  connections:{title:"Connections",description:"Choose the accounts and sources Continuum can access."},
  settings:{title:"Settings",description:"Manage inference, synchronization, and local data."},
};
const lowerView=()=>{const v=new URLSearchParams(window.location.search).get("view");return v==="activity"?"agent":v==="connections"?"settings":v && Object.hasOwn(labels,v)?v as View:"home";};
const errorText=(e:unknown)=>e instanceof Error?e.message:"Something went wrong";
type Notify=(message:string)=>void;

export default function Workspace(){
  const [client]=useState(()=>new QueryClient({defaultOptions:{queries:{retry:false,staleTime:3000}}}));
  return <QueryClientProvider client={client}><Shell/></QueryClientProvider>;
}
function Shell(){
  const [view,setView]=useState<View>("home");
  const [notice,setNotice]=useState("");
  const [turns,setTurns]=useState<Turn[]>([]);
  const [task,setTask]=useState("");
  const [newTask,setNewTask]=useState<string|null>(null);
  const [run,setRun]=useState("");
  const [workflowTask,setWorkflowTask]=useState("");
  const [selection,select]=useState<{id:string;kind:"workflow"|"run"}>();
  const [planner,setPlanner]=useState(false);
  const [briefingPlan,setBriefingPlan]=useState<BriefingPlan>();
  const [draft,setDraft]=useState<{task?:string;tool?:string;parentRun?:string}>();
  const client=useQueryClient();
  const me=useQuery({queryKey:["me"],queryFn:()=>api<{email:string;id:string}>("me")});
  const briefing=useBriefing(!!me.data);
  const summary=useQuery({queryKey:["overview"],queryFn:()=>api<Summary>("overview"),enabled:!!me.data});
  useEffect(()=>{
    setView(lowerView());
    const callback=()=>{setView(lowerView());select(undefined);setPlanner(false);};window.addEventListener("popstate",callback);
    const oauth=new URLSearchParams(window.location.search).get("oauth");
    if(oauth)setNotice(oauth==="connected"?"Account connected":"Authorization ended: "+oauth.replaceAll("-"," "));
    return ()=>window.removeEventListener("popstate",callback);
  },[]);
  useEffect(()=>{
    function command(event:KeyboardEvent){
      if((event.metaKey||event.ctrlKey)&&event.key.toLowerCase()==="k"){event.preventDefault();navigate("memory");}
    }
    window.addEventListener("keydown",command);return ()=>window.removeEventListener("keydown",command);
  },[]);
  useEffect(()=>{
    if(view==="settings"&&(window.location.hash==="#connections"||new URLSearchParams(window.location.search).get("view")==="connections")){
      document.getElementById("connections")?.scrollIntoView();
    }
  },[view]);
  useEffect(()=>{if(!notice)return;const timer=setTimeout(()=>setNotice(""),6000);return ()=>clearTimeout(timer);},[notice]);
  function navigate(v:View,project?:string){
    const url=v==="home"?"/":v==="agent"?"?view=activity":v==="connections"?"?view=settings#connections":"?view="+v;
    window.history.pushState({}, "",project?url+"&project="+encodeURIComponent(project)+"#project-memory":url);
    setView(v==="connections"?"settings":v);setTask("");setRun("");setDraft(undefined);setNewTask(null);setWorkflowTask("");select(undefined);setBriefingPlan(undefined);setPlanner(false);
  }
  function reviewWorkflow(id:string){setTask("");select({kind:"workflow",id});}
  function prepare(plan?:BriefingPlan, taskID=""){setTask("");setWorkflowTask(taskID);setBriefingPlan(plan);setPlanner(true);}
  async function mutate<T>(path:string,method:string,body?:unknown){
    const out=await api<T>(path,method,body);await client.invalidateQueries();return out;
  }
  async function demo(){
    try{await mutate("demo","POST",{});setNotice("Demo workspace loaded");}catch(e){setNotice(errorText(e));}
  }
  async function logout(){
    try{await api("me/logout","POST",{});client.clear();window.location.assign("/");}catch(e){setNotice(errorText(e));}
  }
  if(me.isPending)return <div className="splash"><Brand/><p>Opening your workspace…</p></div>;
  if(!me.data){
    if(me.error instanceof ApiError&&me.error.status===401)return <Auth done={()=>client.invalidateQueries({queryKey:["me"]})}/>;
    return <div className="splash"><Brand/><p role="alert">{errorText(me.error)}</p><Button onClick={()=>me.refetch()}>Retry</Button></div>;
  }
  const renderRun=(id:string)=><RunReview key={id} id={id} publish={()=>{setDraft({tool:"github.comment",parentRun:id});setRun("");}}/>;
  const renderReview=(value:NonNullable<typeof selection>)=>value.kind==="run"?renderRun(value.id):
    <PersonalActions key={value.id} initialWorkflow={value.id} onPrepared={id=>select({kind:"workflow",id})} openConnections={()=>navigate("connections")} openTask={setTask}/>;
  return <div className="shell">
    <aside className="sidebar">
      <Brand/>
      <nav className="nav-section" aria-label="Main navigation">
        {nav.map(n=><button key={n.key} className={(view===n.key||(n.key==="agent"&&["loops","coding"].includes(view)))?"nav active":"nav"} aria-label={n.name} aria-current={view===n.key?"page":undefined} onClick={()=>navigate(n.key)}><n.icon size={18}/><span>{n.name}</span></button>)}
      </nav>
      <div className="sidebar-bottom">
        <button className="profile" title="Account settings" onClick={()=>navigate("settings")}><b>{me.data.email.charAt(0).toUpperCase()}</b><span><strong>{me.data.email.split("@")[0]}</strong><small>{me.data.email}</small></span><ChevronRight size={14}/></button>
      </div>
    </aside>
    <div className="main-area">
      <main className={"content"+(view==="home"?" assistant-home":"")}>
        {view!=="home"&&<div className="heading"><div>{summary.data?.demo&&<span className="pill demo-pill"><span/> Demo workspace</span>}
          <h1>{labels[view].title}</h1>{labels[view].description&&<p>{labels[view].description}</p>}</div>
          {view==="loops"&&<Button onClick={()=>setNewTask("")}><Plus size={17}/> New task</Button>}
          {view==="coding"&&<div className="inline">
            <Button variant="outline" onClick={()=>prepare()}>Plan coding workflow</Button>
            <Button onClick={()=>setDraft({tool:"coding.run"})}><Plus size={17}/> New coding run</Button>
          </div>}
        </div>}
        {view==="home"&&<>
          <Assistant data={briefing.data} error={briefing.error} settings={()=>navigate("settings")}
            turns={turns} setTurns={setTurns} openTask={setTask} navigate={navigate} renderRun={renderRun}
            approvalCount={summary.data?.approval??0}/>
          <aside className="home-companion" aria-label="Daily briefing">
            <header className="home-companion-heading"><h2>Briefing</h2>{summary.data?.demo&&<span className="pill demo-pill"><span/> Demo workspace</span>}</header>
            <ActionInbox openTask={setTask} data={briefing.data} error={briefing.error} prepare={prepare} selection={selection} select={select} renderReview={renderReview} turns={turns}/>
            {summary.data&&!summary.data.demo&&!summary.data.hasSources&&<section className="panel settings-form stack" aria-label="Set up your workspace">
              <h3>Add your first source</h3>
              <p>Connect an account, choose local folders, or import past conversations so Home can use your context.</p>
              <div><Button onClick={()=>navigate("connections")}>Set up sources</Button></div>
              <details><summary>Try sample data</summary>
                <Button variant="outline" onClick={demo}>Load demo workspace</Button>
              </details>
            </section>}
          </aside>
        </>}
        {view==="loops"&&<Loops open={setTask}/>}
        {view==="memory"&&<MemoryView notify={setNotice} open={setTask}/>}
        {view==="agent"&&<>
          <ActionInbox openTask={setTask} selection={selection} select={select} renderReview={renderReview} activity/>
          <section className="stack other-tools"><h2>Other tools</h2><p className="muted">Plan an explicit action, manage commitments, or inspect a coding session.</p><div className="inline">
            <Button variant="outline" onClick={()=>prepare()}>Plan a workflow</Button>
            <Button variant="outline" onClick={()=>setDraft({})}>Prepare a single action</Button>
            <Button variant="outline" onClick={()=>navigate("loops")}>Commitments</Button>
            <Button variant="outline" onClick={()=>navigate("coding")}>Coding sessions</Button>
          </div></section>
        </>}
        {view==="coding"&&<Runs coding open={setRun} openWorkflow={reviewWorkflow}/>}
        {view==="settings"&&<div className="settings-layout">
          <nav className="settings-nav" aria-label="Settings sections">
            {["Connections","Folders","Imports","Monitoring","Models and privacy","Account"].map((label,i)=>
              <a key={label} href={"#"+["connections","folders","data-memory","monitoring","models-privacy","account"][i]}>{label}</a>)}
          </nav>
          <div className="stack settings-sections">
            <section className="stack" id="connections"><h2>Connections</h2><Connections demo={demo} notify={setNotice} group="providers"/><AgentConnections/></section>
            <section className="stack" id="folders"><h2>Folders</h2><Connections demo={demo} notify={setNotice} group="files"/></section>
            <ImportSettings notify={setNotice}/>
            <ProactiveSettings/>
            <SettingsView accountId={me.data.id} logout={logout} notify={setNotice}/>
          </div>
        </div>}
        {view==="coding"&&selection?.kind==="workflow"&&<Modal title="Coding workflow review" close={()=>select(undefined)}>{renderReview(selection)}</Modal>}
        {view!=="home"&&view!=="agent"&&view!=="coding"&&selection&&<div className="stack below">
          <div><Button variant="ghost" onClick={()=>select(undefined)}>Close review</Button></div>{renderReview(selection)}
        </div>}
      </main>
    </div>
    {task&&<TaskSheet id={task} close={()=>setTask("")} notify={setNotice} workflow={()=>prepare(undefined,task)} openWorkflow={reviewWorkflow} plan={(tool)=>{setDraft({task,tool});setTask("");}}/>}
    {planner&&<Modal title={view==="coding"?"Plan coding workflow":"Plan a workflow"} close={()=>setPlanner(false)}><PersonalActions key={workflowTask||briefingPlan?.suggestion}
      codingOnly={view==="coding"} initialTask={workflowTask} briefingPlan={briefingPlan} openConnections={()=>navigate("connections")} openTask={id=>{setPlanner(false);setTask(id);}}
      onPrepared={id=>{setPlanner(false);reviewWorkflow(id);}}/></Modal>}
    {newTask!==null&&<TaskEditor initialTitle={newTask} close={()=>setNewTask(null)} notify={setNotice}/>}
    {draft&&<DraftSheet {...draft} openConnections={()=>navigate("connections")} close={()=>setDraft(undefined)} created={id=>{setDraft(undefined);if(view!=="home")navigate(draft.tool==="coding.run"?"coding":"agent");setRun(id);}}/>}
    {run&&<Modal title="Action details" close={()=>setRun("")}>{renderRun(run)}</Modal>}
    {notice&&<div className="toast" role="status">{notice}<button aria-label="Dismiss notification" onClick={()=>setNotice("")}><X size={15}/></button></div>}
  </div>;
}

function Brand(){return <div className="brand"><div className="brand-mark"><Activity size={22}/></div><strong>Continuum</strong></div>;}
function Auth({done}:{done:()=>void}){
  const [mode,setMode]=useState("register"), [error,setError]=useState(""), [busy,setBusy]=useState(false);
  async function submit(e:FormEvent<HTMLFormElement>){
    e.preventDefault();setError("");const form=new FormData(e.currentTarget);
    const schema=z.object({email:z.email(),password:z.string().min(12,"Use at least 12 characters")});
    const p=schema.safeParse({email:form.get("email"),password:form.get("password")});
    if(!p.success){setError(p.error.issues[0].message);return;}
    setBusy(true);try{await api("auth/"+mode,"POST",p.data);done();}catch(e){setError(errorText(e));}finally{setBusy(false);}
  }
  return <main className="auth"><div className="auth-pane"><Brand/><div className="auth-copy"><div className="auth-symbol"><Activity size={70}/></div><h1>Keep track of what’s still open.</h1><p>Find decisions in your connected sources, review commitments, and approve next steps from one local workspace.</p></div><small>Personal memory and task management</small></div>
    <div className="auth-form"><div><h1>{mode==="register"?"Create your local account":"Sign in"}</h1><p>{mode==="register"?"Connect your accounts or load a synthetic workspace once you’re in.":"Open your Continuum workspace."}</p>
    <form onSubmit={submit}><Field label="Email address"><Input type="email" name="email" placeholder="you@example.com" autoComplete="email" required/></Field>
      <Field label="Password"><Input type="password" name="password" minLength={12} maxLength={256} autoComplete={mode==="register"?"new-password":"current-password"} placeholder="At least 12 characters" required/></Field>
      {error&&<p className="form-error" role="alert">{error}</p>}
      <Button disabled={busy} type="submit">{busy?"Please wait…":mode==="register"?"Create account":"Sign in"}</Button>
    </form><Button variant="ghost" onClick={()=>{setMode(mode==="register"?"login":"register");setError("");}}>{mode==="register"?"Already have an account? Sign in":"Create a local account"}</Button>
    </div></div></main>;
}
function Field({label,children}:{label:string;children:ReactNode}){return <label className="field"><span>{label}</span>{children}</label>;}
function ErrorLine({error}:{error:unknown}){if(!error)return null;return <p className="form-error" role="alert">{typeof error==="string"?error:errorText(error)}</p>;}
function Empty({title,text,children}:{title:string;text?:string;children?:ReactNode}){return <div className="empty"><div className="empty-icon"><Inbox size={22}/></div><strong>{title}</strong>{text&&<p>{text}</p>}{children}</div>;}
function Badge({state}:{state:string}){return <span className={"pill state-"+state}><span/>{pretty(state)}</span>;}
function SourceIcon({provider,size=16}:{provider:string;size?:number}){
  if(provider==="github"||provider==="issue"||provider==="pull")return <GitPullRequest size={size}/>;
  if(provider==="calendar"||provider==="event")return <CalendarDays size={size}/>;
  if(provider==="gmail"||provider==="mail")return <Mail size={size}/>;
  if(provider==="demo")return <Sparkles size={size}/>;
  return <ListTodo size={size}/>;
}
function TaskRows({tasks,open}:{tasks:Task[];open:(id:string)=>void}){
  if(!tasks.length)return <Empty title="No tasks here" text="New work and suggested commitments appear here."/>;
  return <ul className="task-list">{tasks.map(t=><li key={t.id}><button className="task-row" onClick={()=>open(t.id)}>
    <span className="tile neutral"><SourceIcon provider={t.origin}/></span><span className="task-name"><strong>{t.title}</strong><small>{t.project||providerNames[t.origin]||pretty(t.origin)}{t.due_at?" · Due "+date(t.due_at):""}</small></span>
    <Badge state={t.status}/><ChevronRight size={16} className="row-chevron"/>
  </button></li>)}</ul>;
}
function Loops({open}:{open:(id:string)=>void}){
  const [status,setStatus]=useState(""),[origin,setOrigin]=useState(""),[project,setProject]=useState(""),[kind,setKind]=useState(""),[priority,setPriority]=useState(""),[soon,setSoon]=useState(false),[page,setPage]=useState(0);
  const q=new URLSearchParams({status,origin,project,kind,priority,soon:String(soon),offset:String(50*page)});
  const tasks=useQuery({queryKey:["tasks",q.toString()],queryFn:()=>api<Task[]>("tasks?"+q),refetchInterval:5000});
  return <section className="panel"><div className="filters">
    <select aria-label="Status" value={status} onChange={e=>{setStatus(e.target.value);setPage(0);}}><option value="">All statuses</option>{["historical_candidate",...statuses].map(s=><option key={s} value={s}>{pretty(s)}</option>)}</select>
    <select aria-label="Source" value={origin} onChange={e=>{setOrigin(e.target.value);setPage(0);}}><option value="">All sources</option>{Object.entries(providerNames).map(([k,v])=><option key={k} value={k}>{v}</option>)}</select>
    <select aria-label="Task type" value={kind} onChange={e=>{setKind(e.target.value);setPage(0);}}><option value="">All types</option>{kinds.map(k=><option key={k} value={k}>{pretty(k)}</option>)}</select>
    <select aria-label="Priority" value={priority} onChange={e=>{setPriority(e.target.value);setPage(0);}}><option value="">Any priority</option><option value="1">High</option><option value="2">Normal</option><option value="3">Low</option></select>
    <Input aria-label="Project" placeholder="Filter project" value={project} onChange={e=>{setProject(e.target.value);setPage(0);}}/>
    <label className="check"><input type="checkbox" checked={soon} onChange={e=>{setSoon(e.target.checked);setPage(0);}}/> Due in 7 days</label>
  </div><ErrorLine error={tasks.error}/>{tasks.isPending?<p className="loading">Loading tasks…</p>:<TaskRows tasks={tasks.data??[]} open={open}/>}
  {(page>0||tasks.data?.length===50)&&<div className="panel-footer"><Button variant="outline" disabled={page===0} onClick={()=>setPage(page-1)}>Previous</Button><Button variant="outline" disabled={tasks.data?.length!==50} onClick={()=>setPage(page+1)}>Next</Button></div>}</section>;
}
function Modal({title,children,close}:{title:string;children:ReactNode;close:()=>void}){
  return <dialog open className="modal" ref={el=>{if(el?.open&&!el.matches(":modal")){el.close();el.showModal();}}} onCancel={e=>{e.preventDefault();close();}} aria-label={title}><div className="panel-head"><h2>{title}</h2><Button variant="ghost" className="icon" aria-label="Close" onClick={close}><X size={20}/></Button></div><div className="modal-body">{children}</div></dialog>;
}
function TaskEditor({task,initialTitle,close,notify}:{task?:Task;initialTitle?:string;close:()=>void;notify:Notify}){
  const client=useQueryClient();
  const [error,setError]=useState(""),[busy,setBusy]=useState(false);
  async function submit(e:FormEvent<HTMLFormElement>){
    e.preventDefault();const form=new FormData(e.currentTarget);const due=String(form.get("due")||"");
    setError("");setBusy(true);try{
      await api(task?"tasks/"+task.id:"tasks",task?"PATCH":"POST",{title:form.get("title"),description:form.get("description"),project:form.get("project"),kind:form.get("kind"),priority:Number(form.get("priority")),dueAt:due?new Date(due).toISOString():null});
      await client.invalidateQueries();notify(task?"Task updated":"Task created");close();
    }catch(e){setError(errorText(e));}finally{setBusy(false);}
  }
  return <Modal title={task?"Edit task":"New task"} close={close}><form className="stack" onSubmit={submit}>
    <Field label="Title"><Input name="title" maxLength={240} defaultValue={task?.title??initialTitle} required/></Field>
    <Field label="Description"><Textarea name="description" maxLength={12000} defaultValue={task?.description}/></Field>
    <div className="form-grid"><Field label="Project"><Input name="project" defaultValue={task?.project}/></Field><Field label="Type"><select name="kind" defaultValue={task?.kind||""}>{!task&&<option value="">Detect from task</option>}{kinds.map(k=><option value={k} key={k}>{pretty(k)}</option>)}</select></Field>
    <Field label="Priority"><select name="priority" defaultValue={task?.priority||2}><option value="1">High</option><option value="2">Normal</option><option value="3">Low</option></select></Field><Field label="Due date"><Input name="due" type="date" defaultValue={task?.due_at?.slice(0,10)}/></Field></div>
    <ErrorLine error={error}/><Button type="submit" disabled={busy}>{busy?"Saving…":"Save task"}</Button></form></Modal>;
}
function TaskSheet({id,close,plan,workflow,openWorkflow,notify}:{id:string;close:()=>void;plan:(tool?:string)=>void;workflow:()=>void;openWorkflow:(id:string)=>void;notify:Notify}){
  const [edit,setEdit]=useState(false),[dependencyEdit,setDependencyEdit]=useState(false),[error,setError]=useState(""),[busy,setBusy]=useState(false);
  const client=useQueryClient();
  const q=useQuery({queryKey:["task",id],queryFn:()=>api<TaskDetail>("tasks/"+id)});
  const t=q.data;
  async function change(status:string){
    setBusy(true);try{await api("tasks/"+id,"PATCH",{status});await client.invalidateQueries();notify("Task moved to "+pretty(status).toLowerCase());}catch(e){setError(errorText(e));}finally{setBusy(false);}
  }
  if(edit&&t)return <TaskEditor task={t} close={()=>setEdit(false)} notify={notify}/>;
  if(dependencyEdit&&t)return <DependencyEditor task={t} close={()=>setDependencyEdit(false)} notify={notify}/>;
  return <Modal title={t?.title??"Task details"} close={close}>
    <ErrorLine error={error||q.error}/>{q.isPending&&<p>Loading task…</p>}
    {t&&<div className="stack"><div className="inline"><Badge state={t.status}/><span>{pretty(t.kind)}</span>{t.due_at&&<span>Due {date(t.due_at)}</span>}</div>
      {t.description&&<p className="preline">{t.description}</p>}
      <div className="inline">
        {t.status==="historical_candidate"&&<Button disabled={busy} onClick={()=>change("open")}>Promote to open task</Button>}
        {t.status==="suggested"&&<Button disabled={busy} onClick={()=>change("open")}><Check size={16}/> Confirm</Button>}
        <Button variant="outline" onClick={()=>setEdit(true)}>Edit</Button>
        <Button variant="outline" disabled={t.status==="historical_candidate"} onClick={()=>plan(["coding","triage","review"].includes(t.kind)?"coding.run":undefined)}><Sparkles size={15}/> Prepare action</Button>
        {t.origin!=="demo"&&["open","in_progress","waiting","awaiting_review"].includes(t.status)&&<Button variant="outline" onClick={workflow}>Prepare workflow</Button>}
        {t.origin==="files"&&<Button variant="outline" onClick={()=>plan("email.draft")}>Prepare Gmail draft</Button>}
        <select aria-label="Change task status" disabled={busy} value={t.status} onChange={e=>change(e.target.value)}>{(t.status==="historical_candidate"?["historical_candidate","open","dismissed"]:statuses).map(s=><option value={s} key={s}>{s==="open"&&t.status==="historical_candidate"?"Promote to open task":pretty(s)}</option>)}</select>
      </div>
      <div><h3>Source evidence</h3>{t.evidence.length?<Sources sources={t.evidence}/>:<p className="muted">No imported evidence for this task.</p>}</div>
      {!!t.review_evidence?.length&&<div><h3>Later related evidence</h3><Sources sources={t.review_evidence}/></div>}
      {!!t.related?.length&&<div><h3>Related tasks</h3><ul className="history">{t.related.map(item=><li key={item.id}><span>{item.title}</span><small>{pretty(item.status)} · {pretty(item.origin)}</small></li>)}</ul></div>}
      <details open={t.dependencies.length>0||undefined}><summary>Prerequisites</summary>{t.dependencies.length?<ul className="history">{t.dependencies.map(d=><li key={d.id}><span>{d.title}</span><Badge state={d.status}/></li>)}</ul>:<p className="muted">No prerequisites.</p>}<Button variant="ghost" onClick={()=>setDependencyEdit(true)}>Edit prerequisites</Button></details>
      {!!t.workflows?.length&&<div><h3>Personal Actions receipts</h3><ul className="history">{t.workflows.map(item=><li key={item.id}><Button variant="ghost" onClick={()=>openWorkflow(item.id)}>{item.goal}</Button><Badge state={item.state}/></li>)}</ul></div>}
      <details><summary>Task history</summary><ul className="history">{t.history.map(h=><li key={h.id}><span>{pretty(h.status)} · {h.reason}</span><small>{date(h.created_at,true)}</small></li>)}</ul></details>
    </div>}
  </Modal>;
}
function DependencyEditor({task,close,notify}:{task:TaskDetail;close:()=>void;notify:Notify}){
  const [selected,setSelected]=useState(task.dependencies.map(d=>d.id));
  const [error,setError]=useState("");
  const [busy,setBusy]=useState(false);
  const q=useQuery({queryKey:["tasks","prerequisites"],queryFn:()=>api<Task[]>("tasks")});
  const client=useQueryClient();
  const candidates=Array.from(new Map([...task.dependencies,...(q.data??[])].filter(d=>d.id!==task.id).map(d=>[d.id,d])).values());
  return <Modal title="Edit prerequisites" close={close}><form className="stack" onSubmit={async e=>{
    e.preventDefault();setBusy(true);
    try{await api("tasks/"+task.id+"/dependencies","PUT",{dependencies:selected});await client.invalidateQueries();notify("Prerequisites saved");close();}
    catch(error){setError(errorText(error));}finally{setBusy(false);}
  }}>
    <ErrorLine error={error||q.error}/>
    {candidates.map(d=><label className="check" key={d.id}><input type="checkbox" checked={selected.includes(d.id)} onChange={e=>setSelected(e.target.checked?[...selected,d.id]:selected.filter(id=>id!==d.id))}/>{d.title}</label>)}
    {!q.isPending&&!candidates.length&&<p className="muted">Create another task to add a prerequisite.</p>}
    <Button type="submit" disabled={busy||q.isPending}>Save prerequisites</Button>
  </form></Modal>;
}
function Sources({sources,numbered=false}:{sources:Source[];numbered?:boolean}){
  return <ul className="source-list">{sources.map((s,i)=><li key={s.id}><div><span className="tile neutral"><SourceIcon provider={s.provider??s.kind}/></span><strong>{numbered?"["+(i+1)+"] ":""}{s.title}</strong>{safeLink(s.url)&&<a href={safeLink(s.url)} target="_blank" rel="noreferrer" aria-label={"Open source "+s.title}><ExternalLink size={15}/></a>}</div>{numbered&&s.evidence?.length?s.evidence.map((span,index)=><p className="preline" key={index}>{span.text}</p>):<p className="preline">{s.body}</p>}<small>{s.provider&&providerNames[s.provider]+" · "}{date(s.occurred_at,true)}</small></li>)}</ul>;
}
function MemoryView({notify,open}:{notify:Notify;open:(id:string)=>void}){
  const [location,setLocation]=useState({source:"",conversation:"",project:""});
  const [provider,setProvider]=useState(""),[entity,setEntity]=useState(""),[from,setFrom]=useState(""),[to,setTo]=useState(""),[cloudConsent,setCloudConsent]=useState(false);
  const searchSettings=useQuery({queryKey:["settings"],queryFn:()=>api<Settings>("settings")});
  useEffect(()=>{
    const params=new URLSearchParams(window.location.search);
    const requested=params.get("project")??"";
    const project=/^[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}$/i.test(requested)?requested:"";
    setLocation({source:params.get("source")??"",conversation:params.get("conversation")??"",project});
    if(project)setEntity(project);
  },[]);
  const [tab,setTab]=useState("timeline"),[category,setCategory]=useState(""),[question,setQuestion]=useState(""),[error,setError]=useState(""),[busy,setBusy]=useState(false),[history,setHistory]=useState(false);
  const [answer,setAnswer]=useState<{answer:string;citations:Source[];results:Source[];status:string;warning:string;context:{method:string;ambiguous?:boolean;projects?:{id:string;name:string}[]}}>();
  const [edit,setEdit]=useState<Memory|"new">();
  const [remove,setRemove]=useState<{id:string;kind:"memory"|"sources";title:string}>();
  const client=useQueryClient();
  const memories=useQuery({queryKey:["memory",category,history],queryFn:()=>api<Memory[]>("memory?category="+category+"&history="+history)});
  const projects=useQuery({queryKey:["project-filter"],queryFn:()=>api<{id:string;name:string}[]>("projects")});
  const entities=useQuery({queryKey:["entities"],queryFn:()=>api<{id:string;kind:string;name:string;evidence_count:number}[]>("entities"),enabled:tab==="entities"});
  useEffect(()=>{
    if(location.project&&window.location.hash==="#project-memory")document.getElementById("project-memory")?.scrollIntoView();
  },[location.project]);
  async function search(e:FormEvent<HTMLFormElement>){
    e.preventDefault();setBusy(true);setError("");try{setAnswer(await api("memory/search","POST",{question,provider,entity,recentEntity:!answer?.context.ambiguous&&answer?.context.projects?.length===1?answer.context.projects[0].id:undefined,from:from?new Date(from+"T00:00:00").toISOString():undefined,to:to?new Date(to+"T00:00:00").toISOString():undefined,cloudConsent}));}catch(e){setError(errorText(e));}finally{setBusy(false);setCloudConsent(false);}
  }
  async function save(e:FormEvent<HTMLFormElement>){
    e.preventDefault();const statement=new FormData(e.currentTarget).get("statement");
    setBusy(true);try{await api(edit==="new"?"memory":"memory/"+edit?.id,edit==="new"?"POST":"PATCH",{statement});setEdit(undefined);setAnswer(undefined);await client.invalidateQueries();notify("Memory saved");}catch(e){notify(errorText(e));}finally{setBusy(false);}
  }
  return <>
    {(location.source||location.conversation)&&<ImportedConversation source={location.source} conversation={location.conversation} onChanged={()=>setAnswer(undefined)}/>}
    <section className="search-panel panel"><div className="search-intro"><span className="tile purple"><Search size={20}/></span><div><h2>Ask your memory</h2><p>Search your sources and see the evidence behind the answer.</p></div></div>
      <form className="search-form" onSubmit={search}><Input aria-label="Ask your memory" value={question} onChange={e=>setQuestion(e.target.value)} placeholder="What did I decide about my project architecture?" required maxLength={1000}/><Button disabled={busy} type="submit"><Search size={16}/> {busy?"Searching…":"Search"}</Button></form>
      <div className="inline search-filters">
        <label className="field"><span>Source</span><select value={provider} onChange={e=>setProvider(e.target.value)}><option value="">All sources</option><option value="files">Local files</option><option value="chatgpt">ChatGPT</option><option value="claude">Claude</option><option value="github">GitHub</option><option value="gmail">Gmail</option><option value="calendar">Calendar</option></select></label>
        {!!projects.data?.length&&<label className="field"><span>Project</span><select value={entity} onChange={e=>setEntity(e.target.value)}><option value="">All projects</option>{projects.data.map(p=><option key={p.id} value={p.id}>{p.name}</option>)}</select></label>}
        <label className="field"><span>From</span><Input type="date" value={from} onChange={e=>setFrom(e.target.value)}/></label>
        <label className="field"><span>Before</span><Input type="date" value={to} onChange={e=>setTo(e.target.value)}/></label>
        {/* TODO: Bind cloud consent to an exact excerpt preview and retain a consent record once supported. */}
        {searchSettings.data?.inference==="cloud"&&<label className="check"><input type="checkbox" checked={cloudConsent} onChange={e=>setCloudConsent(e.target.checked)}/> Allow the configured cloud model to receive this question and its retrieved excerpts for this search</label>}
      </div>
      <ErrorLine error={error}/>
      {answer&&<div className="answer"><h3>Answer</h3><p className="preline">{answer.answer}</p>{answer.warning&&<p className="muted">{answer.warning}</p>}{answer.citations.length>0&&<><h3>Cited evidence</h3><Sources sources={answer.citations} numbered/></>}{!!answer.context.projects?.length&&<p className="muted">Project context · {answer.context.projects.map(project=>project.name).filter(Boolean).join(", ")}</p>}{answer.results.length>0&&<details open={answer.status==="sources"}><summary>Retrieved sources ({answer.results.length})</summary><Sources sources={answer.results}/></details>}</div>}
    </section>
    <ProjectTimelines open={open} project={location.project} onChanged={()=>setAnswer(undefined)}/>
    <details className="assistant-extra"><summary>All memory records</summary>
    <section className="panel below"><div className="panel-head"><div className="tabs" aria-label="Memory view"><Button variant={tab==="timeline"?"outline":"ghost"} onClick={()=>setTab("timeline")}>Timeline</Button><Button variant={tab==="entities"?"outline":"ghost"} onClick={()=>setTab("entities")}>Entities</Button></div><Button variant="outline" onClick={()=>setEdit("new")}><Plus size={16}/> Add preference</Button></div>
    {tab==="timeline"?<>
      <div className="filters"><select aria-label="Memory category" value={category} onChange={e=>setCategory(e.target.value)}><option value="">All categories</option>{["semantic","episodic","operational","preference"].map(s=><option value={s} key={s}>{pretty(s)}</option>)}</select><label className="check"><input type="checkbox" checked={history} onChange={e=>setHistory(e.target.checked)}/> Include history</label></div>
      <ErrorLine error={memories.error}/>
      {memories.data?.length?<ul className="records">{memories.data.map(m=><li key={m.id}>
        <div className="inline"><span className="pill">{pretty(m.category)}</span><span>{pretty(m.provenance)} · {Math.round(m.confidence*100)}%</span>{m.invalidated_at&&<span>Historical</span>}</div>
        <p>{m.statement}</p><small>{date(m.occurred_at??m.created_at)}{m.source_title?" · "+m.source_title:""} {safeLink(m.url)&&<a href={safeLink(m.url)} target="_blank" rel="noreferrer">Open source</a>}</small>
        <div className="inline record-actions">{!m.invalidated_at&&<Button variant="ghost" onClick={()=>setEdit(m)}>Correct</Button>}<Button variant="ghost" onClick={()=>setRemove({id:m.id,kind:"memory",title:"Delete memory"})}>Delete memory</Button>{m.source&&<Button variant="ghost" onClick={()=>setRemove({id:m.source!,kind:"sources",title:"Delete source and derived data"})}>Delete source</Button>}</div>
      </li>)}</ul>:<Empty title={memories.isPending?"Loading memory…":"No memories match this view"}/>}
      </>:<><ErrorLine error={entities.error}/>{entities.data?.length?<ul className="records">{entities.data.map(e=><li key={e.id}><strong>{e.name}</strong><p>{pretty(e.kind)} · {e.evidence_count} source references</p></li>)}</ul>:<Empty title="No entities yet"/>}</>}
    </section>
    </details>
    {edit&&<Modal title={edit==="new"?"Add preference":"Correct memory"} close={()=>setEdit(undefined)}><form className="stack" onSubmit={save}><Field label="Statement"><Textarea name="statement" maxLength={3000} defaultValue={edit==="new"?"":edit.statement} required/></Field><Button disabled={busy} type="submit">Save memory</Button></form></Modal>}
    {remove&&<Modal title={remove.title} close={()=>setRemove(undefined)}><div className="stack"><p>This removes the selected data from Continuum.</p><Button variant="danger" disabled={busy} onClick={async()=>{setBusy(true);try{await api(remove.kind+"/"+remove.id,"DELETE");setRemove(undefined);setAnswer(undefined);await client.invalidateQueries();notify("Data deleted");}catch(e){notify(errorText(e));}finally{setBusy(false);}}}>Confirm deletion</Button></div></Modal>}
  </>;
}

type Preview={tool:string;payload:Action;connection:string;sourceHash:string;description:string;demo:boolean};
const actionFields:Record<string,[keyof Action,string,boolean?][]> = {
  "task.update":[["status","New status"],["body","Reason",true]],
  "email.draft":[["to","Recipient"],["subject","Subject"],["body","Message",true]],
  "email.send":[["to","Recipient"],["subject","Subject"],["body","Message",true]],
  "calendar.create":[["title","Event title"],["calendar","Calendar ID"],["start","Starts (RFC3339 with offset)"],["end","Ends (RFC3339 with offset)"],["timezone","Time zone"],["attendees","Attendee emails, separated by commas"],["body","Description",true]],
  "github.issue":[["repository","Repository (owner/name)"],["title","Issue title"],["body","Description",true]],
  "github.comment":[["repository","Repository (owner/name)"],["number","Issue or PR number"],["body","Comment",true]],
  "coding.run":[["repository","Repository (owner/name)"],["agent","Provider"],["intent","Work type"],["base","Base commit (defaults to the runner’s registered commit)"],["prompt","Task instructions",true]],
};
function DraftSheet({task,tool,parentRun,openConnections,close,created}:{task?:string;tool?:string;parentRun?:string;openConnections:()=>void;close:()=>void;created:(id:string)=>void}){
  const [selected,setSelected]=useState(tool??"email.draft"),[error,setError]=useState(""),[busy,setBusy]=useState(false);
  const auto=!!task&&!tool;
  const preview=useQuery({queryKey:["preview",task,parentRun,auto?"auto":selected],queryFn:()=>api<Preview>("runs","POST",{task,parentRun,tool:auto?"":selected,preview:true,payload:{}})});
  const actual=preview.data?.tool??selected;
  async function submit(e:FormEvent<HTMLFormElement>){
    e.preventDefault();if(!preview.data)return;
    const data=new FormData(e.currentTarget);
    const payload={...preview.data.payload};
    for(const [field] of actionFields[actual]){
      const value=String(data.get(field)??"");
      Object.assign(payload,{[field]:field==="attendees"?value.split(",").map(s=>s.trim()).filter(Boolean):value});
    }
    setBusy(true);setError("");
    try{const out=await api<{id:string}>("runs","POST",{task,parentRun,tool:actual,connection:preview.data.connection,sourceHash:preview.data.sourceHash,payload});created(out.id);}catch(e){setError(errorText(e));}finally{setBusy(false);}
  }
  return <Modal title="Prepare an action" close={close}>
    <div className="stack">
      {!task&&!tool&&<Field label="Action type"><select value={selected} onChange={e=>setSelected(e.target.value)}>{Object.entries(tools).filter(([k])=>k!=="task.update").map(([k,v])=><option value={k} key={k}>{v}</option>)}</select></Field>}
      <ErrorLine error={preview.error||error}/>
      {/^(?:Connect |Connection unavailable|Authorize |Select the (?:calendar|repository))/.test(error||(preview.error?.message??""))&&
        <Button variant="outline" onClick={openConnections}>Open Connections</Button>}
      {preview.isPending&&<p>Preparing source context…</p>}
      {preview.data&&<form key={actual} className="stack" onSubmit={submit}>
        <div className="inline"><span className="pill">{preview.data.description}</span>{preview.data.demo&&<span className="pill demo-pill">Simulation</span>}</div>
        {actionFields[actual].map(([field,label,long])=>{
          const raw=preview.data.payload[field];const value=Array.isArray(raw)?raw.join(", "):String(raw??"");
          if(field==="repository"&&parentRun)return <Field label={label} key={field}><Input name={field} defaultValue={value} readOnly/></Field>;
          if(field==="status")return <Field label={label} key={field}><select name={field} defaultValue={value}>{statuses.filter(s=>s!=="suggested").map(s=><option value={s} key={s}>{pretty(s)}</option>)}</select></Field>;
          if(field==="agent")return <Field label={label} key={field}><select name={field} defaultValue={value||"codex"}><option value="auto">Automatic with approved fallback</option>{Object.entries(codingProviders).map(([id,name])=><option key={id} value={id}>{name}{id==="grok"||id==="antigravity"?" (experimental)":""}</option>)}</select></Field>;
          if(field==="intent")return <Field label={label} key={field}><select name={field} defaultValue={value||"triage"} disabled={!!task}>{["coding","review","triage"].map(s=><option key={s} value={s}>{pretty(s)}</option>)}</select></Field>;
          return <Field label={label} key={field}>{long?<Textarea name={field} defaultValue={value} rows={5}/>:<Input name={field} defaultValue={value}/>}</Field>;
        })}
        <Button type="submit" disabled={busy}>{busy?"Saving proposal…":"Request approval"}</Button>
      </form>}
    </div>
  </Modal>;
}
function Runs({coding,open,openWorkflow}:{coding:boolean;open:(id:string)=>void;openWorkflow:(id:string)=>void}){
  const workflows=useQuery({queryKey:["workflows"],queryFn:()=>api<{id:string;goal:string;completion?:string;state:string}[]>("workflows"),enabled:coding,refetchInterval:3000});
  const plans=workflows.data?.filter(workflow=>workflow.completion==="coding_reports")??[];
  const q=useQuery({queryKey:["runs"],queryFn:()=>api<Run[]>("runs"),refetchInterval:3000});
  const info=useQuery({queryKey:["coding"],queryFn:()=>api<{enabled:boolean;available:boolean;repositories:string[];providers:{agent:keyof typeof codingProviders;model:string;intents:string[];experimental?:boolean}[]}>("coding"),enabled:coding,refetchInterval:15000});
  const list=(q.data??[]).filter(r=>(r.tool==="coding.run")===coding);
  return <>
    {coding&&<section className="panel coding-info"><span className="tile purple"><Code2 size={20}/></span><div><h2>Repository access</h2><p>{info.data?.enabled?(info.data.repositories.join(", ")||"No repositories on the allowlist."):"Live runner disabled. Sample GitHub tasks can run in the demo workspace."}</p></div></section>}
    {coding&&info.data?.enabled&&<section className="panel settings-form"><h2>Runner providers</h2>
      {!info.data.available?<p>Start the isolated runner to check its configuration.</p>:
        info.data.providers?.length?<ul>{info.data.providers.map(item=><li key={item.agent}>{codingProviders[item.agent]} · {item.model} · {item.intents.join(", ")}{item.experimental&&" · Experimental"}</li>)}</ul>:
          <p>The runner has no configured providers.</p>}
    </section>}
    {(!!plans.length||workflows.error)&&<section className="panel">
      <div className="panel-head"><h2>Coding workflows</h2></div>
      <ErrorLine error={workflows.error}/>
      <ul className="task-list">{plans.map(plan=><li key={plan.id}><button className="task-row" onClick={()=>openWorkflow(plan.id)}>
        <strong>{plan.goal}</strong><Badge state={plan.state}/><ChevronRight size={16} className="row-chevron"/>
      </button></li>)}</ul>
    </section>}
    <section className="panel"><div className="panel-head"><div><h2>{coding?"Run history":"Execution history"}</h2></div></div>
    <ErrorLine error={q.error}/>
    {list.length?<ul className="task-list">{list.map(r=><li key={r.id}><button className="task-row" onClick={()=>open(r.id)}>
      <span className="tile purple">{coding?<Code2 size={17}/>:<Sparkles size={17}/>}</span><span className="task-name"><strong>{r.payload.subject||r.payload.title||r.payload.repository||tools[r.tool]}</strong><small>{tools[r.tool]} · {date(r.created_at,true)}{r.provider==="demo"?" · Demo":""}</small></span><Badge state={runState(r)}/><ChevronRight size={16} className="row-chevron"/></button></li>)}</ul>:<Empty title={q.isPending?"Loading runs…":"No runs yet"} text="Prepare an action from a task or start from this view."/>}</section>
  </>;
}
function Connections({demo,notify,group}:{demo:()=>void;notify:Notify;group:"providers"|"files"}){
  const q=useQuery({queryKey:["connections"],queryFn:()=>api<Connection[]>("connections"),refetchInterval:5000});
  const client=useQueryClient();
  const [editing,setEditing]=useState<Connection>(),[disconnect,setDisconnect]=useState<Connection>(),[busy,setBusy]=useState(false);
  const [folders,setFolders]=useState(false);
  async function connect(provider:string,write=false){
    setBusy(true);try{const result=await api<{url:string}>("connections/"+provider+"/start","POST",{write});window.location.assign(result.url);}catch(e){notify(errorText(e));setBusy(false);}
  }
  async function refresh(id:string, cancel=false){
    try{await api("connections/"+id+(cancel?"/cancel-sync":"/sync"),"POST",{});await client.invalidateQueries();notify(cancel?"Sync cancelled":"Synchronization scheduled");}catch(e){notify(errorText(e));}
  }
  async function remove(deleteData:boolean){
    if(!disconnect)return;
    setBusy(true);try{
      const res=await api<{revoked:boolean}>("connections/"+disconnect.id,"DELETE",{deleteData});
      const google=["gmail","calendar"].includes(disconnect.provider);
      setDisconnect(undefined);await client.invalidateQueries();notify(disconnect.provider==="github"?"Disconnected from Continuum. Use GitHub’s application settings to revoke the grant.":google&&!res.revoked?"Disconnected locally. Provider grant revocation was not confirmed.":"Provider disconnected");
    }catch(e){notify(errorText(e));}finally{setBusy(false);}
  }
  return <><ErrorLine error={q.error}/><div className="connection-grid">
    {(group==="files"?["files"]:["gmail","calendar","github","demo"]).map(provider=>{
      const c=q.data?.find(row=>row.provider===provider);
      const google=provider==="gmail"||provider==="calendar";
      const active=c?.status==="connected";
      const paused=provider==="files"&&c?.status==="paused";
      const syncState=c?.sync_state;
      const pendingSync=syncState==="syncing"||syncState==="queued"||syncState==="retrying";
      const syncLabel=syncState==="scheduled"?"Next sync":syncState==="retrying"?"Retry scheduled":"Indexing";
      const chosen=c?.config.selected?.filter(Boolean)??[];
      const folderName=(folder:string)=>folder==="."?"This folder":folder;
      const summary=provider==="files"?(chosen.length?chosen.map(folderName).join(", "):"Pick the folders Continuum can use")
        :provider==="github"?(active&&chosen.length?chosen.join(", "):c?.account||"Repositories, issues, and pull requests")
        :c?.account||({gmail:"Messages and conversation threads",calendar:"Events and availability",demo:"Synthetic sources and simulated writes"} as Record<string,string>)[provider];
      return <section className="panel connection" key={provider}><div className="connection-title"><span className="tile purple"><SourceIcon provider={provider} size={20}/></span><div><h2>{providerNames[provider]}</h2><p>{summary}</p></div><Badge state={paused?"paused":active?"connected":"disconnected"}/></div>
        {active&&<dl className="connection-meta"><div><dt>Last synced</dt><dd>{c.last_sync?date(c.last_sync,true):"Waiting for the first successful sync"}</dd></div>
          {syncState&&<div><dt>{syncLabel}</dt><dd>{syncState==="syncing"?"Syncing":syncState==="queued"?"Queued":date(c.sync_at,true)}</dd></div>}
          {c.initial_indexing&&provider!=="demo"&&<div><dt>History</dt><dd>Initial indexing</dd></div>}{provider!=="files"&&provider!=="github"&&c.scopes&&<div><dt>Permissions</dt><dd>{c.scopes.replaceAll("https://www.googleapis.com/auth/","")}</dd></div>}</dl>}
        {c?.needs_reconnect?<p className="form-error">Reconnect {providerNames[provider]} to restore indexing.</p>:c?.error&&<p className="form-error">{c.error}</p>}
        {active&&c.sync_warning&&<p className="muted">{c.sync_warning}</p>}
        <div className="inline">
          {!active&&provider!=="files"&&<Button disabled={busy} onClick={()=>provider==="demo"?demo():connect(provider,google)}>{provider==="demo"?"Load demo":"Connect"}</Button>}
          {provider==="files"&&<Button onClick={()=>setFolders(true)}>{active||paused?"Change folders":"Choose folders"}</Button>}
          {active&&provider==="github"&&<Button variant={chosen.length?"outline":"default"} onClick={()=>setEditing(c)}>{chosen.length?"Change repositories":"Choose repositories"}</Button>}
          {active&&provider!=="demo"&&provider!=="files"&&<>
            <Button variant="outline" onClick={()=>refresh(c.id,pendingSync)}>{pendingSync?"Cancel sync":"Sync now"}</Button>
            {google&&<Button variant="outline" onClick={()=>setEditing(c)}>Manage sources</Button>}
          </>}
          {active&&(provider==="gmail"||provider==="calendar")&&!(provider==="gmail"?c.scopes.includes("gmail.compose"):c.scopes.includes("calendar.events"))&&<Button variant="outline" disabled={busy} onClick={()=>connect(provider,true)}>Authorize writes</Button>}
          {active&&provider==="calendar"&&<Button variant="outline" disabled={busy} onClick={()=>connect(provider,c.scopes.includes("calendar.events"))}>Reconnect Google Calendar</Button>}
          {active&&provider==="gmail"&&c.error&&<Button variant="outline" disabled={busy} onClick={()=>connect(provider,c.scopes.includes("gmail.compose"))}>Reconnect Gmail</Button>}
          {active&&provider==="github"&&c.error&&<Button variant="outline" disabled={busy} onClick={()=>connect(provider)}>Reconnect GitHub</Button>}
          {c&&<Button variant="ghost" onClick={()=>setDisconnect(c)}>{provider==="files"?"Revoke access":active?"Disconnect":"Manage data"}</Button>}
        </div></section>;
    })}
    </div>
    {folders&&<LocalFolders connection={q.data?.find(row=>row.provider==="files")} notify={notify} close={()=>setFolders(false)}/>}
    {editing&&<ConnectionEditor connection={editing} notify={notify} close={()=>setEditing(undefined)}/>}
    {disconnect&&<Modal title={disconnect.provider==="files"?"Revoke local folder access":"Disconnect "+providerNames[disconnect.provider]} close={()=>setDisconnect(undefined)}><div className="stack"><p>{disconnect.provider==="files"?"This stops indexing and removes the files’ indexed content, memories, and embeddings from Continuum.":"Choose whether Continuum should keep your imported data or remove it with its derived memories, embeddings, and linked activity."}</p>
      {disconnect.provider==="github"&&<p>To revoke the GitHub grant, open GitHub Settings → Applications → Authorized GitHub Apps and revoke your app. <a href="https://docs.github.com/en/apps/using-github-apps/reviewing-and-revoking-authorization-of-github-apps" target="_blank" rel="noreferrer">GitHub revocation guide</a></p>}
      <div className="inline">{disconnect.provider!=="files"&&<Button variant="outline" disabled={busy} onClick={()=>remove(false)}>Keep imported data</Button>}<Button variant="danger" disabled={busy} onClick={()=>remove(true)}>Remove imported data</Button></div></div></Modal>}
  </>;
}

function LocalFolders({connection,notify,close}:{connection?:Connection;notify:Notify;close:()=>void}){
  const client=useQueryClient();
  const available=useQuery({queryKey:["file-folders"],queryFn:()=>api<{folders:string[];writes:boolean}>("connections/files/folders")});
  const initial=connection?.config.selected??[];
  const [picked,setPicked]=useState(initial);
  const [edit,setEdit]=useState(Object.keys(connection?.config.writeFolders??{}).length>0);
  const [busy,setBusy]=useState(false),[error,setError]=useState("");
  const folders=[...new Set([...(available.data?.folders??[]),...picked])];
  function toggle(folder:string, on:boolean){
    setPicked(current=>{
      if(folder===".") return on?["."]:current.filter(item=>item!==".");
      const next=on?[...current.filter(item=>item!=="."),folder]:current.filter(item=>item!==folder);
      return next;
    });
  }
  async function save(e:FormEvent<HTMLFormElement>){
    e.preventDefault();
    if(!picked.length){setError("Choose at least one folder.");return;}
    setBusy(true);setError("");
    try{
      await api("connections/files/connect","POST",{selected:picked});
      if(available.data?.writes) await api("connections/files/permissions","PUT",{folders:edit?Object.fromEntries(picked.map(folder=>[folder,true])): {}});
      await client.invalidateQueries();
      notify(edit?"Folders saved, including edits":"Folders saved");
      close();
    }catch(e){setError(errorText(e));}finally{setBusy(false);}
  }
  return <Modal title="Local folders" close={close}><form onSubmit={save} className="stack">
    <ErrorLine error={error}/>
    <ErrorLine error={available.error}/>
    {available.error instanceof ApiError&&available.error.status===403&&<p>Copy your local account ID from Settings → Account and follow the local folder setup in the installation guide.</p>}
    {available.isPending?<p>Looking for folders…</p>:folders.length?<div className="stack">{folders.map(folder=>
      <label className="check" key={folder}><input type="checkbox" checked={picked.includes(folder)} onChange={event=>toggle(folder,event.target.checked)}/>{folder==="."?"This folder":folder}</label>)}</div>
      :!available.error&&<p>No folders are available yet.</p>}
    {available.data?.writes&&<label className="check"><input type="checkbox" checked={edit} onChange={event=>setEdit(event.target.checked)}/>Allow Continuum to edit these folders</label>}
    <p>Continuum indexes the folders you select. Removing one also removes what it indexed from that folder.</p>
    <Button type="submit" disabled={busy||available.isPending||!!available.error}>Save folders</Button>
    {connection&&<FileIndexing connection={connection}/>}
  </form></Modal>;
}
function FileIndexing({connection}:{connection:Connection}){
  const [offset,setOffset]=useState(0),[busy,setBusy]=useState(false),[error,setError]=useState("");
  const client=useQueryClient();
  const paused=connection.status==="paused";
  const files=useQuery({queryKey:["indexed-files",offset],queryFn:()=>api<{path:string;type?:string;modified_at:string;source:string;sections:number}[]>("connections/files/indexed?offset="+offset),refetchInterval:5000});
  async function control(action:"pause"|"connect"|"reindex"){
    setBusy(true);setError("");
    try{await api("connections/files/"+action,"POST");await client.invalidateQueries();}
    catch(e){setError(errorText(e));}finally{setBusy(false);}
  }
  return <details><summary>Indexing</summary><div className="stack">
    <ErrorLine error={error||files.error}/>
    <div className="inline">
      {paused?<Button type="button" disabled={busy} onClick={()=>control("connect")}>Resume indexing</Button>:
        <Button type="button" variant="outline" disabled={busy} onClick={()=>control("pause")}>Pause indexing</Button>}
      {!paused&&<Button type="button" variant="outline" disabled={busy} onClick={()=>control("reindex")}>Reindex files</Button>}
    </div>
    {files.isPending?<p>Loading indexed files…</p>:files.data?.length?<ul className="history">{files.data.map(file=><li key={file.path}>
      <span><a href={"/?view=memory&source="+file.source}><b>{file.path}</b></a><small>{[file.type, file.sections+" sections"].filter(Boolean).join(" · ")}</small></span>
      <small>{date(file.modified_at,true)}</small>
    </li>)}</ul>:<p>No indexed files yet.</p>}
    <div className="inline">{offset>0&&<Button type="button" variant="outline" onClick={()=>setOffset(offset-100)}>Previous files</Button>}{files.data?.length===100&&<Button type="button" variant="outline" onClick={()=>setOffset(offset+100)}>Next files</Button>}</div>
  </div></details>;
}
function ConnectionEditor({connection:c,notify,close}:{connection:Connection;notify:Notify;close:()=>void}){
  const [selected,setSelected]=useState(c.config.selected??[]),[error,setError]=useState(""),[busy,setBusy]=useState(false);
  const q=useQuery({queryKey:["connection-options",c.id],queryFn:()=>api<{id:string;name:string}[]>("connections/"+c.id+"/options"),enabled:c.provider!=="gmail"});
  const client=useQueryClient();
  async function submit(e:FormEvent<HTMLFormElement>){
    e.preventDefault();const form=new FormData(e.currentTarget);setBusy(true);
    try{await api("connections/"+c.id,"PATCH",{selected,exclude:String(form.get("exclude")).split("\n").map(s=>s.trim()).filter(Boolean),historyDays:Number(form.get("days"))});
      await client.invalidateQueries();notify("Source settings saved");close();}catch(e){setError(errorText(e));}finally{setBusy(false);}
  }
  const github=c.provider==="github",gmail=c.provider==="gmail";
  return <Modal title={github?"Repositories":gmail?"Gmail sources":"Calendars"} close={close}><form onSubmit={submit} className="stack">
    <ErrorLine error={q.error||error}/>
    {q.isFetching&&<p>Loading…</p>}
    {q.data&&<div className="stack">{q.data.length?q.data.map(o=><label className="check" key={o.id}><input type="checkbox" checked={selected.includes(o.id)} onChange={e=>setSelected(e.target.checked?[...selected,o.id]:selected.filter(s=>s!==o.id))}/>{o.name||o.id}</label>):<p className="muted">{github?"No repositories are available for this GitHub account.":"No calendars are available."}</p>}</div>}
    <details><summary>More options</summary><div className="stack">
      <Field label="Initial history (days)"><Input type="number" name="days" min={1} max={365} defaultValue={c.config.historyDays??60} required/></Field>
      <Field label="Exclude phrases, one per line"><Textarea name="exclude" defaultValue={c.config.exclude?.join("\n")}/></Field>
    </div></details>
    <Button type="submit" disabled={busy||q.isFetching}>{github?"Save repositories":gmail?"Save source settings":"Save calendars"}</Button>
  </form></Modal>;
}
function SettingsView({accountId,logout,notify}:{accountId:string;logout:()=>void;notify:Notify}){
  const q=useQuery({queryKey:["settings"],queryFn:()=>api<Settings>("settings")});
  const audit=useQuery({queryKey:["audit"],queryFn:()=>api<{id:number;event:string;created_at:string}[]>("audit")});
  const diagnostics=useQuery({queryKey:["diagnostics"],queryFn:()=>api<{models:{requests:number;tokens:number;reservedCents:number;failures:number;averageLatencyMs:number};jobs:{kind:string;attempts:number;active:boolean;error:string;provider?:string;created_at:string}[]}>("diagnostics"),refetchInterval:5000});
  const models=diagnostics.data?.models;
  const client=useQueryClient();
  const [error,setError]=useState(""),[busy,setBusy]=useState(false),[remove,setRemove]=useState(false);
  const [customHours,setCustomHours]=useState<boolean>();
  const useCustomHours=customHours??!!q.data?.weekdayHours;
  async function save(e:FormEvent<HTMLFormElement>){
    e.preventDefault();const {weekdayStart,weekdayEnd,...values}=Object.fromEntries(new FormData(e.currentTarget));
    const numbers=["retentionDays","syncMinutes","dailyCents","codingMinutes"];
    const data={...Object.fromEntries(Object.entries(values).map(([k,v])=>[k,numbers.includes(k)?Number(v):v])),
      ...(useCustomHours?{weekdayHours:{start:weekdayStart,end:weekdayEnd}}:{resetWeekdayHours:true})};
    setBusy(true);setError("");try{await api("settings","PATCH",data);await client.invalidateQueries();notify("Settings saved");}catch(e){setError(errorText(e));}finally{setBusy(false);}
  }
  return <>
    <section className="panel" id="models-privacy"><div className="panel-head"><div><h2>Models and privacy</h2><p>Cloud answers send the retrieved source excerpts to the configured provider.</p></div></div>
    <ErrorLine error={q.error||error}/>
    {q.data&&<form className="settings-form stack" onSubmit={save}>
      <div className="form-grid">
        <Field label="Answer generation"><select name="inference" defaultValue={q.data.inference}><option value="off">Local source excerpts</option><option value="ollama">Local Ollama</option><option value="cloud">Opt in to cloud inference</option></select></Field>
        <Field label="Reasoning model"><Input name="model" defaultValue={q.data.model}/></Field>
        <Field label="Ollama embedding model"><Input name="embeddingModel" defaultValue={q.data.embeddingModel}/></Field>
        <Field label="Time zone"><Input name="timezone" defaultValue={q.data.timezone} required/></Field>
        <Field label="Daily cloud budget (cents)"><Input type="number" name="dailyCents" min={0} max={100000} defaultValue={q.data.dailyCents}/></Field>
        <Field label="Data retention (days)"><Input type="number" name="retentionDays" min={7} max={3650} defaultValue={q.data.retentionDays}/></Field>
        <Field label="Sync interval (minutes)"><Input type="number" name="syncMinutes" min={5} max={1440} defaultValue={q.data.syncMinutes}/></Field>
        <Field label="Default coding provider"><select name="codingProvider" defaultValue={q.data.codingProvider}><option value="auto">Automatic with approved fallback</option><option value="codex">OpenAI Codex</option><option value="claude">Claude Code</option></select></Field>
        <Field label="Coding run limit (minutes)"><Input type="number" name="codingMinutes" min={1} max={30} defaultValue={q.data.codingMinutes}/></Field>
      </div>
      <fieldset className="stack"><legend>Project work hours</legend>
        <label className="check"><input type="checkbox" checked={useCustomHours} onChange={e=>setCustomHours(e.target.checked)}/>Use custom weekday hours</label>
        {useCustomHours?<div className="form-grid">
          <Field label="Weekday start"><Input type="time" name="weekdayStart" defaultValue={q.data.weekdayHours?.start??"09:00"} required/></Field>
          <Field label="Weekday end"><Input type="time" name="weekdayEnd" defaultValue={q.data.weekdayHours?.end??"17:00"} required/></Field>
        </div>:<p className="muted">Default weekday hours are 09:00–17:00.</p>}
      </fieldset>
      <p className="muted">Home uses this window in your selected time zone when finding the next available project work session.</p>
      <Button type="submit" disabled={busy}>Save settings</Button>
    </form>}
    </section>
    <section className="panel" id="account"><div className="panel-head"><h2>Account</h2></div><div className="settings-form stack"><details><summary>Technical details</summary><p>Local account ID <code>{accountId}</code></p></details><div className="inline"><Button variant="outline" onClick={logout}>Sign out</Button><Button variant="danger" onClick={()=>setRemove(true)}>Delete account</Button></div></div></section>
    <details className="panel settings-form"><summary>Diagnostics and audit log</summary>    <section className="panel below"><div className="panel-head"><div><h2>Diagnostics</h2><p>Inference usage today (UTC) and recent worker activity</p></div></div>
      <ErrorLine error={diagnostics.error}/>
      {models&&<div className="settings-form inline"><span>{models.requests} requests</span><span>· {models.tokens} tokens</span><span>· {models.reservedCents}¢ reserved</span><span>· {models.failures} failures</span><span>· {models.averageLatencyMs} ms average</span></div>}
      {!!diagnostics.data?.jobs.length&&<ul className="history audit">{diagnostics.data.jobs.map((job,i)=><li key={job.created_at+i}>
        <span>{pretty(job.kind)}{job.provider?" · "+(providerNames[job.provider]??job.provider):""} · {job.attempts} attempts{job.error&&<small className="event-data">{job.error}</small>}</span><Badge state={job.active?"queued":"failed"}/>
      </li>)}</ul>}
    </section>
    <section className="panel below"><div className="panel-head"><div><h2>Audit log</h2><p>Recent integration, settings, and execution events</p></div></div><ErrorLine error={audit.error}/>{audit.data?.length?<ul className="history audit">{audit.data.map(e=><li key={e.id}><span>{e.event}</span><small>{date(e.created_at,true)}</small></li>)}</ul>:<Empty title="No audit events yet"/>}</section>
    </details>
    {remove&&<Modal title="Delete local account" close={()=>setRemove(false)}><form className="stack" onSubmit={async e=>{e.preventDefault();const confirmation=new FormData(e.currentTarget).get("confirmation");setBusy(true);try{await api("me","DELETE",{confirmation});client.clear();window.location.assign("/");}catch(e){notify(errorText(e));setBusy(false);}}}><p>This permanently deletes this account and its database records.</p><Field label="Type DELETE to confirm"><Input name="confirmation" required/></Field><Button variant="danger" type="submit" disabled={busy}>Delete account and data</Button></form></Modal>}
  </>;
}
