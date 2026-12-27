"use client";

import { useEffect, useRef, useState, type FormEvent, type ReactNode, type SetStateAction } from "react";
import { QueryClient, QueryClientProvider, useQuery, useQueryClient } from "@tanstack/react-query";
import { Activity, CalendarDays, Check, ChevronRight, Code2, Database, ExternalLink, GitPullRequest, Home, Inbox, ListTodo, Mail, Menu, MessageSquareText, Plus, Search, Settings2, Share2, Sparkles, X } from "lucide-react";
import { Choices, Disclosure } from "../components/choices";
import { Modal } from "../components/modal";
import { Button, Input, Textarea } from "../components/ui";
import { ApiError, api, date, kinds, pretty, runState, safeLink, statuses, tools, type Action, type AssistantThread, type Connection, type Run, type Settings, type Source, type Summary, type Task, type TaskDetail, type View } from "./api";
import { invalidateConnections, invalidateDemo, invalidateSettings, invalidateTasks } from "./query-keys";

import { AdvancedMonitoring, BriefingGroups, MonitoringSummary, ProactiveSettings, useBriefing, useMonitoringSettings, type BriefingPlan, type MonitoringProvider } from "./proactive";
import { ActionInbox, Assistant, type Turn } from "./assistant";
import { RunReview } from "./action-review";
import { PersonalActions } from "./personal-actions";
import { AgentConnections, ImportSettings, RetrievalLog, SourceEvidenceDialog, SourceEvidenceLink, macLauncher } from "./imports";
import { MemoryView } from "./memory";

const nav = [
  {key:"home",name:"Home",icon:Home}, {key:"threads",name:"Threads",icon:MessageSquareText},
  {key:"memory",name:"Memory",icon:Database}, {key:"agent",name:"Agents",icon:Share2},
] as const;
const providerNames:Record<string,string> = {demo:"Demo",gmail:"Gmail",github:"GitHub",calendar:"Google Calendar",files:"Local files",chatgpt:"ChatGPT",claude:"Claude",manual:"Manual"};
const codingProviders={codex:"OpenAI Codex",claude:"Claude Code",grok:"Grok Build",antigravity:"Google Antigravity"} as const;
const labels:Record<View,{title:string; description:string}> = {
  home:{title:"Home",description:""},
  threads:{title:"Threads",description:""},
  prepare:{title:"Prepare",description:"Review what Continuum noticed and decide what to prepare."},
  loops:{title:"Commitments",description:"Track commitments and suggested next steps."},
  memory:{title:"Memory",description:"Find decisions, conversations, and events."},
  agent:{title:"Agents",description:"Review checkpoints, follow running work, and verify outcomes."},
  coding:{title:"Coding sessions",description:"Review coding results and suggested changes."},
  connections:{title:"Connections",description:"Choose the accounts and sources Continuum can access."},
  settings:{title:"Settings",description:"Manage privacy, connections, and how Continuum helps."},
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
  const [turnsByThread,setTurnsByThread]=useState<Record<string,Turn[]>>({});
  const [activeThread,setActiveThread]=useState("");
  const draftSequence=useRef(0);
  const newDraft=()=> "draft-"+Date.now()+"-"+(++draftSequence.current);
  const [homeDraft,setHomeDraft]=useState("draft-0");
  const [draftProject,setDraftProject]=useState<string>();
  const selectedThread=useRef("");
  const [task,setTask]=useState("");
  const [newTask,setNewTask]=useState<string|null>(null);
  const [run,setRun]=useState("");
  const [workflowTask,setWorkflowTask]=useState("");
  const [selection,select]=useState<{id:string;kind:"workflow"|"run"}>();
  const [planner,setPlanner]=useState(false);
  const [command,setCommand]=useState(false);
  const [mobileNav,setMobileNav]=useState(false);
  const [offline,setOffline]=useState(false);
  const [memoryLocation,setMemoryLocation]=useState("");
  const [memoryQuery,setMemoryQuery]=useState("");
  const [focusApprovals,setFocusApprovals]=useState(false);
  const [appearance,setAppearance]=useState<"system"|"dark"|"light">("system");
  const [briefingPlan,setBriefingPlan]=useState<BriefingPlan>();
  const [draft,setDraft]=useState<{task?:string;tool?:string;parentRun?:string}>();
  const client=useQueryClient();
  const me=useQuery({queryKey:["me"],queryFn:()=>api<{email:string;id:string}>("me")});
  const threads=useQuery({queryKey:["assistant-threads"],queryFn:()=>api<AssistantThread[]>("assistant/threads"),enabled:!!me.data});
  const conversationKey=view==="home"?homeDraft:(activeThread||threads.data?.[0]?.id||"");
  const threadId=conversationKey&&!conversationKey.startsWith("draft-")?conversationKey:undefined;
  const listedThread=threads.data?.find(item=>item.id===threadId);
  const threadDetail=useQuery({queryKey:["assistant-threads","detail",threadId],
    queryFn:()=>api<AssistantThread[]>("assistant/threads?id="+threadId),
    enabled:view==="threads"&&!!threadId&&threads.isSuccess&&!listedThread});
  const currentThread=listedThread??threadDetail.data?.[0];
  const savedTurns=useQuery({queryKey:["assistant-turns",threadId],queryFn:()=>api<{id:number;question:string;reply:NonNullable<Turn["answer"]>&{run?:string;question?:boolean}}[]>("assistant/turns?thread="+threadId),enabled:!!me.data&&!!threadId&&view==="threads"});
  const persisted=savedTurns.data?.map(item=>({question:item.question,turnId:item.id,answer:item.reply,workflow:item.reply.workflow,run:item.reply.run,clarification:item.reply.question}))??[];
  const promotedThreads=useRef<Record<string,string>>({});
  const resolveThreadKey=(key:string)=>{
    let current=key;
    while(promotedThreads.current[current]&&promotedThreads.current[current]!==current){
      current=promotedThreads.current[current];
    }
    return current;
  };
  const turns=turnsByThread[conversationKey]??persisted;
  function setTurns(update:SetStateAction<Turn[]>){
    const target=resolveThreadKey(conversationKey);
    setTurnsByThread(previous=>{
      const current=previous[target]??(target===conversationKey?persisted:[]);
      return {...previous,[target]:typeof update==="function"?update(current):update};
    });
  }
  function setThread(id:string){
    selectedThread.current=id;
    setActiveThread(id);
  }
  function savedThread(result:AssistantThread){
    if(!threadId){
      promotedThreads.current[conversationKey]=result.id;
      setTurnsByThread(previous=>{
        const next={...previous,[result.id]:previous[conversationKey]??[]};
        delete next[conversationKey];
        return next;
      });
      if(conversationKey===homeDraft)setHomeDraft(newDraft());
      if(selectedThread.current===conversationKey&&lowerView()==="threads"){
        setThread(result.id);
        window.history.replaceState({}, "", "/?view=threads&thread="+encodeURIComponent(result.id));
        setMemoryLocation(window.location.search);
      }
    }
    client.setQueryData<AssistantThread[]>(["assistant-threads"],previous=>[
      {...previous?.find(item=>item.id===result.id),...result},
      ...(previous??[]).filter(item=>item.id!==result.id),
    ]);
    void client.invalidateQueries({queryKey:["assistant-threads"]});
    void client.invalidateQueries({queryKey:["assistant-turns",result.id]});
  }
  async function clearTurns(){
    if(!threadId){setTurns([]);return;}
    await api("assistant/turns?thread="+threadId,"DELETE");
    client.setQueryData(["assistant-turns",threadId],[]);
    setTurns([]);
    void client.invalidateQueries({queryKey:["assistant-threads"]});
  }
  async function renameThread(title:string){
    if(!threadId)return;
    await api("assistant/threads/"+threadId,"PATCH",{title});
    await client.invalidateQueries({queryKey:["assistant-threads"]});
  }
  async function deleteThread(){
    if(!threadId)return;
    await api("assistant/threads/"+threadId,"DELETE");
    client.setQueryData<AssistantThread[]>(["assistant-threads"],previous=>previous?.filter(item=>item.id!==threadId));
    setTurnsByThread(previous=>{
      const next={...previous};
      delete next[threadId];
      return next;
    });
    navigate("threads");
    void client.invalidateQueries({queryKey:["assistant-threads"]});
  }
  const briefing=useBriefing(!!me.data);
  const projects=useQuery({queryKey:["projects",0],queryFn:()=>api<{id:string;name:string}[]>("projects?offset=0"),enabled:!!me.data});
  useEffect(()=>{
    const saved=localStorage.getItem("continuum-appearance");
    if(saved==="dark"||saved==="light")setAppearance(saved);
    const sync=()=>setOffline(!navigator.onLine);
    sync();
    window.addEventListener("online",sync);
    window.addEventListener("offline",sync);
    return ()=>{window.removeEventListener("online",sync);window.removeEventListener("offline",sync);};
  },[]);
  useEffect(()=>{document.documentElement.dataset.appearance=appearance;},[appearance]);
  function updateAppearance(next:typeof appearance){
    setAppearance(next);localStorage.setItem("continuum-appearance",next);
  }
  const connections=useQuery({queryKey:["connections"],queryFn:()=>api<Connection[]>("connections"),enabled:!!me.data});
  const connected=connections.data?.filter(item=>item.status==="connected"&&item.provider!=="demo");
  const activeSources=[...new Set(connected?.map(item=>item.provider))];
  const summary=useQuery({queryKey:["overview"],queryFn:()=>api<Summary>("overview"),enabled:!!me.data});
  useEffect(()=>{
    function callback(){
      const params=new URLSearchParams(window.location.search);
      const selected=params.get("thread");
      if(lowerView()==="home")setHomeDraft(newDraft());
      const draft=selected==="new"||(!selected&&lowerView()==="threads"&&params.has("project"));
      const restored=window.history.state?.threadDraft;
      setThread(draft?(typeof restored==="string"&&restored.startsWith("draft-")?restored:newDraft()):selected??"");
      setDraftProject(params.get("project")??undefined);
      setView(lowerView());setMemoryLocation(window.location.search);setMemoryQuery("");
      setTask("");setRun("");setDraft(undefined);setNewTask(null);setWorkflowTask("");
      select(undefined);setBriefingPlan(undefined);setPlanner(false);setMobileNav(false);setCommand(false);
    }
    callback();window.addEventListener("popstate",callback);
    const params=new URLSearchParams(window.location.search);
    const oauth=params.get("oauth");
    if(oauth){
      setNotice(oauth==="connected"?"Account connected":"Authorization ended: "+oauth.replaceAll("-"," "));
      params.delete("oauth");
      const clean=window.location.pathname+(params.toString()?"?"+params.toString():"")+window.location.hash;
      window.history.replaceState(window.history.state,"",clean);
    }
    return ()=>window.removeEventListener("popstate",callback);
  },[]);
  useEffect(()=>{
    function command(event:KeyboardEvent){
      if(me.data&&(event.metaKey||event.ctrlKey)&&event.key.toLowerCase()==="k"){event.preventDefault();if(!document.querySelector("dialog[open]"))setCommand(true);}
    }
    window.addEventListener("keydown",command);return ()=>window.removeEventListener("keydown",command);
  },[me.data]);
  useEffect(()=>{if(!notice)return;const timer=setTimeout(()=>setNotice(""),6000);return ()=>clearTimeout(timer);},[notice]);
  function navigate(v:View,project?:string,query?:string,anchor?:string,threadSelection?:string){
    const params=new URLSearchParams();
    if(v!=="home")params.set("view",v==="connections"?"settings":v);
    if(project)params.set("project",project);
    let threadDraft:string|undefined;
    if(v==="threads"){
      const selection=threadSelection??(query||project?newDraft():"");
      setThread(selection);
      setDraftProject(project);
      if(selection.startsWith("draft-"))threadDraft=selection;
      if(selection)params.set("thread",threadDraft?"new":selection);
    }
    if(v==="home")setHomeDraft(newDraft());
    if(v==="memory"&&project)params.set("panel","overview");
    if(v==="memory"&&anchor==="all-projects")params.set("panel","projects");
    const hash=anchor?"#"+anchor:v==="connections"?"#connections":v==="memory"&&project?"#project-memory":"";
    const url="/"+(params.size?"?"+params:"")+hash;
    if(url!==window.location.pathname+window.location.search+window.location.hash||threadDraft!==window.history.state?.threadDraft)
      window.history.pushState(threadDraft?{threadDraft}:{}, "",url);
    if(view==="settings"&&(v==="settings"||v==="connections"))window.dispatchEvent(new HashChangeEvent("hashchange"));
    setView(v==="connections"?"settings":v);setMemoryLocation(window.location.search);setMemoryQuery(query??"");
    setTask("");setRun("");setDraft(undefined);setNewTask(null);setWorkflowTask("");select(undefined);setBriefingPlan(undefined);setPlanner(false);setMobileNav(false);setCommand(false);
    window.scrollTo(0,0);
  }
  useEffect(()=>{
    if(view==="home"&&focusApprovals){
      document.getElementById("review-inbox")?.focus();
      setFocusApprovals(false);
    }
  },[view,focusApprovals]);
  function askNoticed(question:string,projectName:string) {
    const matches=projects.data?.filter(item=>item.name.toLowerCase()===projectName?.toLowerCase());
    navigate("threads",matches?.length===1?matches[0].id:undefined,question);
  }
  function openApprovals(){navigate("home");setFocusApprovals(true);}
  function reviewWorkflow(id:string){setTask("");select({kind:"workflow",id});}
  function openAgentsTab(tab:"runs"|"automations"|"history"){
    const url=tab==="runs"?"/?view=agent":"/?view=agent&tab="+tab;
    if(url!==window.location.pathname+window.location.search)window.history.pushState({},"",url);
    setMemoryLocation(window.location.search);
    window.scrollTo(0,0);
  }
  function openAgentAction(action:NonNullable<typeof selection>){
    const params=new URLSearchParams(window.location.search);
    params.set("view","agent");
    params.set("action",action.id);
    params.set("kind",action.kind);
    window.history.pushState({},"","/?"+params);
    setMemoryLocation(window.location.search);
    window.scrollTo(0,0);
  }
  function prepare(plan?:BriefingPlan, taskID=""){setTask("");setWorkflowTask(taskID);setBriefingPlan(plan);setPlanner(true);}
  async function demo(){
    try{await api("demo","POST",{});await invalidateDemo(client);setNotice("Demo workspace loaded");}catch(e){setNotice(errorText(e));}
  }
  async function logout(){
    try{await api("me/logout","POST",{});client.clear();window.location.assign("/");}catch(e){setNotice(errorText(e));}
  }
  if(me.isPending)return <div className="splash"><Brand/><p>Opening your workspace…</p></div>;
  if(!me.data){
    if(me.error instanceof ApiError&&me.error.status===401)return <Auth done={()=>client.invalidateQueries({queryKey:["me"]})}/>;
    return <div className="splash"><Brand/><p role="alert">{errorText(me.error)}</p><Button onClick={()=>me.refetch()}>Retry</Button></div>;
  }
  const renderRun=(id:string,chat=false,standalone=false)=><RunReview key={id} id={id} chat={chat} standalone={standalone} publish={()=>{select(undefined);setDraft({tool:"github.comment",parentRun:id});setRun("");}} applyPatch={()=>{select(undefined);setDraft({tool:"coding.apply",parentRun:id});setRun("");}}/>;
  const renderReview=(value:NonNullable<typeof selection>,standalone=false)=>value.kind==="run"?renderRun(value.id,false,standalone):
    <PersonalActions key={value.id} initialWorkflow={value.id} standalone={standalone} onPrepared={id=>standalone?openAgentAction({kind:"workflow",id}):select({kind:"workflow",id})} openConnections={()=>navigate("connections")} openTask={id=>{select(undefined);setTask(id);}}/>;
  const conversation=view==="home"||view==="threads";
  const routeParams=new URLSearchParams(memoryLocation);
  const requestedProject=routeParams.get("project");
  const projectId=requestedProject&&/^[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}$/i.test(requestedProject)?requestedProject:null;
  const agentTab=routeParams.get("tab")==="history"?"history":routeParams.get("tab")==="automations"?"automations":"runs";
  const actionId=routeParams.get("action");
  const actionKind=routeParams.get("kind");
  const agentAction:typeof selection=actionId&&/^[a-z\d-]+$/i.test(actionId)&&(actionKind==="run"||actionKind==="workflow")?{id:actionId,kind:actionKind}:undefined;
  const account=me.data.email.split("@")[0];
  const sidebarLinks=<>
    <nav className="nav-section" aria-label="Main navigation">
      {nav.map(n=>{
        const active=view===n.key||(n.key==="agent"&&["loops","coding"].includes(view));
        return <button key={n.key} className={active?"nav active":"nav"} aria-current={active?"page":undefined} aria-label={n.name} onClick={()=>navigate(n.key)}>
          <n.icon size={16}/><span>{n.name}</span>{n.key==="agent"&&!!summary.data?.approval&&<span className="nav-count" aria-label={summary.data.approval+" awaiting approval"}>{summary.data.approval}</span>}
        </button>;
      })}
    </nav>
    {!!projects.data?.length&&<nav className="sidebar-projects" aria-label="Projects">
      <p className="eyebrow">Projects</p>
      {projects.data.slice(0,5).map(project=><button key={project.id} className="nav" aria-current={view==="memory"&&projectId===project.id?"page":undefined} onClick={()=>navigate("memory",project.id)}><span className="project-dot"/><span>{project.name}</span></button>)}
      {projects.data.length>5&&<button className="nav" onClick={()=>navigate("memory",undefined,undefined,"all-projects")}>All projects</button>}
    </nav>}
    <div className="sidebar-bottom">
      <button className={"nav"+(view==="settings"?" active":"")} aria-current={view==="settings"?"page":undefined} onClick={()=>navigate("settings")}><Settings2 size={16}/><span>Settings</span></button>
      <button className="profile" aria-label="Account settings" onClick={()=>navigate("settings")}><b>{account.charAt(0).toUpperCase()}</b><span><strong>{account}</strong><small className="workspace-status"><i aria-hidden="true" data-offline={offline}/>{offline?"Offline":summary.data?.demo?"Demo · Sample data":connected?"Local · "+connected.length+(connected.length===1?" source":" sources"):"Local"}</small></span></button>
    </div>
  </>;
  return <div className="shell">
    <a className="skip-link" href="#main-content">Skip to content</a>
    <aside className="sidebar">
      <Brand/>
      <button className="command-trigger" onClick={()=>setCommand(true)}><Search size={15}/><span>Search or jump to…</span><kbd>⌘K</kbd></button>
      {sidebarLinks}
    </aside>
    <header className="mobile-bar">{view==="home"?<Brand/>:<button className="mobile-back" onClick={()=>navigate(agentAction?"agent":"home")}>← {agentAction?"Agents":"Home"}</button>}{view==="threads"&&<h1 className="mobile-thread-title">Threads</h1>}<div className="inline">
      <Button className="icon" variant="ghost" aria-label="Search or jump to" onClick={()=>setCommand(true)}><Search size={19}/></Button>
      <Button className="icon" variant="ghost" aria-label="Open navigation" aria-haspopup="dialog" onClick={()=>setMobileNav(true)}><Menu size={20}/></Button>
    </div></header>
    <div className="main-area">
      {offline&&<p className="offline-notice" role="status">Offline · New requests and live updates are unavailable.</p>}
      <main id="main-content" tabIndex={-1} className={"content"+(conversation?" assistant-home":view==="agent"?" agents-page":view==="prepare"?" prepare-page":view==="settings"?" settings-page":"")}>
        {!conversation&&view!=="settings"&&!(view==="memory"&&projectId)&&!(view==="agent"&&agentAction)&&<div className="heading"><div>{summary.data?.demo&&<span className="pill demo-pill"><span/> Demo workspace</span>}
          <h1>{labels[view].title}</h1>{labels[view].description&&<p>{labels[view].description}</p>}</div>
          {view==="loops"&&<Button onClick={()=>setNewTask("")}><Plus size={17}/> New task</Button>}
          {view==="coding"&&<div className="inline">
            <Button variant="outline" onClick={()=>prepare()}>Plan coding workflow</Button>
            <Button onClick={()=>setDraft({tool:"coding.run"})}><Plus size={17}/> New coding run</Button>
          </div>}
        </div>}
        {conversation&&<Assistant initialQuestion={view==="threads"?memoryQuery:""} projectScope={view==="threads"&&!threadId?draftProject:undefined} thread={view==="threads"} offline={offline}
          threadId={threadId} threadKey={conversationKey} activeThread={currentThread}
          threadList={threads.data??[]} threadListError={threads.error?.message}
          onSelectThread={id=>navigate("threads",undefined,undefined,undefined,id)}
          onNewThread={()=>navigate("threads",undefined,undefined,undefined,newDraft())}
          onStartHome={()=>navigate("threads",undefined,undefined,undefined,homeDraft)}
          onSavedThread={savedThread} onRenameThread={renameThread} onDeleteThread={deleteThread}
          draftProjectName={projects.data?.find(item=>item.id===draftProject)?.name}
          historyPending={view==="threads"&&(threads.isPending||!!threadId&&savedTurns.isPending)}
          historyError={savedTurns.error?errorText(savedTurns.error):undefined} retryHistory={()=>void savedTurns.refetch()}
          turns={turns} setTurns={setTurns} onClear={clearTurns} openApprovals={openApprovals} openTask={setTask} navigate={navigate} renderRun={id=>renderRun(id,true)}>
          <div className="home-briefing">
            <HomeGreeting account={account} data={briefing.data} summary={summary.data} providers={activeSources} openPrepare={()=>navigate("prepare")} openThread={threads.data?.some(item=>item.turn_count)?()=>navigate("threads"):undefined}/>
            <ActionInbox openTask={setTask} data={briefing.data} error={briefing.error} prepare={prepare} select={select} askNoticed={askNoticed} reviewWorkflow={reviewWorkflow}/>
            {summary.data&&!summary.data.demo&&!summary.data.hasSources&&<section className="stack home-group" aria-label="Set up your workspace">
              <h2>Add your first source</h2>
              <p>Connect an account, choose local folders, or import past conversations so Home can use your context.</p>
              <div><Button onClick={()=>navigate("connections")}>Set up sources</Button></div>
              <details><summary>Try sample data</summary><Button variant="outline" onClick={demo}>Load demo workspace</Button></details>
            </section>}
          </div>
        </Assistant>}
        {view==="prepare"&&<>
          {briefing.isPending&&<p className="muted" role="status">Loading your briefing…</p>}
          {briefing.error&&<Button variant="outline" disabled={offline} onClick={()=>void briefing.refetch()}>Retry briefing</Button>}
          {briefing.data&&!briefing.data.enabled&&<div className="inline prepare-settings">
            <p className="muted">Proactive monitoring is off.</p><Button variant="outline" onClick={()=>navigate("settings",undefined,undefined,"monitoring")}>Set up assistance</Button>
          </div>}
          {(briefing.data||briefing.error)&&<BriefingGroups data={briefing.data} error={briefing.error} openTask={setTask} prepare={prepare} reviewWorkflow={reviewWorkflow} covered={[]} askNoticed={askNoticed}/>}
        </>}
        {view==="loops"&&<Loops open={setTask}/>}
        {view==="memory"&&<MemoryView key={memoryLocation+"|"+memoryQuery} initialQuery={memoryQuery} notify={setNotice} open={setTask}
          ask={(project,question)=>navigate("threads",project,question)}/>}
        {view==="agent"&&(agentAction?<section className="stack agent-run-page" aria-label="Run details">
          <div><Button variant="ghost" onClick={()=>openAgentsTab(agentTab)}>Back to {agentTab==="history"?"History":"Runs"}</Button></div>
          {renderReview(agentAction,true)}
        </section>:<>
          <div className="agent-page-header">
            <div className="tabs memory-views" role="group" aria-label="Agents views">
              {([{id:"runs",label:"Runs"},{id:"automations",label:"Automations"},{id:"history",label:"History"}] as const).map(tab=>
                <Button key={tab.id} aria-pressed={agentTab===tab.id} variant={agentTab===tab.id?"outline":"ghost"} onClick={()=>openAgentsTab(tab.id)}>{tab.label}</Button>)}
            </div>
          </div>
          {agentTab==="automations"?<div className="stack agent-automations">
            <h2>Background assistance</h2><div className="project-overview"><ProactiveSettings embedded/><div className="project-aside"><MonitoringSummary data={briefing.data}/></div></div>
            <a href="/?view=settings#advanced">Schedules, limits, and feedback</a>
          </div>:<>
            {agentTab==="runs"&&<form className="prompt-handoff" onSubmit={event=>{
              event.preventDefault();
              const prompt=String(new FormData(event.currentTarget).get("prompt")??"").trim();
              if(prompt)navigate("threads",undefined,prompt);
            }}><Input name="prompt" aria-label="Hand off a task" placeholder="Hand off a task…" maxLength={3000} required/>
              <Button type="submit">Continue</Button></form>}
            {agentTab==="runs"&&<div className="agent-destinations">
              <div className="inline" role="group" aria-label="Prepare work">
                <Button variant="outline" onClick={()=>prepare()}>Plan a workflow</Button>
                <Button variant="ghost" onClick={()=>setDraft({})}>Prepare a single action</Button>
              </div>
              <nav className="inline" aria-label="Agent work">
                <button className="text-link" onClick={()=>navigate("loops")}>Commitments</button>
                <button className="text-link" onClick={()=>navigate("coding")}>Coding sessions</button>
              </nav>
            </div>}
            <ActionInbox openTask={setTask} select={openAgentAction} activity historyOnly={agentTab==="history"}/>
          </>}
        </>)}
        {view==="coding"&&<Runs coding open={setRun} openWorkflow={reviewWorkflow}/>}
        {view==="connections"&&<ConnectionsAndData demo={demo} notify={setNotice}/>}
        {view==="settings"&&<SettingsSections accountId={me.data.id} demonstration={!!summary.data?.demo} demo={demo} logout={logout} notify={setNotice} appearance={appearance} updateAppearance={updateAppearance}/>}
      </main>
    </div>
    {mobileNav&&<Modal title="Navigation" close={()=>setMobileNav(false)}>{sidebarLinks}</Modal>}
    {command&&<Modal title="Search or jump to" minimal close={()=>setCommand(false)}><CommandMenu projects={projects.data??[]} navigate={navigate}/></Modal>}
    {selection&&<Modal title="Action details" close={()=>select(undefined)}>{renderReview(selection)}</Modal>}
    {task&&<TaskSheet id={task} close={()=>setTask("")} notify={setNotice} workflow={()=>prepare(undefined,task)} openWorkflow={reviewWorkflow} plan={(tool)=>{setDraft({task,tool});setTask("");}}/>}
    {planner&&<Modal title={view==="coding"?"Plan coding workflow":"Plan a workflow"} close={()=>setPlanner(false)}><PersonalActions key={workflowTask||briefingPlan?.suggestion}
      codingOnly={view==="coding"} initialTask={workflowTask} briefingPlan={briefingPlan} openConnections={()=>navigate("connections")} openTask={id=>{setPlanner(false);setTask(id);}}
      onPrepared={id=>{setPlanner(false);reviewWorkflow(id);}}/></Modal>}
    {newTask!==null&&<TaskEditor initialTitle={newTask} close={()=>setNewTask(null)} notify={setNotice}/>}
    {draft&&<DraftSheet {...draft} openConnections={()=>navigate("connections")} close={()=>setDraft(undefined)} created={id=>{setDraft(undefined);if(!conversation)navigate(draft.tool==="coding.run"?"coding":"agent");setRun(id);}}/>}
    {run&&<Modal title="Action details" close={()=>setRun("")}>{renderRun(run)}</Modal>}
    {notice&&<div className="toast" role="status">{notice}<button aria-label="Dismiss notification" onClick={()=>setNotice("")}><X size={15}/></button></div>}
  </div>;
}

function Brand(){return <div className="brand"><span className="brand-symbol" aria-hidden="true"/><strong>Continuum</strong></div>;}

function HomeGreeting({account,data,summary,providers,openPrepare,openThread}:{account:string;providers:string[];data?:ReturnType<typeof useBriefing>["data"];summary?:Summary;openPrepare:()=>void;openThread?:()=>void}){
  const {data:settings}=useQuery({queryKey:["settings"],queryFn:()=>api<Settings>("settings")});
  const now=new Date();
  const timeZone=settings?.timezone;
  const hour=Number(new Intl.DateTimeFormat("en",{timeZone,hour:"numeric",hourCycle:"h23"}).format(now));
  const timestamp=new Intl.DateTimeFormat("en",{timeZone,weekday:"long",month:"long",day:"numeric"}).format(now);
  const greeting=hour<12?"Good morning":hour<18?"Good afternoon":"Good evening";
  const name=account.split(/[._+-]/).find(Boolean)?.replace(/^./,letter=>letter.toUpperCase())||account;
  const firstFinding=data?.suggestions.find(item=>!item.workflow);
  return <header className="home-intro">
    <p className="eyebrow">{timestamp}
      {data?.enabled&&!data.unhealthy&&<span role="status"> · {data.notify?"New briefing items":"Monitoring active"}</span>}</p>
    <h1>{greeting}, {name}.</h1>
    <p>{summary?.approval?summary.approval+(summary.approval===1?" change needs":" changes need")+" your approval. ":""}
      {data?.unhealthy?"Proactive assistance needs attention.":firstFinding?<>Continuum noticed <button className="text-link" onClick={openPrepare}>{firstFinding.title}</button>.</>:data?.enabled?"Nothing new has surfaced.":summary&&!summary.demo&&!summary.hasSources?"Add a source to make this briefing yours.":"Ask about your work, recall a decision, or prepare an action."}</p>
    {!!providers.length&&<p className="eyebrow source-attribution">From {providers.map(provider=>providerNames[provider]??pretty(provider)).join(" · ")}</p>}
    <div className="home-intro-links">
      <Button variant="ghost" onClick={openPrepare}>Full briefing <span aria-hidden="true">→</span></Button>
      {openThread&&<Button variant="ghost" onClick={openThread}>Continue conversation</Button>}
      {summary?.demo&&<span className="pill demo-pill"><span/> Demo workspace</span>}
    </div>
  </header>;
}

function CommandMenu({projects,navigate}:{projects:{id:string;name:string}[];navigate:(view:View,project?:string,query?:string)=>void}){
  const [query,setQuery]=useState("");
  const [active,setActive]=useState(0);
  const search=useRef<HTMLInputElement>(null);
  useEffect(()=>{search.current?.focus();},[]);
  const term=query.trim();
  const matches=(name:string)=>name.toLocaleLowerCase().includes(term.toLocaleLowerCase());
  const groups:{label:string;items:{name:string;view:View;project?:string;prompt?:string}[]}[]=[
    {label:"Ask Continuum",items:term?[{name:"Ask Continuum: “"+term+"”",view:"threads",prompt:term}]:[]},
    {label:"Go to",items:[...nav.map(item=>({name:item.name,view:item.key})),{name:"Prepare",view:"prepare"},{name:"Settings",view:"settings"}].filter(item=>matches(item.name)) as {name:string;view:View}[]},
    {label:"Projects",items:projects.filter(project=>matches(project.name)).slice(0,8).map(project=>({name:project.name,view:"memory",project:project.id}))},
    {label:"Memory",items:term?[{name:"Search Memory for “"+term+"”",view:"memory",prompt:term}]:[]},
  ];
  const choices=groups.flatMap(group=>group.items);
  function choose(item:typeof choices[number]|undefined){
    if(item)navigate(item.view,item.project,item.prompt);
  }
  return <form className="command-menu" onSubmit={event=>{event.preventDefault();choose(choices[active]);}}>
    <div className="command-search"><Search size={18} aria-hidden="true"/><Input role="combobox" aria-label="Search commands and projects"
      aria-expanded="true" aria-controls="command-options" aria-autocomplete="list" aria-activedescendant={choices[active]?"command-option-"+active:undefined}
      placeholder="Ask, search, or jump to…" ref={search} value={query} maxLength={3000}
      onChange={event=>{setQuery(event.target.value);setActive(0);}} onKeyDown={event=>{
        if(!choices.length||!["ArrowUp","ArrowDown"].includes(event.key))return;
        event.preventDefault();
        const next=(active+(event.key==="ArrowDown"?1:-1)+choices.length)%choices.length;
        setActive(next);
        document.getElementById("command-option-"+next)?.scrollIntoView({block:"nearest"});
      }}/><kbd>Esc</kbd></div>
    <div id="command-options" className="command-options" role="listbox" aria-label="Commands">
      {groups.filter(group=>group.items.length).map(group=><div key={group.label} role="group" aria-label={group.label}>
        <p className="eyebrow" aria-hidden="true">{group.label}</p>
        {group.items.map(item=>{
          const index=choices.indexOf(item);
          return <button className="nav" key={item.project??item.view} type="button" role="option" tabIndex={-1}
            aria-selected={index===active} id={"command-option-"+index} onClick={()=>choose(item)}>
            {item.project&&<span className="project-dot"/>}<span>{item.name}</span><ChevronRight size={14}/>
          </button>;
        })}
      </div>)}
    </div>
    <footer><kbd>↑ ↓</kbd> Navigate <kbd>↵</kbd> Open <kbd>Esc</kbd> Close</footer>
  </form>;
}

function Auth({done}:{done:()=>void}){
  const [mode,setMode]=useState("register"), [error,setError]=useState(""), [busy,setBusy]=useState(false);
  async function submit(e:FormEvent<HTMLFormElement>){
    e.preventDefault();setError("");const form=new FormData(e.currentTarget);
    const email=String(form.get("email")??"").trim();
    const password=String(form.get("password")??"");
    if(!/^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(email)){setError("Invalid email address");return;}
    if(password.length<12){setError("Use at least 12 characters");return;}
    setBusy(true);try{await api("auth/"+mode,"POST",{email,password});done();}catch(e){setError(errorText(e));}finally{setBusy(false);}
  }
  return <main className="auth"><div className="auth-pane"><Brand/><div className="auth-copy"><div className="auth-symbol"><Activity size={70}/></div><h1>Keep track of what’s still open.</h1><p>Find decisions in your connected sources, review commitments, and approve next steps from one local workspace.</p></div><small>Personal memory and task management</small></div>
    <div className="auth-form"><div><h1>{mode==="register"?"Create your local account":"Sign in"}</h1><p>{mode==="register"?"Connect your accounts or try sample data.":"Open your Continuum workspace."}</p>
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
  const [filters,setFilters]=useState(false);
  const q=new URLSearchParams({status,origin,project,kind,priority,soon:String(soon),offset:String(50*page)});
  const tasks=useQuery({queryKey:["tasks",q.toString()],queryFn:()=>api<Task[]>("tasks?"+q),refetchInterval:5000});
  const filtered=!!(status||origin||project||kind||priority||soon);
  return <section className="stack">
    <div><Button variant="ghost" aria-expanded={filters} aria-controls="task-filters" onClick={()=>setFilters(!filters)}>
      {filters?"Hide filters":filtered?"Filters applied":"Filter tasks"}</Button></div>
    <div className="filters" id="task-filters" hidden={!filters}>
    <select aria-label="Status" value={status} onChange={e=>{setStatus(e.target.value);setPage(0);}}><option value="">All statuses</option>{["historical_candidate",...statuses].map(s=><option key={s} value={s}>{pretty(s)}</option>)}</select>
    <select aria-label="Source" value={origin} onChange={e=>{setOrigin(e.target.value);setPage(0);}}><option value="">All sources</option>{Object.entries(providerNames).map(([k,v])=><option key={k} value={k}>{v}</option>)}</select>
    <select aria-label="Task type" value={kind} onChange={e=>{setKind(e.target.value);setPage(0);}}><option value="">All types</option>{kinds.map(k=><option key={k} value={k}>{pretty(k)}</option>)}</select>
    <select aria-label="Priority" value={priority} onChange={e=>{setPriority(e.target.value);setPage(0);}}><option value="">Any priority</option><option value="1">High</option><option value="2">Normal</option><option value="3">Low</option></select>
    <Input aria-label="Project" placeholder="Filter project" value={project} onChange={e=>{setProject(e.target.value);setPage(0);}}/>
    <label className="check"><input type="checkbox" checked={soon} onChange={e=>{setSoon(e.target.checked);setPage(0);}}/> Due in 7 days</label>
  </div><ErrorLine error={tasks.error}/>{tasks.isPending?<p className="loading">Loading tasks…</p>:<TaskRows tasks={tasks.data??[]} open={open}/>}
  {(page>0||tasks.data?.length===50)&&<div className="panel-footer"><Button variant="outline" disabled={page===0} onClick={()=>setPage(page-1)}>Previous</Button><Button variant="outline" disabled={tasks.data?.length!==50} onClick={()=>setPage(page+1)}>Next</Button></div>}</section>;
}
function TaskEditor({task,initialTitle,close,notify}:{task?:Task;initialTitle?:string;close:()=>void;notify:Notify}){
  const client=useQueryClient();
  const [error,setError]=useState(""),[busy,setBusy]=useState(false);
  async function submit(e:FormEvent<HTMLFormElement>){
    e.preventDefault();const form=new FormData(e.currentTarget);const due=String(form.get("due")||"");
    setError("");setBusy(true);try{
      await api(task?"tasks/"+task.id:"tasks",task?"PATCH":"POST",{title:form.get("title"),description:form.get("description"),project:form.get("project"),kind:form.get("kind"),priority:Number(form.get("priority")),dueAt:due?new Date(due).toISOString():null});
      await invalidateTasks(client, task?.id);notify(task?"Task updated":"Task created");close();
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
  const [evidence,setEvidence]=useState("");
  const client=useQueryClient();
  const q=useQuery({queryKey:["task",id],queryFn:()=>api<TaskDetail>("tasks/"+id)});
  const t=q.data;
  async function change(status:string){
    setBusy(true);try{await api("tasks/"+id,"PATCH",{status});await invalidateTasks(client, id);notify("Task moved to "+pretty(status).toLowerCase());}catch(e){setError(errorText(e));}finally{setBusy(false);}
  }
  if(edit&&t)return <TaskEditor task={t} close={()=>setEdit(false)} notify={notify}/>;
  if(dependencyEdit&&t)return <DependencyEditor task={t} close={()=>setDependencyEdit(false)} notify={notify}/>;
  return <><Modal title={t?.title??"Task details"} close={close}>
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
      <div><h3>Source evidence</h3>{t.evidence.length?<Sources sources={t.evidence} inspect={setEvidence}/>:<p className="muted">No imported evidence for this task.</p>}</div>
      {!!t.review_evidence?.length&&<div><h3>Later related evidence</h3><Sources sources={t.review_evidence} inspect={setEvidence}/></div>}
      {!!t.related?.length&&<div><h3>Related tasks</h3><ul className="history">{t.related.map(item=><li key={item.id}><span>{item.title}</span><small>{pretty(item.status)} · {pretty(item.origin)}</small></li>)}</ul></div>}
      <details open={t.dependencies.length>0||undefined}><summary>Prerequisites</summary>{t.dependencies.length?<ul className="history">{t.dependencies.map(d=><li key={d.id}><span>{d.title}</span><Badge state={d.status}/></li>)}</ul>:<p className="muted">No prerequisites.</p>}<Button variant="ghost" onClick={()=>setDependencyEdit(true)}>Edit prerequisites</Button></details>
      {!!t.workflows?.length&&<div><h3>Related actions</h3><ul className="history">{t.workflows.map(item=><li key={item.id}><Button variant="ghost" onClick={()=>openWorkflow(item.id)}>{item.goal}</Button><Badge state={item.state}/></li>)}</ul></div>}
      <details><summary>Task history</summary><ul className="history">{t.history.map(h=><li key={h.id}><span>{pretty(h.status)} · {h.reason}</span><small>{date(h.created_at,true)}</small></li>)}</ul></details>
    </div>}
  </Modal>{evidence&&<SourceEvidenceDialog source={evidence} close={()=>setEvidence("")}/>}</>;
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
    try{await api("tasks/"+task.id+"/dependencies","PUT",{dependencies:selected});await invalidateTasks(client, task.id);notify("Prerequisites saved");close();}
    catch(error){setError(errorText(error));}finally{setBusy(false);}
  }}>
    <ErrorLine error={error||q.error}/>
    {candidates.map(d=><label className="check" key={d.id}><input type="checkbox" checked={selected.includes(d.id)} onChange={e=>setSelected(e.target.checked?[...selected,d.id]:selected.filter(id=>id!==d.id))}/>{d.title}</label>)}
    {!q.isPending&&!candidates.length&&<p className="muted">Create another task to add a prerequisite.</p>}
    <Button type="submit" disabled={busy||q.isPending}>Save prerequisites</Button>
  </form></Modal>;
}
function Sources({sources,numbered=false,inspect}:{sources:Source[];numbered?:boolean;inspect?:(source:string)=>void}){
  return <ul className="source-list">{sources.map((s,i)=><li key={s.id}><div><span className="tile neutral"><SourceIcon provider={s.provider??s.kind}/></span>
    <strong>{numbered?"["+(i+1)+"] ":""}{inspect?<SourceEvidenceLink source={s.id} inspect={inspect}>{s.title}</SourceEvidenceLink>:s.title}</strong>
    {safeLink(s.url)&&<a href={safeLink(s.url)} target="_blank" rel="noreferrer" aria-label={"Open source "+s.title}><ExternalLink size={15}/></a>}</div>
    {numbered&&s.evidence?.length?s.evidence.map((span,index)=><p className="preline" key={index}>{span.text}</p>):<p className="preline">{s.body}</p>}
    <small>{s.provider&&providerNames[s.provider]+" · "}{date(s.occurred_at,true)}</small></li>)}</ul>;
}
type Preview={tool:string;payload:Action;connection:string;sourceHash:string;description:string;demo:boolean};
const actionFields:Record<string,[keyof Action,string,boolean?][]> = {
  "task.update":[["status","New status"],["body","Reason",true]],
  "email.draft":[["to","Recipient"],["subject","Subject"],["body","Message",true]],
  "email.send":[["to","Recipient"],["subject","Subject"],["body","Message",true]],
  "calendar.create":[["title","Event title"],["calendar","Calendar ID"],["start","Starts (RFC3339 with offset)"],["end","Ends (RFC3339 with offset)"],["timezone","Time zone"],["attendees","Attendee emails, separated by commas"],["body","Description",true]],
  "calendar.update":[["title","Event title"],["calendar","Calendar ID"],["eventId","Event ID"],["start","Starts (RFC3339 with offset)"],["end","Ends (RFC3339 with offset)"],["timezone","Time zone"],["attendees","Attendee emails, separated by commas"],["body","Description",true]],
  "calendar.delete":[["title","Event title"],["calendar","Calendar ID"],["start","Starts (RFC3339 with offset)"],["eventId","Event ID"]],
  "github.issue":[["repository","Repository (owner/name)"],["title","Issue title"],["body","Description",true]],
  "github.issue.update":[["repository","Repository (owner/name)"],["number","Issue number"],["status","State (open or closed)"],["title","Issue title"],["body","Description",true]],
  "github.comment":[["repository","Repository (owner/name)"],["number","Issue or PR number"],["body","Comment",true]],
  "coding.run":[["repository","Repository (owner/name)"],["agent","Provider"],["intent","Work type"],["base","Base commit (defaults to the runner’s registered commit)"],["prompt","Task instructions",true]],
  "coding.apply":[["title","Title"],["repository","Repository (owner/name)"],["base","Base commit"],["sourceRunId","Source coding run"],["artifactDigest","Patch SHA-256 digest"]],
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
      if(field==="attendees"&&actual==="calendar.update"&&!value.trim()&&!preview.data.payload.attendees?.length){
        delete payload.attendees;
        continue;
      }
      Object.assign(payload,{[field]:field==="attendees"?value.split(",").map(s=>s.trim()).filter(Boolean):value});
    }
    setBusy(true);setError("");
    try{const out=await api<{id:string}>("runs","POST",{task,parentRun,tool:actual,connection:preview.data.connection,sourceHash:preview.data.sourceHash,payload});created(out.id);}catch(e){setError(errorText(e));}finally{setBusy(false);}
  }
  return <Modal title="Prepare an action" close={close}>
    <div className="stack">
      {!task&&!tool&&<Choices label="Action type" value={selected} onChange={setSelected}
        options={Object.entries(tools).filter(([key])=>key!=="task.update"&&(key!=="coding.apply"||!!parentRun))}/>}
      <ErrorLine error={preview.error||error}/>
      {/^(?:Connect |Connection unavailable|Authorize |Select the (?:calendar|repository))/.test(error||(preview.error?.message??""))&&
        <Button variant="outline" onClick={openConnections}>Open Connections</Button>}
      {preview.isPending&&<p>Preparing source context…</p>}
      {preview.data&&<form key={actual} className="stack" onSubmit={submit}>
        <div className="inline"><span className="pill">{preview.data.description}</span>{preview.data.demo&&<span className="pill demo-pill">Simulation</span>}</div>
        {actionFields[actual].map(([field,label,long])=>{
          const raw=preview.data.payload[field];const value=Array.isArray(raw)?raw.join(", "):String(raw??"");
          if((field==="repository"&&parentRun)||(actual==="coding.apply"&&["base","sourceRunId","artifactDigest"].includes(field)))return <Field label={label} key={field}><Input name={field} defaultValue={value} readOnly/></Field>;
          if(field==="status"&&actual==="github.issue.update")return <Choices key={field} label={label} name={field} defaultValue={value}
            options={[["","Unchanged"],["open","Open"],["closed","Closed"]]}/>;
          if(field==="status")return <Choices key={field} label={label} name={field} defaultValue={value}
            options={statuses.filter(status=>status!=="suggested").map(status=>[status,pretty(status)])}/>;
          if(field==="agent")return <Choices key={field} label={label} name={field} defaultValue={value||"codex"}
            options={[["auto","Automatic with approved fallback"],...Object.entries(codingProviders).map(([id,name])=>[id,name+(id==="grok"||id==="antigravity"?" (experimental)":"")] as const)]}/>;
          if(field==="intent")return <Choices key={field} label={label} name={field} defaultValue={value||"triage"} disabled={!!task}
            options={[["coding","Coding"],["review","Review"],["triage","Triage"]]}/>;
          return <Field label={label} key={field}>{long?<Textarea name={field} defaultValue={value} rows={5}/>:<Input name={field} defaultValue={value}/>}</Field>;
        })}
        <Button type="submit" disabled={busy}>{busy?"Saving proposal…":"Request approval"}</Button>
      </form>}
    </div>
  </Modal>;
}
function Runs({coding,open,openWorkflow}:{coding:boolean;open:(id:string)=>void;openWorkflow:(id:string)=>void}){
  const client=useQueryClient();
  const [repoBusy,setRepoBusy]=useState(false);
  const [repoError,setRepoError]=useState("");
  const workflows=useQuery({queryKey:["workflows"],queryFn:()=>api<{id:string;goal:string;completion?:string;state:string}[]>("workflows"),enabled:coding,refetchInterval:3000});
  const plans=workflows.data?.filter(workflow=>workflow.completion==="coding_reports")??[];
  const q=useQuery({queryKey:["runs"],queryFn:()=>api<Run[]>("runs"),refetchInterval:3000});
  const info=useQuery({queryKey:["coding"],queryFn:()=>api<{enabled:boolean;available:boolean;updatedAt?:string;repositories:string[];providers:{agent:keyof typeof codingProviders;model:string;intents:string[];experimental?:boolean}[]}>("coding"),enabled:coding,refetchInterval:15000});
  const list=(q.data??[]).filter(r=>(r.tool==="coding.run"||r.tool==="coding.apply")===coding);
  async function addRepo(){
    setRepoBusy(true);setRepoError("");
    try{
      const res=await macLauncher<{cancelled?:boolean;repository?:string}>("pick-repo",{},120000);
      if(!res.cancelled) await client.invalidateQueries({queryKey:["coding"]});
    }catch(e){setRepoError(errorText(e));}finally{setRepoBusy(false);}
  }
  async function removeRepo(repository:string){
    setRepoBusy(true);setRepoError("");
    try{
      await macLauncher("remove-repo",{repository});
      await client.invalidateQueries({queryKey:["coding"]});
    }catch(e){setRepoError(errorText(e));}finally{setRepoBusy(false);}
  }
  return <>
    {coding&&<section className="flat-section coding-info"><div className="stack">
      <div className="flat-section-head">
        <div><h2>Repository access</h2>
          <p>{info.data?.enabled?(info.data.repositories.length?"Repositories registered with your local runner:":"No repositories registered yet."):"Live coding is unavailable. Try a sample GitHub task in the demo workspace."}</p>
        </div>
        {info.data?.enabled&&<Button variant="outline" disabled={repoBusy} onClick={()=>void addRepo()}>{repoBusy?"Adding…":"Add repository…"}</Button>}
      </div>
      <ErrorLine error={repoError}/>
      {info.data?.enabled&&!!info.data.repositories.length&&<ul className="history">{info.data.repositories.map(repo=><li key={repo}>
        <code>{repo}</code>
        <Button variant="ghost" disabled={repoBusy} onClick={()=>void removeRepo(repo)}>Remove</Button>
      </li>)}</ul>}
    </div></section>}
    {coding&&info.data?.enabled&&<section className="flat-section settings-form stack">
      <div className="flat-section-head">
        <div><h2>Autonomous coding runner</h2><p className="muted">Runs tasks in an isolated scratch workspace using your local Codex or Claude Code CLI (no API keys required) and records handoffs back into shared memory.</p></div>
        <Badge state={info.data.available?"connected":"paused"}/>
      </div>
      {!info.data.available?<div className="stack">
        <p>The background runner is offline. Start it once as a background service (no open terminal needed):</p>
        <code>node runner/host.mjs install</code>
        <p className="muted">Or run <code>node runner/host.mjs</code> in the foreground, and check status with <code>node runner/host.mjs status</code>.</p>
      </div>:
        info.data.providers?.length?<div className="stack">
          {info.data.updatedAt&&<p className="muted">Last heartbeat {date(info.data.updatedAt,true)}</p>}
          <ul>{info.data.providers.map(item=><li key={item.agent}>{codingProviders[item.agent]} · <code>{item.model==="cli-default"?"Local CLI default":item.model}</code>{item.experimental&&" · Experimental"}</li>)}</ul>
        </div>:
          <p>The runner is active, but no local CLI or provider configuration is ready.</p>}
    </section>}
    {(!!plans.length||workflows.error)&&<section className="flat-section">
      <div className="flat-section-head"><h2>Coding workflows</h2></div>
      <ErrorLine error={workflows.error}/>
      <ul className="task-list">{plans.map(plan=><li key={plan.id}><button className="task-row" onClick={()=>openWorkflow(plan.id)}>
        <strong>{plan.goal}</strong><Badge state={plan.state}/><span className="row-action-label">View</span>
      </button></li>)}</ul>
    </section>}
    <section className="flat-section"><div className="flat-section-head"><div><h2>{coding?"Run history":"Execution history"}</h2></div></div>
    <ErrorLine error={q.error}/>
    {list.length?<ul className="task-list">{list.map(r=><li key={r.id}><button className="task-row" onClick={()=>open(r.id)}>
      <span className="tile source-tile">{coding?<Code2 size={17}/>:<Sparkles size={17}/>}</span><span className="task-name"><strong>{r.payload.subject||r.payload.title||r.payload.repository||tools[r.tool]}</strong><small>{tools[r.tool]} · {date(r.created_at,true)}{r.provider==="demo"?" · Demo":""}</small></span><Badge state={runState(r)}/><span className="row-action-label">View</span></button></li>)}</ul>:<Empty title={q.isPending?"Loading runs…":"No runs yet"} text="Prepare an action from a task or start from this view."/>}</section>
  </>;
}
const settingsSections=[
  {id:"models-privacy",label:"General",description:"Manage your local workspace, work hours, and approval settings."},
  {id:"connections",label:"Sources",description:"See what Continuum can read, when it last synced, and which permissions each source has."},
  {id:"folders",label:"Local files",description:"Choose which folders Continuum can index and review its searchable files."},
  {id:"models",label:"AI and models",description:"Configure local reasoning, optional hosted help, and the default coding provider."},
  {id:"monitoring",label:"Assistance",description:"Choose what Continuum notices or prepares while you work."},
  {id:"setup",label:"Get started",description:"Give Continuum useful context and try your first request."},
  {id:"advanced",label:"Advanced",description:"Manage monitoring schedules and inspect the system health and audit log."},
] as const;
type SettingsSection=typeof settingsSections[number]["id"];

function settingsSectionFromURL():SettingsSection {
  if(typeof window==="undefined")return "models-privacy";
  const query=new URLSearchParams(window.location.search);
  const id=window.location.hash.slice(1);
  if(query.has("connectAgent")||id==="data-memory"||!id&&query.get("view")==="connections")return "connections";
  if(id==="account")return "models-privacy";
  return settingsSections.find(section=>section.id===id)?.id??"models-privacy";
}

function SettingsSections({accountId,demonstration,demo,logout,notify,appearance,updateAppearance}:{
  accountId:string;demonstration:boolean;demo:()=>void;logout:()=>void;notify:Notify;
  appearance:"system"|"dark"|"light";updateAppearance:(value:"system"|"dark"|"light")=>void;
}){
  const [section,setSection]=useState(settingsSectionFromURL);
  const current=settingsSections.find(item=>item.id===section)!;
  useEffect(()=>{
    const sync=()=>setSection(settingsSectionFromURL());
    window.addEventListener("hashchange",sync);
    window.addEventListener("popstate",sync);
    return ()=>{window.removeEventListener("hashchange",sync);window.removeEventListener("popstate",sync);};
  },[]);
  return <div className="settings-layout">
    <nav className="settings-nav" aria-label="Settings sections">
      <p className="eyebrow">Settings</p>
      {settingsSections.map(item=><a key={item.id} aria-current={section===item.id?"location":undefined} href={"#"+item.id}>{item.label}</a>)}
    </nav>
    <div className="stack settings-sections">
      <header className="settings-intro">{demonstration&&<span className="pill demo-pill"><span/> Demo workspace</span>}<h1>{current.label}</h1><p>{current.description}</p></header>
      {section==="monitoring"&&<ProactiveSettings/>}
      {section==="connections"&&<ConnectionsAndData demo={demo} notify={notify}/>}
      {section==="folders"&&<Connections key="folders" demo={demo} notify={notify} filesOnly/>}
      {section==="models"&&<SettingsView logout={logout} notify={notify} models/>}
      {section==="models-privacy"&&<>
        <section className="settings-section stack" aria-labelledby="appearance-heading">
          <h2 id="appearance-heading">Appearance</h2>
          <Choices label="Theme" value={appearance} onChange={value=>updateAppearance(value as typeof appearance)}
            options={[["system","Follow device"],["dark","Dark"],["light","Light"]]}/>
        </section>
        <SettingsView logout={logout} notify={notify}/><ComputerUseGate notify={notify}/><SystemHealth/>
      </>}
      {section==="setup"&&<SetupChecklist/>}
      {section==="advanced"&&<div className="stack">
        <AdvancedMonitoring/>
        <SettingsDiagnostics accountId={accountId}/>
        <section className="settings-section stack">
          <h2>Agent memory audit</h2>
          <p className="muted"><a href="#connections">Manage coding agent MCP access</a></p>
          <RetrievalLog/>
        </section>
      </div>}
    </div>
  </div>;
}

function SetupChecklist(){
  const sources=useQuery({queryKey:["connections"],queryFn:()=>api<Connection[]>("connections")});
  const connected=sources.data?.filter(item=>item.status==="connected"&&item.provider!=="demo");
  return <section className="setup-checklist stack" aria-label="Workspace setup">
    <ErrorLine error={sources.error}/>
    <div className="setup-step"><div><h2>Connect a source</h2><p>{sources.isPending?"Checking sources…":connected?.length?`${connected.length} connected`:"Add an account or import past conversations."}</p></div><a href="#connections">Sources →</a></div>
    <div className="setup-step"><div><h2>Choose local folders</h2><p>Choose files that can provide context for your work.</p></div><a href="#folders">Local files →</a></div>
    <div className="setup-step"><div><h2>Decide what Continuum can do</h2><p>Choose how it monitors sources and prepares work.</p></div><a href="#monitoring">Assistance →</a></div>
    <div className="setup-step"><div><h2>Ask about your work</h2><p>Recall a decision or prepare a task from Home.</p></div><a href="/">Home →</a></div>
  </section>;
}

function ConnectionsAndData({demo,notify}:{demo:()=>void;notify:Notify}){
  const [agentsOpen,setAgentsOpen]=useState(()=>typeof window!=="undefined"&&new URLSearchParams(window.location.search).has("connectAgent"));
  return <div className="stack" id="connections">
    <Connections demo={demo} notify={notify}/>
    <section className="settings-section stack" aria-label="Coding agent memory">
      <div className="settings-row">
        <div><h2>Coding agent memory (MCP)</h2><p className="muted">Give your local Codex or Claude Code sessions persistent MCP access to project context and handoffs.</p></div>
        <Button variant="outline" aria-expanded={agentsOpen} onClick={()=>setAgentsOpen(value=>!value)}>
          {agentsOpen?"Close":"Manage coding agents"}
        </Button>
      </div>
      {agentsOpen&&<AgentConnections/>}
    </section>
    <ImportSettings notify={notify}/>
  </div>;
}

const connectionProviders=["gmail","calendar","github","files","demo"] as const;

function Connections({demo,notify,filesOnly=false}:{demo:()=>void;notify:Notify;filesOnly?:boolean}){
  const q=useQuery({queryKey:["connections"],queryFn:()=>api<Connection[]>("connections"),refetchInterval:5000});
  const client=useQueryClient();
  const monitoring=useMonitoringSettings();
  const [selected,setSelected]=useState<string>(()=>filesOnly?"files":"");
  const [editing,setEditing]=useState<Connection>(),[disconnect,setDisconnect]=useState<Connection>(),[busy,setBusy]=useState(false);
  const [folders,setFolders]=useState(false);
  const audit=useQuery({queryKey:["audit"],queryFn:()=>api<{id:number;event:string;created_at:string}[]>("audit"),enabled:!filesOnly});
  const recentRuns=useQuery({queryKey:["runs"],queryFn:()=>api<Run[]>("runs"),enabled:!filesOnly});
  const activity=useQuery({queryKey:["diagnostics","sync"],queryFn:()=>api<{jobs:{provider?:string;active:boolean;kind:string}[]}>("diagnostics"),enabled:!!selected&&selected!=="files"&&selected!=="demo",refetchInterval:4000});
  async function connect(provider:string,write=false){
    setBusy(true);
    try{const result=await api<{url:string}>("connections/"+provider+"/start","POST",{write});window.location.assign(result.url);}
    catch(e){notify(errorText(e));setBusy(false);}
  }
  async function refresh(id:string, cancel=false){
    try{await api("connections/"+id+(cancel?"/cancel-sync":"/sync"),"POST",{});await invalidateConnections(client, !cancel);notify(cancel?"Sync cancelled. The next poll is in 20 minutes.":"Synchronization scheduled");}
    catch(e){notify(errorText(e));}
  }
  async function controlFiles(action:"pause"|"connect"|"reindex"){
    setBusy(true);
    try{
      const filesConn=q.data?.find(row=>row.provider==="files");
      if(action==="reindex"&&filesConn?.config.hostSync){
        const state=await api<{folders:string[];cursor:Record<string,string>}>("connections/files/host-state");
        if(state.folders.length){
          const scan=await macLauncher<{folders:string[];files:unknown[];keepPaths:string[]}>("scan-folders",{folders:state.folders,cursor:state.cursor},60000);
          await api("connections/files/host-sync","POST",{folders:scan.folders,prune:true,keepPaths:scan.keepPaths,files:scan.files});
          await invalidateConnections(client, true);
          notify("Mac folders synced");
          return;
        }
      }
      await api("connections/files/"+action,"POST");
      await invalidateConnections(client, action==="reindex");
      notify(action==="pause"?"File indexing paused":action==="connect"?"File indexing resumed":"File reindex scheduled");
    }catch(e){notify(errorText(e));}finally{setBusy(false);}
  }
  async function remove(deleteData:boolean){
    if(!disconnect)return;
    setBusy(true);
    try{
      const res=await api<{revoked:boolean}>("connections/"+disconnect.id,"DELETE",{deleteData});
      const google=["gmail","calendar"].includes(disconnect.provider);
      setDisconnect(undefined);setSelected("");await invalidateConnections(client, deleteData);notify(disconnect.provider==="github"?"Disconnected from Continuum. Revoke the provider grant in GitHub’s Authorized GitHub Apps.":google&&!res.revoked?"Disconnected locally. Provider grant revocation was not confirmed.":"Provider disconnected");
    }catch(e){notify(errorText(e));}finally{setBusy(false);}
  }
  function permission(provider:MonitoringProvider,label:string){
    const config=monitoring.config;
    if(!config)return null;
    return <label className="check"><input type="checkbox" checked={config.sources.includes(provider)} disabled={monitoring.busy} onChange={event=>{
      const sources=event.target.checked?[...config.sources,provider]:config.sources.filter(source=>source!==provider);
      void monitoring.update({...config,sources,enabled:config.enabled&&sources.length>0});
    }}/>{label}</label>;
  }
  const events=[
    ...(q.data??[]).flatMap(item=>item.provider!=="demo"&&item.last_sync?[{id:"sync-"+item.id,at:item.last_sync,text:(providerNames[item.provider]??pretty(item.provider))+" synced"}]:[]),
    ...(recentRuns.data??[]).flatMap(run=>run.provider&&run.provider!=="demo"?[{id:"run-"+run.id,at:run.completed_at??run.created_at,text:(tools[run.tool]??pretty(run.tool))+" · "+pretty(runState(run))}]:[]),
    ...(audit.data??[]).filter(row=>/sync|connection|folder|indexed/i.test(row.event)).map(row=>({id:"audit-"+row.id,at:row.created_at,text:row.event})),
  ].sort((a,b)=>b.at.localeCompare(a.at)).slice(0,8);
  const fileConnection=q.data?.find(row=>row.provider==="files");
  return <section className="settings-section stack" aria-label={filesOnly?"Local file connections":"Source connections"}>
    <ErrorLine error={q.error||monitoring.error}/>
    {q.isPending&&<p role="status">Loading connections…</p>}
    <div className={filesOnly?"":"source-settings-grid"}>
    <ul className="settings-list">
      {(filesOnly?["files"] as const:connectionProviders).map(provider=>{
        const c=q.data?.find(row=>row.provider===provider);
        const active=c?.status==="connected";
        const paused=provider==="files"&&c?.status==="paused";
        const chosen=c?.config.selected?.filter(Boolean)??[];
        const summary=provider==="files"?(chosen.length?chosen.map(folder=>folder==="."?"This folder":folder).join(", "):"Choose the folders Continuum can use")
          :provider==="github"?(active&&chosen.length?chosen.join(", "):c?.account||"Repositories, issues, and pull requests")
          :c?.account||({gmail:"Messages and conversation threads",calendar:"Events and availability",demo:"Sample sources and simulated actions"} as const)[provider];
        const name=provider==="demo"?"Sample data":filesOnly?"Indexed folders":providerNames[provider];
        const shown=selected===provider;
        const syncState=c?.sync_state;
        const syncing=syncState?["syncing","queued","retrying"].includes(syncState):
          activity.data?.jobs.some(job=>job.kind==="sync"&&job.active&&job.provider===provider);
        const google=provider==="gmail"||provider==="calendar";
        const canWrite=c?.scopes.includes(provider==="gmail"?"gmail.compose":"calendar.events");
        const proactiveAllowed=active&&provider!=="demo"&&monitoring.config?.sources.includes(provider);
        const status=paused?"File updates paused":c&&!active?"Disconnected":c?.error?"Needs attention":
          active&&provider==="github"&&chosen.length===0?"Connected · Choose repositories to get started":
          active?(proactiveAllowed?"Connected · Assistance enabled":"Connected"): "";
        return <li key={provider}>
          <div className="settings-row">
            <div className="connection-title"><span className="tile source-tile"><SourceIcon provider={provider} size={18}/></span>
              <div><h3>{name}</h3><p>{summary}</p>{status&&<small>{status}</small>}</div>
            </div>
            {!active&&provider==="files"&&!c&&!shown&&<Button onClick={()=>setFolders(true)}>Choose folders</Button>}
            {!active&&provider!=="files"&&!c&&<Button variant="outline" disabled={busy} aria-label={provider==="demo"?"Load demo workspace":"Connect "+name} onClick={()=>provider==="demo"?demo():connect(provider,google)}>{provider==="demo"?"Load demo workspace":"Connect"}</Button>}
            {(active||c)&&<div className="inline">
              {active&&provider==="github"&&chosen.length===0&&!shown&&<Button onClick={()=>setEditing(c)}>Choose repositories</Button>}
              <Button variant="outline" aria-label={shown?"Close "+name+" details":undefined} aria-expanded={shown} aria-controls={shown?"connection-"+provider:undefined}
                onClick={()=>setSelected(shown?"":provider)}>{shown?"Close":"Manage "+name}</Button>
            </div>}
          </div>
          {shown&&(c||provider==="files")&&<div id={"connection-"+provider} className="connection-detail stack" role="region" aria-label={name+" details"}>
            {active&&provider!=="demo"&&<p>{c.last_sync?"Last synced "+date(c.last_sync,true):"Waiting for the first update"}</p>}
            {syncState&&<p className="muted">{({syncing:"Updating",queued:"Update pending",retrying:"Trying again",scheduled:"Next update"})[syncState]}{c?.sync_at?" · "+date(c.sync_at,true):""}</p>}
            {active&&c.initial_indexing&&<p className="muted">Getting your sources ready</p>}
            {c?.needs_reconnect?<p role="alert" className="form-error">Reconnect {name} to resume updates.</p>:c?.error&&<p role="alert" className="form-error">{c.error}</p>}
            {active&&c.sync_warning&&<p className="muted">{c.sync_warning}</p>}
            {active&&provider==="gmail"&&<p className="muted">{canWrite?"Can read emails and save drafts":"Can read emails"}</p>}
            {active&&provider==="calendar"&&<p className="muted">{canWrite?"Can read and create events":"Can read events"}</p>}
            {active&&provider==="github"&&chosen.length===0&&<p className="muted">Choose at least one repository below to see its issues and pull requests.</p>}
            {provider!=="demo"&&c&&(active||monitoring.config?.sources.includes(provider))&&permission(provider,"Allow proactive assistance for "+name)}
            <div className="inline">
              {!active&&provider!=="files"&&<Button disabled={busy} onClick={()=>provider==="demo"?demo():connect(provider,google)}>{provider==="demo"?"Load demo workspace":"Connect"}</Button>}
              {provider==="files"&&<Button onClick={()=>setFolders(true)}>{c?"Change folders":"Choose folders"}</Button>}
              {provider==="files"&&c&&!filesOnly&&(paused?<Button variant="outline" disabled={busy} onClick={()=>void controlFiles("connect")}>Resume file updates</Button>:
                <><Button variant="outline" disabled={busy} onClick={()=>void controlFiles("pause")}>Pause file updates</Button>
                  <Button variant="outline" disabled={busy} onClick={()=>void controlFiles("reindex")}>Check for file changes</Button></>)}
              {active&&provider==="github"&&<Button variant={chosen.length===0?undefined:"outline"} onClick={()=>setEditing(c)}>{chosen.length?"Change repositories":"Choose repositories"}</Button>}
              {active&&google&&<Button variant="outline" onClick={()=>setEditing(c)}>Manage sources</Button>}
              {active&&provider!=="demo"&&provider!=="files"&&<Button variant="outline" onClick={()=>refresh(c.id,syncing)}>{syncing?"Cancel sync":"Sync now"}</Button>}
              {active&&google&&!canWrite&&<Button variant="outline" disabled={busy} onClick={()=>connect(provider,true)}>{provider==="gmail"?"Allow Gmail drafts":"Allow new events"}</Button>}
              {active&&(provider==="calendar"||c.needs_reconnect||["gmail","github"].includes(provider)&&c.error)&&<Button variant="outline" disabled={busy} onClick={()=>connect(provider,google&&canWrite)}>Reconnect {name}</Button>}
              {c&&<Button variant="ghost" onClick={()=>setDisconnect(c)}>{provider==="files"?"Revoke access":active?"Disconnect":"Manage data"}</Button>}
            </div>
          </div>}
        </li>;
      })}
      {!filesOnly&&<li className="settings-row"><div><h3>Confirmed commitments</h3><p className="muted">Tasks you’ve confirmed in Continuum.</p></div>{permission("tasks","Allow proactive assistance for confirmed commitments")}</li>}
    </ul>
    {!filesOnly&&<aside className="settings-inspector" aria-label="Source activity">
      <h2>Activity log</h2>
      <ErrorLine error={audit.error||recentRuns.error}/>
      {!audit.isPending&&!recentRuns.isPending&&events.length===0&&<p className="muted">No recent source activity.</p>}
      <ul className="source-activity">{events.map(event=><li key={event.id}>
        <small><time dateTime={event.at}>{date(event.at,true)}</time></small>
        <strong>{event.text}</strong>
      </li>)}</ul>
    </aside>}
    </div>
    {filesOnly&&fileConnection&&<FileIndexing connection={fileConnection} onControl={controlFiles} revoke={()=>setDisconnect(fileConnection)}/>}
    {monitoring.saved&&<p role="status">Source permission updated.</p>}
    {folders&&<LocalFolders connection={q.data?.find(row=>row.provider==="files")} notify={notify} close={()=>setFolders(false)}/>}
    {editing&&<ConnectionEditor connection={editing} notify={notify} close={()=>setEditing(undefined)}/>}
    {disconnect&&<Modal title={disconnect.provider==="files"?"Revoke local folder access":"Disconnect "+providerNames[disconnect.provider]} close={()=>setDisconnect(undefined)}><div className="stack"><p>{disconnect.provider==="files"?"This removes these files from search and clears memories created from them. The original files stay where they are.":"Choose whether to keep your imported data or remove it along with the memories and activity it created."}</p>{disconnect.provider==="github"&&<a href="https://docs.github.com/en/apps/using-github-apps/reviewing-and-revoking-authorization-of-github-apps" target="_blank" rel="noreferrer">GitHub revocation guide</a>}<div className="inline">{disconnect.provider!=="files"&&<Button variant="outline" disabled={busy} onClick={()=>remove(false)}>Keep imported data</Button>}<Button variant="danger" disabled={busy} onClick={()=>remove(true)}>Remove imported data</Button></div></div></Modal>}
  </section>;
}

function LocalFolders({connection,notify,close}:{connection?:Connection;notify:Notify;close:()=>void}){
  const client=useQueryClient();
  const available=useQuery({queryKey:["file-folders"],queryFn:()=>api<{folders:string[];writes:boolean}>("connections/files/folders")});
  const hostState=useQuery({queryKey:["file-host-state"],queryFn:()=>api<{hostSync:boolean;folders:string[];cursor:Record<string,string>}>("connections/files/host-state")});
  const initial=connection?.config.selected??[];
  const [picked,setPicked]=useState(initial);
  const [edit,setEdit]=useState(Object.keys(connection?.config.writeFolders??{}).length>0);
  const [indexing,setIndexing]=useState(false);
  const [busy,setBusy]=useState(false),[error,setError]=useState("");
  const mountReady=!available.error&&(available.data?.folders?.length??0)>0;
  const folders=[...new Set([...(available.data?.folders??[]),...(mountReady?picked:[])])];
  const hostFolders=hostState.data?.folders??(connection?.config.hostSync?initial:[]);
  function toggle(folder:string, on:boolean){
    setPicked(current=>{
      if(folder===".") return on?["."]:current.filter(item=>item!==".");
      const next=on?[...current.filter(item=>item!=="."),folder]:current.filter(item=>item!==folder);
      return next;
    });
  }
  async function syncHostFolders(nextFolders:string[], keepExisting=false){
    setBusy(true);setError("");
    try{
      if(nextFolders.length===0&&connection){
        await api("connections/"+connection.id,"DELETE",{deleteData:true});
        await invalidateConnections(client, true);
        notify("Mac folder access removed");
        close();
        return;
      }
      if(keepExisting){
        await api("connections/files/host-sync","POST",{folders:nextFolders,keepExisting:true,files:[]});
      } else {
        const scan=await macLauncher<{folders:string[];files:unknown[];keepPaths:string[]}>("scan-folders",{folders:nextFolders,cursor:hostState.data?.cursor??{}},60000);
        const batchSize=25;
        for(let i=0;i<scan.files.length||i===0;i+=batchSize){
          const chunk=scan.files.slice(i,i+batchSize);
          const last=i+batchSize>=scan.files.length;
          await api("connections/files/host-sync","POST",{folders:scan.folders,prune:last,keepPaths:last?scan.keepPaths:undefined,files:chunk});
          if(last)break;
        }
      }
      await invalidateConnections(client, true);
      notify(keepExisting?"Folder removed":"Mac folder synced and indexed");
    }catch(e){setError(errorText(e));}finally{setBusy(false);}
  }
  async function pickMacFolder(){
    setBusy(true);setError("");
    try{
      const chosen=await macLauncher<{cancelled?:boolean;path?:string}>("pick-folder",{},120000);
      if(chosen.cancelled||!chosen.path){setBusy(false);return;}
      const next=[...new Set([...hostFolders,chosen.path])];
      await syncHostFolders(next,false);
    }catch(e){setError(errorText(e));setBusy(false);}
  }
  async function save(e:FormEvent<HTMLFormElement>){
    e.preventDefault();
    if(!picked.length){setError("Choose at least one folder.");return;}
    setBusy(true);setError("");
    try{
      await api("connections/files/connect","POST",{selected:picked});
      if(available.data?.writes) await api("connections/files/permissions","PUT",{folders:edit?Object.fromEntries(picked.map(folder=>[folder,true])): {}});
      await invalidateConnections(client, true);
      notify(edit?"Folders saved, including edits":"Folders saved");
      close();
    }catch(e){setError(errorText(e));}finally{setBusy(false);}
  }
  return <Modal title="Local folders" close={close}><form onSubmit={save} className="stack">
    <ErrorLine error={error}/>
    {!mountReady&&<div className="stack">
      <div className="inline">
        <Button type="button" disabled={busy} onClick={()=>void pickMacFolder()}>{busy?"Syncing folder…":"Choose folder on Mac…"}</Button>
        {!!hostFolders.length&&<Button type="button" variant="outline" disabled={busy} onClick={()=>void syncHostFolders(hostFolders,false)}>Sync now</Button>}
      </div>
      {!!hostFolders.length&&<ul className="history">{hostFolders.map(folder=><li key={folder}>
        <code>{folder}</code>
        <Button type="button" variant="ghost" disabled={busy} onClick={()=>void syncHostFolders(hostFolders.filter(item=>item!==folder),true)}>Remove</Button>
      </li>)}</ul>}
    </div>}
    {available.error&&!folders.length&&<div className="stack">
      <p className="muted">Folder access is not available for this account yet. Use Choose folder on Mac above, or follow the <a href="https://github.com/rokohli/continuum#index-local-folders" target="_blank" rel="noreferrer">folder setup guide</a> for container mounts, then reopen this window.</p>
    </div>}
    {available.isPending?<p>Looking for folders…</p>:folders.length?<div className="stack">{folders.map(folder=>
      <label className="check" key={folder}><input type="checkbox" checked={picked.includes(folder)} onChange={event=>toggle(folder,event.target.checked)}/>{folder==="."?"This folder":folder}</label>)}</div>
      :!available.error&&<p>No folders are available yet.</p>}
    {available.data?.writes&&<label className="check"><input type="checkbox" checked={edit} onChange={event=>setEdit(event.target.checked)}/>Allow Continuum to edit these folders</label>}
    <p>Continuum can search the folders you choose. Removing a folder also removes it from search.</p>
    {mountReady&&<Button type="submit" disabled={busy||available.isPending||!!available.error}>Save folders</Button>}
    {connection&&<Button type="button" variant="ghost" aria-expanded={indexing} onClick={()=>setIndexing(value=>!value)}>{indexing?"Hide searchable files":"Searchable files"}</Button>}
    {connection&&indexing&&<FileIndexing connection={connection}/>}
  </form></Modal>;
}
function FileIndexing({connection,onControl,revoke}:{connection:Connection;onControl?:(action:"pause"|"connect"|"reindex")=>Promise<void>;revoke?:()=>void}){
  const [offset,setOffset]=useState(0),[busy,setBusy]=useState(false),[error,setError]=useState("");
  const client=useQueryClient();
  const paused=connection.status==="paused";
  const files=useQuery({queryKey:["indexed-files",offset],queryFn:()=>api<{path:string;modified_at:string;source:string}[]>("connections/files/indexed?offset="+offset),refetchInterval:5000});
  async function control(action:"pause"|"connect"|"reindex"){
    setBusy(true);setError("");
    try{
      if(onControl)await onControl(action);
      else{await api("connections/files/"+action,"POST");await invalidateConnections(client, action==="reindex");}
    }catch(e){setError(errorText(e));}finally{setBusy(false);}
  }
  const flag=paused?"Paused":connection.sync_state==="syncing"?"Indexing":"Configured";
  const folders=connection.config.selected??[];
  const latestChange=files.data?.reduce((latest,file)=>file.modified_at>latest?file.modified_at:latest,"");
  return <section className="source-settings-grid" aria-label="Searchable files">
    <div className="stack">
      <ErrorLine error={error||files.error}/>
      {!!folders.length&&<section className="stack"><h3>Configured folders</h3><ul className="retrieval-entries">{folders.map(folder=><li key={folder}>
        <div className="activity-row-main"><span>{folder==="."?"All mounted folders":folder}</span><small>{flag}</small></div>
      </li>)}</ul></section>}
      <h3>Indexed files</h3>
      {files.isPending?<p>Loading files…</p>:files.data?.length?<ul className="history">{files.data.map(file=><li key={file.path}>
        <span><a href={"/?view=memory&source="+file.source}><b>{file.path}</b></a></span>
        <small>{date(file.modified_at,true)}</small>
      </li>)}</ul>:<p>No searchable files yet.</p>}
      <div className="inline">{offset>0&&<Button type="button" variant="outline" onClick={()=>setOffset(offset-100)}>Previous files</Button>}{files.data?.length===100&&<Button type="button" variant="outline" onClick={()=>setOffset(offset+100)}>Next files</Button>}</div>
    </div>
    <aside className="settings-inspector stack" aria-label="File indexing summary">
      <h3>Index summary</h3>
      <dl className="model-usage">
        <div><dt>Indexed files on this page</dt><dd>{files.data?.length??"—"}</dd></div>
        <div><dt>Last sync</dt><dd>{connection.last_sync?date(connection.last_sync,true):"No sync recorded"}</dd></div>
        {latestChange&&<div><dt>Latest change on this page</dt><dd>{date(latestChange,true)}</dd></div>}
        <div><dt>Folder edits</dt><dd>{Object.values(connection.config.writeFolders??{}).some(Boolean)?"Allowed in selected folders":"Read only"}</dd></div>
      </dl>
      {revoke&&<a href="/?view=settings&connectAgent=1#connections">Manage coding agent access</a>}
      <div className="inline">
        {paused?<Button type="button" disabled={busy} onClick={()=>control("connect")}>Resume file updates</Button>:
          <Button type="button" variant="outline" disabled={busy} onClick={()=>control("pause")}>Pause file updates</Button>}
        {!paused&&<Button type="button" variant="outline" disabled={busy} onClick={()=>control("reindex")}>Check for file changes</Button>}
        {revoke&&<Button type="button" variant="ghost" onClick={revoke}>Revoke access</Button>}
      </div>
    </aside>
  </section>;
}

function ConnectionEditor({connection:c,notify,close}:{connection:Connection;notify:Notify;close:()=>void}){
  const [selected,setSelected]=useState(c.config.selected??[]),[error,setError]=useState(""),[busy,setBusy]=useState(false);
  const q=useQuery({queryKey:["connection-options",c.id],queryFn:()=>api<{id:string;name:string}[]>("connections/"+c.id+"/options"),enabled:c.provider!=="gmail"});
  const client=useQueryClient();
  async function submit(e:FormEvent<HTMLFormElement>){
    e.preventDefault();const form=new FormData(e.currentTarget);setBusy(true);
    try{await api("connections/"+c.id,"PATCH",{selected,exclude:String(form.get("exclude")).split("\n").map(s=>s.trim()).filter(Boolean),historyDays:Number(form.get("days"))});
      await invalidateConnections(client, true);notify("Source settings saved");close();}catch(e){setError(errorText(e));}finally{setBusy(false);}
  }
  const github=c.provider==="github";
  return <Modal title={github?"Repositories":c.provider==="gmail"?"Gmail sources":"Calendars"} close={close}><form onSubmit={submit} className="stack">
    <ErrorLine error={q.error||error}/>
    {q.isFetching&&<p>Loading…</p>}
    {q.data&&<div className="stack">{q.data.length?q.data.map(o=><label className="check" key={o.id}><input type="checkbox" checked={selected.includes(o.id)} onChange={e=>setSelected(e.target.checked?[...selected,o.id]:selected.filter(s=>s!==o.id))}/>{o.name||o.id}</label>):<p className="muted">{github?"No repositories are available for this GitHub account.":"No calendars are available."}</p>}</div>}
    <Disclosure label="Sync options">
      <Field label="Initial history (days)"><Input type="number" name="days" min={1} max={365} defaultValue={c.config.historyDays??60} required/></Field>
      <Field label="Exclude phrases, one per line"><Textarea name="exclude" defaultValue={c.config.exclude?.join("\n")}/></Field>
    </Disclosure>
    <Button type="submit" disabled={busy||q.isFetching}>{github?"Save repositories":c.provider==="gmail"?"Save Gmail sources":"Save calendars"}</Button>
  </form></Modal>;
}
type DiscoveredModel = {
  name: string;
  digest?: string;
  sizeBytes?: number;
  parameterSize?: string;
  family?: string;
  quantizationLevel?: string;
  contextLength?: number;
  embeddingLength?: number;
  fitsMemoryBudget: boolean;
  recommended?: boolean;
};
type StoredEmbeddingGroup = {model:string;dimensions:number;count:number};
type ModelLifecycle = {
  ollamaReachable: boolean;
  ollamaError?: string;
  ollamaEndpoint: string;
  memoryBudgetBytes: number;
  recommendedModel: string;
  chatModels: DiscoveredModel[];
  embeddingModels: DiscoveredModel[];
  selectedModel: {configured:string;effective:string;status:string;message:string};
  embedding: {
    configured: string;
    identity: string;
    status: string;
    dimension: number;
    totalSources: number;
    indexedSources: number;
    pendingSources: number;
    mismatchedSources: number;
    percent: number;
    activeJobs: number;
    failedJobs: number;
    lastError?: string;
    storedGroups: StoredEmbeddingGroup[];
    message: string;
  };
};
type SettingsWithLifecycle = Settings & {lifecycle?:ModelLifecycle};

function lifecycleBadgeState(status:string):string {
  switch(status){
    case "ready":
    case "auto":
      return "ok";
    case "rebuilding":
      return "in_progress";
    case "partial":
    case "missing":
    case "none":
    case "off":
      return "warning";
    case "unreachable":
    case "remote_blocked":
    case "dimension_mismatch":
      return "error";
    case "cloud":
      return "observed";
    default:
      return "warning";
  }
}

function formatModelBytes(bytes?:number):string {
  if(!bytes||bytes<=0)return "";
  if(bytes>=1024*1024*1024)return (bytes/(1024*1024*1024)).toFixed(1)+" GiB";
  return Math.round(bytes/(1024*1024))+" MiB";
}

function SettingsView({logout,notify,models=false}:{logout:()=>void;notify:Notify;models?:boolean}){
  const q=useQuery({queryKey:["settings"],queryFn:()=>api<Settings>("settings")});
  const lifecycleQuery=useQuery({
    queryKey:["settings","lifecycle"],
    queryFn:()=>api<SettingsWithLifecycle>("settings?lifecycle=1"),
    enabled:models,
    refetchInterval:(query)=>{
      const emb=query.state.data?.lifecycle?.embedding;
      return emb&&(emb.status==="rebuilding"||emb.activeJobs>0)?2000:false;
    },
  });
  const client=useQueryClient();
  const usage=useQuery({queryKey:["diagnostics","model-usage"],queryFn:()=>api<{models:{requests:number;tokens:number;reservedCents:number;failures:number}}>("diagnostics"),enabled:models});
  const [error,setError]=useState(""),[busy,setBusy]=useState(false),[reindexing,setReindexing]=useState(false),[remove,setRemove]=useState(false);
  const settings=q.data;
  const lifecycle=lifecycleQuery.data?.lifecycle;
  const [customHours,setCustomHours]=useState<boolean>();
  const [modelDraft,setModelDraft]=useState<string>();
  const [embeddingDraft,setEmbeddingDraft]=useState<string>();
  const useCustomHours=customHours??!!q.data?.weekdayHours;
  const modelValue=modelDraft??settings?.model??"";
  const embeddingValue=embeddingDraft??settings?.embeddingModel??"";

  async function save(e:FormEvent<HTMLFormElement>){
    e.preventDefault();
    if(!settings)return;
    const {weekdayStart,weekdayEnd,...values}=Object.fromEntries(new FormData(e.currentTarget));
    const numbers=["retentionDays","syncMinutes","dailyCents","codingMinutes"];
    const data={...settings,...Object.fromEntries(Object.entries(values).map(([k,v])=>[k,numbers.includes(k)?Number(v):v])),
      weekdayHours:models?settings.weekdayHours:useCustomHours?{start:weekdayStart,end:weekdayEnd}:undefined,
      resetWeekdayHours:!models&&!useCustomHours};
    setBusy(true);setError("");
    try{
      await api("settings","PATCH",data);
      setModelDraft(undefined);
      setEmbeddingDraft(undefined);
      await invalidateSettings(client);
      notify("Settings saved");
    }
    catch(e){setError(errorText(e));}finally{setBusy(false);}
  }

  async function triggerReindex(){
    if(!settings||!embeddingValue.trim())return;
    setReindexing(true);setError("");
    try{
      await api("settings","PATCH",{...settings,model:modelValue,embeddingModel:embeddingValue.trim(),reindex:true});
      setModelDraft(undefined);
      setEmbeddingDraft(undefined);
      await invalidateSettings(client);
      notify("Embedding reindex queued");
    }catch(e){setError(errorText(e));}finally{setReindexing(false);}
  }

  return <div className={models?"source-settings-grid":"stack"}>
    <section className="settings-section stack">
      <h2>{models?"Inference and routing":"Privacy and work hours"}</h2>
      <p className="muted">{models?"Hosted reasoning uses per-request review. Private embeddings always run locally.":settings?.inference==="cloud"?"Hosted reasoning is available with consent.":"Workspace processing stays local."} {!models&&<a href="#models">Manage models</a>}</p>
      <ErrorLine error={q.error||error}/>
      {settings&&<form className="stack" onSubmit={save}>
        {models?<><Choices label="Inference" name="inference" defaultValue={settings.inference}
          options={[["ollama","Local Ollama"],["cloud","Hosted with consent"],["off","Off"]]}/>
        <section className="settings-form-group stack" aria-labelledby="model-configuration-title">
          <div className="inline">
            <h3 id="model-configuration-title">Model and budget</h3>
            <Button type="button" variant="outline" disabled={lifecycleQuery.isFetching} onClick={()=>void lifecycleQuery.refetch()}>
              {lifecycleQuery.isFetching?"Checking…":"Refresh models"}
            </Button>
          </div>
          <div className="form-grid">
          <Field label="Reasoning model">
            <Input name="model" value={modelValue} onChange={e=>setModelDraft(e.target.value)} list="local-chat-models"
              autoCorrect="off" autoCapitalize="none" spellCheck={false} placeholder="Auto-select an installed Ollama model"/>
          </Field>
          <Field label="Ollama embedding model">
            <Input name="embeddingModel" value={embeddingValue} onChange={e=>setEmbeddingDraft(e.target.value)} list="local-embedding-models"
              autoCorrect="off" autoCapitalize="none" spellCheck={false} placeholder="None (keyword search only)"/>
          </Field>
          <Field label="Daily cloud budget (cents)"><Input type="number" name="dailyCents" min={0} max={100000} defaultValue={settings.dailyCents}/></Field>
          <Field label="Sync interval (minutes)"><Input type="number" name="syncMinutes" min={5} max={1440} defaultValue={settings.syncMinutes}/></Field>
          </div>
          {lifecycle&&<>
            <datalist id="local-chat-models">{lifecycle.chatModels.map(m=><option key={m.name} value={m.name}/>)}</datalist>
            <datalist id="local-embedding-models">{lifecycle.embeddingModels.map(m=><option key={m.name} value={m.name}/>)}</datalist>
            {lifecycle.chatModels.length>0&&<div className="stack" aria-label="Discovered chat models">
              <span className="muted">Local chat models</span>
              <div className="inline">
                <Button type="button" variant={modelValue===""?"default":"outline"} onClick={()=>setModelDraft("")}>
                  Auto{lifecycle.recommendedModel?` (${lifecycle.recommendedModel})`:""}
                </Button>
                {lifecycle.chatModels.map(m=>{
                  const size=formatModelBytes(m.sizeBytes);
                  return <Button key={m.name} type="button" variant={modelValue===m.name?"default":"outline"} onClick={()=>setModelDraft(m.name)}>
                    {m.name}{size?" · "+size:""}{m.recommended?" · Recommended":!m.fitsMemoryBudget?" · Above RAM budget":""}
                  </Button>;
                })}
              </div>
            </div>}
            {lifecycle.embeddingModels.length>0&&<div className="stack" aria-label="Discovered embedding models">
              <span className="muted">Local embedding models</span>
              <div className="inline">
                {lifecycle.embeddingModels.map(m=>{
                  const size=formatModelBytes(m.sizeBytes);
                  return <Button key={m.name} type="button" variant={embeddingValue===m.name?"default":"outline"} onClick={()=>setEmbeddingDraft(m.name)}>
                    {m.name}{size?" · "+size:""}{m.embeddingLength?` · ${m.embeddingLength}d`:""}
                  </Button>;
                })}
                <Button type="button" variant={embeddingValue===""?"default":"outline"} onClick={()=>setEmbeddingDraft("")}>
                  Keyword only
                </Button>
              </div>
            </div>}
          </>}
        </section>
        <section className="settings-form-group stack" aria-labelledby="coding-preferences-title">
          <h3 id="coding-preferences-title">Coding runs</h3>
          <Choices label="Default provider" name="codingProvider" defaultValue={settings.codingProvider}
            options={[["auto","Automatic with approved fallback"],["codex","OpenAI Codex"],["claude","Claude Code"]]}/>
          <Field label="Autonomous run limit (minutes)"><Input type="number" name="codingMinutes" min={1} max={30} defaultValue={settings.codingMinutes}/></Field>
        </section></>:<>
          <div className="form-grid">
            <Field label="Time zone"><Input name="timezone" defaultValue={settings.timezone} required/></Field>
            <Field label="Data retention (days)"><Input type="number" name="retentionDays" min={7} max={3650} defaultValue={settings.retentionDays}/></Field>
          </div>
          <Choices label="Approval mode" name="approvalPolicy" defaultValue={settings.approvalPolicy??"ask"}
            options={[["ask","Ask before every action"],["local","Approve local changes and drafts"],["full","Full approval, including external actions"]]}/>
          <fieldset className="stack"><legend>Project work hours</legend>
            <label className="check"><input type="checkbox" checked={useCustomHours} onChange={event=>setCustomHours(event.target.checked)}/> Use custom weekday hours</label>
            {useCustomHours?<div className="form-grid"><Field label="Weekday start"><Input type="time" name="weekdayStart" defaultValue={settings.weekdayHours?.start??"09:00"} required/></Field>
            <Field label="Weekday end"><Input type="time" name="weekdayEnd" defaultValue={settings.weekdayHours?.end??"17:00"} required/></Field></div>:<p className="muted">Default weekday hours are 09:00–17:00.</p>}
          </fieldset>
          <p className="muted">Home uses these hours when finding a time for project work.</p>
        </>}
        <div><Button type="submit" disabled={busy}>Save settings</Button></div>
      </form>}
    </section>
    {models?<aside className="settings-inspector stack" aria-label="Model usage">
      <h2>Usage today <small>· UTC</small></h2>
      <ErrorLine error={usage.error}/>
      {usage.isPending&&<p role="status">Loading usage…</p>}
      {usage.data?.models&&settings&&<div className="stack">
        <label htmlFor="cloud-budget">Daily cloud budget · {usage.data.models.reservedCents}¢ / {settings.dailyCents}¢</label>
        <progress id="cloud-budget" max={Math.max(1,settings.dailyCents)} value={Math.min(usage.data.models.reservedCents,settings.dailyCents)}/>
      </div>}
      {usage.data?.models&&<dl className="model-usage">
        <div><dt>Requests</dt><dd>{usage.data.models.requests}</dd></div>
        <div><dt>Tokens</dt><dd>{usage.data.models.tokens.toLocaleString()}</dd></div>
        <div><dt>Reserved cloud budget</dt><dd>{(usage.data.models.reservedCents/100).toLocaleString("en-US",{style:"currency",currency:"USD"})}</dd></div>
        <div><dt>Failed requests</dt><dd>{usage.data.models.failures}</dd></div>
      </dl>}
      <section className="settings-form-group stack" aria-labelledby="local-lifecycle-title">
        <div className="inline">
          <h2 id="local-lifecycle-title">Local models &amp; embeddings</h2>
          {lifecycle&&<Badge state={lifecycle.ollamaReachable?"ok":"error"}/>}
        </div>
        <ErrorLine error={lifecycleQuery.error}/>
        {lifecycleQuery.isPending&&<p role="status">Checking local Ollama…</p>}
        {lifecycle&&<>
          <dl className="model-usage">
            <div><dt>Ollama endpoint</dt><dd><code>{lifecycle.ollamaEndpoint}</code></dd></div>
            {lifecycle.memoryBudgetBytes>0&&<div><dt>Soft RAM budget</dt><dd>{formatModelBytes(lifecycle.memoryBudgetBytes)}</dd></div>}
            <div><dt>Reasoning model</dt><dd>{lifecycle.selectedModel.effective||lifecycle.selectedModel.configured||"—"} <Badge state={lifecycleBadgeState(lifecycle.selectedModel.status)}/></dd></div>
            <div><dt>Embedding status</dt><dd><Badge state={lifecycleBadgeState(lifecycle.embedding.status)}/></dd></div>
            <div><dt>Embedding identity</dt><dd><code>{lifecycle.embedding.identity||"None"}</code></dd></div>
            <div><dt>Vector dimension</dt><dd>{lifecycle.embedding.dimension>0?`${lifecycle.embedding.dimension} dims`:"—"}</dd></div>
            <div><dt>Indexed sources</dt><dd>{lifecycle.embedding.indexedSources} / {lifecycle.embedding.totalSources}</dd></div>
          </dl>
          <p className="muted" role="status" aria-live="polite">{lifecycle.selectedModel.message} {lifecycle.embedding.message}</p>
          {lifecycle.embedding.lastError&&<p className="form-error" role="alert">Last embed error: {lifecycle.embedding.lastError}</p>}
          {lifecycle.embedding.configured&&lifecycle.embedding.totalSources>0&&<div className="stack">
            <label htmlFor="embedding-reindex-progress">Embedding index · {lifecycle.embedding.indexedSources} / {lifecycle.embedding.totalSources} ({lifecycle.embedding.percent}%)</label>
            <progress id="embedding-reindex-progress" max={Math.max(1,lifecycle.embedding.totalSources)} value={Math.min(lifecycle.embedding.indexedSources,lifecycle.embedding.totalSources)}/>
          </div>}
          {embeddingValue.trim()&&<div>
            <Button type="button" variant="outline" disabled={reindexing||busy} onClick={()=>void triggerReindex()}>
              {reindexing?"Queueing reindex…":"Rebuild embeddings"}
            </Button>
          </div>}
          {lifecycle.embedding.storedGroups.length>0&&<div className="stack">
            <h3>Stored vector indexes</h3>
            <ul className="history" aria-label="Stored vector indexes">
              {lifecycle.embedding.storedGroups.map(g=><li key={g.model+":"+g.dimensions}>
                <span><code>{g.model}</code></span>
                <small>{g.dimensions}d · {g.count} sources</small>
              </li>)}
            </ul>
          </div>}
        </>}
      </section>
    </aside>:<section className="settings-section stack" id="account"><h2>Account</h2>
      <div className="inline"><Button variant="outline" onClick={logout}>Sign out</Button><Button variant="danger" onClick={()=>setRemove(true)}>Delete account</Button></div>
    </section>}
    {remove&&<Modal title="Delete local account" close={()=>setRemove(false)}><form className="stack" onSubmit={async e=>{e.preventDefault();const confirmation=new FormData(e.currentTarget).get("confirmation");setBusy(true);try{await api("me","DELETE",{confirmation});client.clear();window.location.assign("/");}catch(e){notify(errorText(e));setBusy(false);}}}><p>This permanently deletes this account and its database records.</p><Field label="Type DELETE to confirm"><Input name="confirmation" required/></Field><Button variant="danger" type="submit" disabled={busy}>Delete account and data</Button></form></Modal>}
  </div>;
}

type SubsystemHealth = {id:string;name:string;status:"ok"|"warning"|"error"|string;summary:string;detail?:string};
type DiagnosticsPayload = {
  status?: "ok"|"warning"|"error"|string;
  revision?: string;
  schema?: string;
  subsystems?: SubsystemHealth[];
  models: {requests:number;tokens:number;reservedCents:number;failures:number;averageLatencyMs:number};
  jobs: {kind:string;attempts:number;active:boolean;error:string;provider?:string;created_at:string}[];
};

function SubsystemList({items,label}:{items?:SubsystemHealth[];label:string}){
  if(!items?.length)return null;
  return <ul className="history" aria-label={label}>{items.map(sub=><li key={sub.id}>
    <span><strong>{sub.name}</strong><small className="event-data">{sub.summary}{sub.detail?" · "+sub.detail:""}</small></span>
    <Badge state={sub.status}/>
  </li>)}</ul>;
}

function ComputerUseGate({notify}:{notify:Notify}){
  const client=useQueryClient();
  const [busy,setBusy]=useState(false);
  const policy=useQuery({queryKey:["computer-use","policy"],queryFn:()=>api<{
    browserEnabled:boolean;desktopEnabled:boolean;allowWrites:boolean;allowDownloads:boolean;allowUploads:boolean;
    isolatedProfile:boolean;credentialMode:string;allowedOrigins:string[];allowedApps:string[];maxDownloadBytes:number;
    emergencyStop:boolean;stopReason?:string;policyVersion:number;pairedHosts:number;runtimeAvailable:boolean;
  }>("computer-use/policy")});
  const hosts=useQuery({queryKey:["computer-use","hosts"],queryFn:()=>api<{
    id:string;label:string;profileId:string;status:string;browserAllowed:boolean;desktopAllowed:boolean;
  }[]>("computer-use/hosts")});
  const p=policy.data;
  async function engageEmergencyStop(){
    setBusy(true);
    try{
      await api("computer-use/stop","POST",{reason:"Owner engaged emergency stop from Settings"});
      await client.invalidateQueries({queryKey:["computer-use"]});
      await client.invalidateQueries({queryKey:["audit"]});
      notify("Computer-use emergency stop engaged");
    }catch(e){notify(errorText(e));}finally{setBusy(false);}
  }
  async function clearEmergencyStop(){
    if(!p)return;
    setBusy(true);
    try{
      await api("computer-use/policy","PUT",{
        browserEnabled:p.browserEnabled,desktopEnabled:p.desktopEnabled,
        allowWrites:p.allowWrites,allowDownloads:p.allowDownloads,allowUploads:p.allowUploads,
        isolatedProfile:true,credentialMode:"owner_takeover_only",
        allowedOrigins:p.allowedOrigins,allowedApps:p.allowedApps,maxDownloadBytes:p.maxDownloadBytes,
        clearEmergencyStop:true,
      });
      await client.invalidateQueries({queryKey:["computer-use"]});
      notify("Computer-use emergency stop cleared; automation remains gated");
    }catch(e){notify(errorText(e));}finally{setBusy(false);}
  }
  async function revokeHost(id:string){
    setBusy(true);
    try{
      await api("computer-use/hosts/"+id,"DELETE");
      await client.invalidateQueries({queryKey:["computer-use"]});
      notify("Trusted host revoked");
    }catch(e){notify(errorText(e));}finally{setBusy(false);}
  }
  const activeHosts=hosts.data?.filter(h=>h.status==="paired")??[];
  return <section className="settings-section stack" aria-label="Computer-use safety gate">
    <div className="inline">
      <h2>Computer-use safety gate</h2>
      {p&&<Badge state={p.emergencyStop?"error":"ok"}/>}
    </div>
    <p className="muted">Browser and desktop automation stay disabled by default. Approval modes (Ask, Local, Full) never auto-approve computer-use actions, and untrusted page or window text cannot grant authority.</p>
    <ErrorLine error={policy.error||hosts.error}/>
    {p&&<>
      <dl className="health-grid">
        <div><dt>Automation status</dt><dd>{p.emergencyStop?"Emergency stop active":p.runtimeAvailable?"Enabled":"Gated & disabled"}</dd></div>
        <div><dt>Browser / Desktop</dt><dd>{p.browserEnabled?"Browser enabled":"Browser off"} · {p.desktopEnabled?"Desktop enabled":"Desktop off"}</dd></div>
        <div><dt>Profile &amp; credentials</dt><dd>{p.isolatedProfile?"Isolated profile":"Unisolated"} · Owner takeover only</dd></div>
        <div><dt>Paired hosts</dt><dd>{activeHosts.length}</dd></div>
      </dl>
      {p.emergencyStop&&p.stopReason&&<p className="form-error" role="alert">{p.stopReason}</p>}
      <div className="inline">
        {!p.emergencyStop
          ?<Button type="button" variant="danger" disabled={busy} onClick={()=>void engageEmergencyStop()}>Engage emergency stop</Button>
          :<Button type="button" variant="outline" disabled={busy} onClick={()=>void clearEmergencyStop()}>Clear emergency stop</Button>}
      </div>
      {activeHosts.length>0&&<ul className="history" aria-label="Paired computer-use hosts">
        {activeHosts.map(h=><li key={h.id}>
          <span><strong>{h.label}</strong> <small className="event-data"><code>{h.profileId}</code></small></span>
          <Button type="button" variant="outline" disabled={busy} onClick={()=>void revokeHost(h.id)}>Revoke host</Button>
        </li>)}
      </ul>}
    </>}
  </section>;
}

function SystemHealth(){
  const diagnostics=useQuery({queryKey:["diagnostics","health"],queryFn:()=>api<DiagnosticsPayload>("diagnostics")});
  const connections=useQuery({queryKey:["connections"],queryFn:()=>api<Connection[]>("connections")});
  const settings=useQuery({queryKey:["settings"],queryFn:()=>api<Settings>("settings")});
  const active=connections.data?.filter(item=>item.provider!=="demo"&&item.status==="connected");
  const jobs=diagnostics.data?.jobs;
  return <section className="settings-section stack" aria-label="System health">
    <div className="inline"><h2>System health</h2>{diagnostics.data?.status&&<Badge state={diagnostics.data.status}/>}</div>
    <ErrorLine error={diagnostics.error||connections.error||settings.error}/>
    <dl className="health-grid">
      <div><dt>Connected sources</dt><dd>{active?.length??"—"}</dd></div>
      <div><dt>Indexing or syncing</dt><dd>{active?.filter(item=>item.initial_indexing||item.sync_state==="syncing").length??"—"}</dd></div>
      <div><dt>Failed recent jobs</dt><dd>{jobs?.filter(job=>!job.active&&job.error).length??"—"}</dd></div>
      <div><dt>Inference</dt><dd>{settings.data?.inference==="off"?"Off":settings.data?.inference==="ollama"?"Local Ollama":settings.data?.inference==="cloud"?"Hosted available":"—"}</dd>
        {!!diagnostics.data?.models?.requests&&<small>{diagnostics.data.models.failures} failures in {diagnostics.data.models.requests} requests today</small>}</div>
    </dl>
    <SubsystemList items={diagnostics.data?.subsystems} label="Subsystem health"/>
    <a href="#advanced">Diagnostics and audit</a>
  </section>;
}

function SettingsDiagnostics({accountId}:{accountId:string}){
  const [open,setOpen]=useState(false);
  const [downloading,setDownloading]=useState(false);
  const [bundleError,setBundleError]=useState("");
  const audit=useQuery({queryKey:["audit"],queryFn:()=>api<{id:number;event:string;created_at:string}[]>("audit"),enabled:open});
  const diagnostics=useQuery({queryKey:["diagnostics"],queryFn:()=>api<DiagnosticsPayload>("diagnostics"),enabled:open,refetchInterval:5000});
  const models=diagnostics.data?.models;
  async function downloadBundle(){
    setDownloading(true);setBundleError("");
    try{
      const bundle=await api<Record<string,unknown>>("diagnostics/bundle");
      const blob=new Blob([JSON.stringify(bundle,null,2)+"\n"],{type:"application/json"});
      const url=URL.createObjectURL(blob);
      const link=document.createElement("a");
      link.href=url;
      link.download=`continuum-diagnostics-${new Date().toISOString().replace(/[:.]/g,"")}.json`;
      document.body.append(link);
      link.click();
      link.remove();
      URL.revokeObjectURL(url);
    }catch(e){setBundleError(errorText(e));}finally{setDownloading(false);}
  }
  return <section className="settings-section stack" aria-label="System records"><div>
    <Button variant="outline" aria-expanded={open} onClick={()=>setOpen(value=>!value)}>{open?"Hide diagnostics and audit log":"Diagnostics and audit log"}</Button>
    </div>{open&&<>
      <p>Local account ID <code>{accountId}</code></p>
      <div className="inline">
        <h2>Diagnostics</h2>
        {diagnostics.data?.status&&<Badge state={diagnostics.data.status}/>}
        <Button type="button" variant="outline" disabled={downloading} onClick={downloadBundle}>{downloading?"Preparing bundle…":"Download diagnostic bundle"}</Button>
      </div>
      <p className="muted">Subsystem health, inference usage today (UTC), and recent worker activity. Diagnostic bundles redact credentials and exclude source or memory content.</p>
      <ErrorLine error={diagnostics.error||bundleError}/>
      <SubsystemList items={diagnostics.data?.subsystems} label="Subsystem diagnostics"/>
      {models&&<p>{models.requests} requests · {models.tokens} tokens · {models.reservedCents}¢ reserved · {models.failures} failures · {models.averageLatencyMs} ms average</p>}
      {!!diagnostics.data?.jobs.length&&<ul className="history">{diagnostics.data.jobs.map((job,i)=><li key={job.created_at+i}>
        <span>{pretty(job.kind)}{job.provider?" · "+(providerNames[job.provider]??job.provider):""} · {job.attempts} attempts{job.error&&<small className="event-data">{job.error}</small>}</span><Badge state={job.active?"queued":"failed"}/>
      </li>)}</ul>}
      <h2>Audit log</h2><ErrorLine error={audit.error}/>
      {audit.data?.length?<ul className="history">{audit.data.map(event=><li key={event.id}><span>{event.event}</span><small>{date(event.created_at,true)}</small></li>)}</ul>:<p className="muted">No audit events yet.</p>}
    </>}
  </section>;
}
