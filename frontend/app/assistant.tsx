"use client";

import { useEffect, useRef, useState, type Dispatch, type SetStateAction, type FormEvent, type ReactNode } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { ArrowUp, ChevronRight } from "lucide-react";
import { Button, Textarea } from "../components/ui";
import { actionStatus, api, date, pretty, runState, safeLink, tools, type ActivityGroup, type AssistantThread, type Connection, type Run, type Settings, type Source, type Task, type View } from "./api";
import { BriefingGroups, type Briefing, type BriefingPlan } from "./proactive";
import { PersonalActions } from "./personal-actions";

type Workflow = {id:string; title?:string; activity_group?:ActivityGroup; goal:string; state:string; created_at:string; completed_at?:string; task?:string; automatic?:boolean; unavailable?:boolean};
type Entry = {id:string;title:string;state:string;group:ActivityGroup;kind:"workflow"|"run"|"task";task?:string;at?:string;unavailable?:boolean;subtitle?:string;phase?:string|null};
type Selection = {id:string;kind:"workflow"|"run"};
type Work = {title:string; task?:string; repository?:string; intent?:string; url?:string};
type Answer = {answer:string; status?:string; citations?:Source[]; results?:Source[]; warning?:string; connectCalendar?:boolean; connectGitHub?:boolean; work?:Work; workflow?:string;
  items?:{title:string; detail?:string; url?:string; task?:string}[];
  context?:{ambiguous?:boolean; projects?:{id:string;name?:string}[]}};
type HomeForget = {id:string; source?:string; statement:string; sourceTitle?:string};
type HomeReply = Answer & {run?:string; taskTitle?:string; forget?:HomeForget; view?:Exclude<View,"home">|"approvals"; question?:boolean; replaces?:string; turnId?:number; thread?:AssistantThread;
  cloudDisclosure?:{endpoint:string;payload:string;token:string}; continuation?:string};
type HomeRequest = {message:string;thread:string;project?:string;workflow?:string;replyTo?:number;requestId?:string;hosted:boolean;
  continuation?:string;cloudApproval?:string};
const homeDestinations:Record<NonNullable<HomeReply["view"]>,string> = {
  approvals:"Go to review inbox", agent:"Open Agents", threads:"Open Threads", prepare:"Open Prepare", coding:"Open coding sessions",
  connections:"Open Sources", loops:"Open Commitments", memory:"Open Memory", settings:"Open Settings",
};
export type Turn = {question:string; turnId?:number; text?:string; answer?:Answer; workflow?:string; workflowState?:string; run?:string; clarification?:boolean; action?:{label:string; run:()=>void}};

function useWork() {
  const workflows = useQuery({queryKey:["workflows"],queryFn:()=>api<Workflow[]>("workflows"),
    refetchInterval:query=>query.state.data?.some(item=>item.state==="running")?2000:10000});
  const runs = useQuery({queryKey:["runs"],queryFn:()=>api<Run[]>("runs"),
    refetchInterval:query=>query.state.data?.some(item=>["queued","executing"].includes(item.state))?2000:10000});
  const suggested = useQuery({queryKey:["tasks","suggested"],queryFn:()=>api<Task[]>("tasks?status=suggested"),refetchInterval:15000});
  const humanReview = useQuery({queryKey:["tasks","awaiting_review"],queryFn:()=>api<Task[]>("tasks?status=awaiting_review"),refetchInterval:15000});
  return {workflows,runs,suggested,humanReview};
}

export function ActionInbox({openTask,activity=false,historyOnly=false,data,error,prepare,select,askNoticed,reviewWorkflow}:{
  openTask:(id:string)=>void; activity?:boolean; historyOnly?:boolean; data?:Briefing; error?:unknown; prepare?:(plan:BriefingPlan)=>void;
  select:(value:Selection)=>void; askNoticed?:(question:string,projectName:string)=>void; reviewWorkflow?:(id:string)=>void;
}) {
  const [expandedRuns,setExpandedRuns]=useState(false);
  const {workflows,runs,suggested,humanReview}=useWork();
  const taskHistory=useQuery({queryKey:["tasks","activity-history"],queryFn:()=>api<Task[]>("tasks?activity=history"),
    enabled:activity,refetchInterval:15000});
  const records:Entry[]=[
    ...(workflows.data??[]).map(item=>({id:item.id,title:item.title||item.goal,state:item.state,
      group:item.activity_group??activityGroup(item.state,item.unavailable),kind:"workflow" as const,task:item.task,
      at:item.completed_at??item.created_at,unavailable:item.unavailable,subtitle:"Workflow"})),
    ...(runs.data??[]).map(item=>({id:item.id,title:item.title||item.payload.subject||item.payload.title||tools[item.tool]||item.tool,
      state:runState(item),group:item.activity_group??activityGroup(runState(item)),kind:"run" as const,
      task:item.task,at:item.completed_at??item.created_at,phase:item.phase,subtitle:tools[item.tool]??pretty(item.tool)})),
  ];
  const waiting=records.filter(item=>item.group==="approval");
  const running=records.filter(item=>item.group==="running");
  const needsAttention=records.filter(item=>item.group==="attention");
  const linkedTasks=new Set([...waiting,...running,...needsAttention].map(item=>item.task).filter(Boolean));
  const briefTasks=new Set(data?.suggestions.filter(item=>item.classification!=="informational").map(item=>item.task));
  const tasks:Entry[]=[...(suggested.data??[]),...(humanReview.data??[])].filter(task=>!linkedTasks.has(task.id)&&(activity||!briefTasks.has(task.id)))
    .filter(task=>activity||task.status==="awaiting_review")
    .map(task=>({id:task.id,title:task.activity_title||task.title,state:task.status,group:"attention",kind:"task",task:task.id}));
  const history:Entry[]=[
    ...records.filter(item=>item.group==="history"),
    ...(taskHistory.data??[]).map((task):Entry=>({id:task.id,title:task.activity_title||task.title,
      state:task.status,group:"history",kind:"task",at:task.updated_at})),
  ];
  history.sort((a,b)=>(b.at??"").localeCompare(a.at??""));
  const list=(items:Entry[],review=false)=>!!items.length&&<ul className="assistant-rows">
    {items.map(item=><li className="activity-row" key={item.kind+item.id}>
      <div className="activity-row-main">
        <div><strong>{item.title}</strong><small>{item.subtitle&&item.subtitle+" · "}{item.unavailable&&item.group==="attention"?"Needs attention":item.group==="running"&&item.phase?item.phase:actionStatus(item.state)}{item.at&&" · "+date(item.at,true)}</small></div>
        <Button variant={review?"default":"ghost"} aria-label={(review?"Review ":"View ")+item.title} aria-haspopup={!activity||item.kind==="task"?"dialog":undefined} onClick={()=>{
          if(item.kind==="task")openTask(item.id);
          else select({kind:item.kind,id:item.id});
        }}>{review?"Review":"View"}{!activity&&<ChevronRight size={14}/>}</Button>
      </div>
    </li>)}
  </ul>;
  const queryError=workflows.error||runs.error||suggested.error||humanReview.error||taskHistory.error;
  const pending=workflows.isPending||runs.isPending;
  if(historyOnly)return <section className="stack" aria-label="Run history">
    <h2>History</h2>
    {queryError&&<p role="alert" className="form-error">{queryError.message}</p>}
    {list(history)||(!queryError&&<p className="muted">{pending||taskHistory.isPending?"Loading history…":"No action history yet."}</p>)}
  </section>;
  return <div className="assistant-today">
    {queryError&&<p role="alert" className="form-error">{queryError.message}</p>}
    <section className="stack home-group" id="review-inbox" tabIndex={-1} aria-label="Needs your approval">
      <h2>{activity?"Needs your approval":"Needs you"}{!!waiting.length&&<small> · {waiting.length}</small>}</h2>
      {list(waiting,true)||(!queryError&&<p className="muted">{pending?"Checking for approvals…":"No changes are waiting for approval."}</p>)}
    </section>
    {activity?<>
      <section className="stack home-group" aria-label="Needs your attention">
        <h2>Needs your attention</h2>
        {list([...needsAttention,...tasks],true)||<p className="muted">Nothing needs your attention.</p>}
      </section>
      <section className="stack home-group" aria-label="In progress">
        <h2>In progress</h2>{list(running)||<p className="muted">No work is running.</p>}
      </section>
      <section className="stack home-group" aria-label="Recent activity">
        <h2>Recent activity</h2>{list(history)||<p className="muted">No action history yet.</p>}
      </section>
    </>:<>
      {!!needsAttention.length&&<section className="stack home-group" aria-label="Needs your attention">
        <h2>Needs your attention</h2>{list(needsAttention,true)}
      </section>}
      {!!running.length&&<section className="stack home-group" aria-label="In motion">
        <div className="memory-project-heading"><h2>In motion <small>· {running.length}</small></h2>
          <a href="/?view=agent">All runs →</a></div>
        {list(expandedRuns?running:running.slice(0,3))}
        {running.length>3&&<div><Button variant="ghost" aria-expanded={expandedRuns} onClick={()=>setExpandedRuns(!expandedRuns)}>{expandedRuns?"Show fewer":"Show "+(running.length-3)+" more"}</Button></div>}
      </section>}
      {prepare&&(data||error?<BriefingGroups data={data} error={error} covered={[...waiting,...running,...needsAttention]}
        openTask={openTask} prepare={prepare} reviewWorkflow={reviewWorkflow} askNoticed={askNoticed} extra={list(tasks)||undefined} compact/>:
        <section className="stack home-group" aria-label="Proactive findings"><h2>Noticed</h2><p role="status" className="muted">Loading findings…</p></section>)}
    </>}
  </div>;
}

function activityGroup(state:string, unavailable?:boolean):ActivityGroup {
  if (["approval","awaiting_approval"].includes(state)&&!unavailable) return "approval";
  if (["queued","executing","running"].includes(state)&&!unavailable) return "running";
  if (state!=="expired"&&(unavailable||["failed","partially_completed","waiting","uncertain"].includes(state))) return "attention";
  return "history";
}

export function Assistant({children,thread,openTask,navigate,turns,setTurns,onClear,openApprovals,renderRun,offline,historyPending,historyError,retryHistory,initialQuestion="",projectScope,threadId,threadKey,activeThread,threadList,threadListError,onSelectThread,onNewThread,onStartHome,onSavedThread,onRenameThread,onDeleteThread,draftProjectName}:{
  initialQuestion?:string; projectScope?:string; threadId?:string; threadKey:string; activeThread?:AssistantThread;
  draftProjectName?:string; threadList:AssistantThread[]; threadListError?:string;
  onSelectThread:(id:string)=>void; onNewThread:()=>void; onStartHome:()=>void;
  onSavedThread:(result:AssistantThread)=>void; onRenameThread:(title:string)=>Promise<void>; onDeleteThread:()=>Promise<void>; children?:ReactNode; thread:boolean; offline:boolean; historyPending:boolean; historyError?:string; retryHistory:()=>void;
  openTask:(id:string)=>void; openApprovals:()=>void; renderRun:(id:string)=>ReactNode;
  navigate:(view:View,project?:string)=>void; turns:Turn[]; setTurns:Dispatch<SetStateAction<Turn[]>>;
  onClear?:()=>Promise<void>|void;
}) {
  const client = useQueryClient();
  const [question,setQuestion] = useState(initialQuestion);
  const [busy,setBusy] = useState(false);
  const [savingPolicy,setSavingPolicy] = useState(false);
  const policyMenu=useRef<HTMLDetailsElement>(null);
  const [problem,setProblem] = useState("");
  const [failedRequest,setFailedRequest] = useState<HomeRequest>();
  const [composerHint,setComposerHint] = useState("");
  const [hosted,setHosted] = useState(false);
  const [showContext,setShowContext] = useState(false);
  const [inspectedTurn,setInspectedTurn] = useState<Turn>();
  const [promoting,setPromoting] = useState<{turnId:number; statement:string; kind:string; project:string; includeAssistant:boolean; busy:boolean; error?:string}>();
  const [promoted,setPromoted] = useState<Record<number,{source:string;url:string}>>({});
  const {data:projects} = useQuery({queryKey:["project-filter"],queryFn:()=>api<{id:string;name:string}[]>("projects"),enabled:thread});
  const {data:connections}=useQuery({queryKey:["connections"],queryFn:()=>api<Connection[]>("connections"),enabled:thread});
  const githubInstallation=connections?.some(item=>item.status==="connected"&&!item.needs_reconnect&&item.provider==="github"&&item.scopes==="GitHub App installation permissions");
  const grantedTools=connections?.filter(item=>item.status==="connected"&&!item.needs_reconnect).flatMap(item=>{
    if(item.provider==="files"&&Object.values(item.config?.writeFolders??{}).some(Boolean))return ["Local files"];
    const scopes=(item.scopes??"").split(/[ ,]+/);
    if(item.provider==="gmail"&&scopes.some(scope=>["https://www.googleapis.com/auth/gmail.compose","https://www.googleapis.com/auth/gmail.send"].includes(scope)))return ["Gmail"];
    if(item.provider==="calendar"&&scopes.some(scope=>["https://www.googleapis.com/auth/calendar.events","https://www.googleapis.com/auth/calendar"].includes(scope)))return ["Google Calendar"];
    if(item.provider==="github"&&scopes.includes("issues:write"))return ["GitHub"];
    return [];
  })??[];
  const [threadMenu,setThreadMenu]=useState(false);
  const [threadEdit,setThreadEdit]=useState<"rename"|"delete">();
  const [editingThread,setEditingThread]=useState(false);
  const [cloudReview,setCloudReview] = useState<{threadId?:string; request:HomeRequest; disclosure:NonNullable<HomeReply["cloudDisclosure"]>}>();
  const {data:settings} = useQuery({queryKey:["settings"],queryFn:()=>api<Settings>("settings")});
  const policy = settings?.approvalPolicy ?? "ask";
  const preparing = useRef(false);
  const visibleThread = useRef(threadKey);
  useEffect(()=>{visibleThread.current=threadKey;},[threadKey]);
  useEffect(()=>{
    if(preparing.current)return;
    setQuestion(initialQuestion);
    setProblem("");
    setFailedRequest(undefined);
    setHosted(false);
    setCloudReview(undefined);
    setShowContext(false);
    setInspectedTurn(undefined);
    setPromoting(undefined);
    setPromoted({});
    setThreadEdit(undefined);
  },[initialQuestion,threadKey]);
  const composerRef = useRef<HTMLTextAreaElement>(null);
  const messageArea = useRef<HTMLDivElement>(null);
  const latestTurn = useRef<HTMLLIElement>(null);
  const reviewSection = useRef<HTMLElement>(null);
  useEffect(()=>{
    const area=messageArea.current;
    const turn=latestTurn.current;
    if (thread&&area&&turn) area.scrollTop=turn.offsetHeight>area.clientHeight-40 ? turn.offsetTop-20 : area.scrollHeight;
  },[thread,turns,busy,problem]);

  useEffect(()=>{
    if (cloudReview) reviewSection.current?.focus();
  },[cloudReview]);


  const append = (turn:Turn) => setTurns(previous=>[...previous,turn].slice(-20));
  const say = (result:Omit<Turn,"question">) => setTurns(previous=>{
    const last=previous.at(-1);
    if(last?.question&&!last.text&&!last.answer&&!last.action&&!last.workflow&&!last.run)return [...previous.slice(0,-1),{...last,...result}];
    return [...previous,{question:"",...result}].slice(-20);
  });

  async function stage(path:"runs"|"tasks", payload:unknown) {
    if (preparing.current) return;
    preparing.current = true;
    setBusy(true);
    setProblem("");
    try {
      const result = await api<{id:string}>(path,"POST",payload);
      void client.invalidateQueries({queryKey:[path]});
      void client.invalidateQueries({queryKey:["overview"]});
      if(path==="tasks") {
        say({text:"I created the task.",action:{label:"Open task",run:()=>openTask(result.id)}});
        openTask(result.id);
      } else {
        say({run:result.id});
      }
    } catch (e) {
      setProblem(e instanceof Error?e.message:"Preparation failed. Check Agents before trying again.");
    } finally {
      preparing.current = false;
      setBusy(false);
    }
  }

  function prepareWork(work:Work) {
    const tool = work.repository?"coding.run":"task.update";
    const payload = work.repository?{repository:work.repository,intent:work.intent,
      prompt:"Work on "+work.title+"."+(work.url?"\nGitHub issue: "+work.url:"\nContinuum task: "+work.task)}:
      {status:"in_progress",body:"Start working on "+work.title+"."};
    void stage("runs",{tool,payload,task:work.task,startWork:true});
  }

  async function ask(event:FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const prompt = question.trim();
    if (!prompt || offline || historyPending || historyError || preparing.current || cloudReview) return;
    if (!thread) onStartHome();
    setComposerHint("");
    setQuestion("");
    append({question:prompt});
    const workflow=turns.findLast(turn=>turn.workflow)?.workflow;
    const previous=turns.findLast(turn=>turn.turnId!==undefined);
    const replyTo=previous?.clarification?previous.turnId:undefined;
    setHosted(false);
    const requestId=typeof crypto!=="undefined"&&typeof crypto.randomUUID==="function"?crypto.randomUUID():undefined;
    await submitHome({message:prompt,thread:threadId??"new",project:threadId?undefined:projectScope,workflow,replyTo,requestId,
      hosted:hosted&&settings?.inference==="cloud"});
  }

  async function submitHome(request:HomeRequest) {
    if (offline||preparing.current) return;
    preparing.current = true;
    setBusy(true);
    setProblem("");
    setFailedRequest(undefined);
    setCloudReview(undefined);
    try {
      const reply = await api<HomeReply>("assistant/turn","POST",request);
      if (reply.cloudDisclosure && reply.continuation) {
        if(visibleThread.current!==threadKey)return;
        setCloudReview({threadId:reply.thread?.id,request:{...request,continuation:reply.continuation},disclosure:reply.cloudDisclosure});
        return;
      }
      if (reply.workflow || reply.run) {
        void client.invalidateQueries({queryKey:[reply.workflow?"workflows":"runs"]});
        void client.invalidateQueries({queryKey:["overview"]});
      }
      if (reply.citations?.some(item=>item.kind==="user_note")) {
        void client.invalidateQueries({queryKey:["memory"]});
        void client.invalidateQueries({queryKey:["projects"]});
      }
      if (reply.replaces) {
        setTurns(previous=>previous.map(turn=>turn.workflow===reply.replaces?{...turn,workflow:undefined,text:"This proposal was replaced."}:turn));
      }
      const view = reply.view || (reply.connectCalendar || reply.connectGitHub ? "connections" : undefined);
      let action:Turn["action"];
      if (view) {
        action = {label:homeDestinations[view],run:()=>{
          if (view==="approvals") {
            openApprovals();
          } else navigate(view);
        }};
      } else if (reply.taskTitle) {
        const title = reply.taskTitle;
        action = {label:"Create task",run:()=>{
          if (preparing.current) return;
          setTurns(previous=>previous.map(turn=>turn.action===action?{...turn,action:undefined}:turn));
          void stage("tasks",{title});
        }};
      } else if (reply.forget) {
        const target = reply.forget;
        action = {label:"Forget memory",run:()=>{
          if (preparing.current) return;
          preparing.current = true;
          setBusy(true);
          setProblem("");
          void api("memory/"+target.id,"DELETE").then(()=>{
            setTurns(previous=>previous.map(turn=>turn.action===action?{...turn,action:undefined,clarification:false,text:"Forgot: “"+target.statement+"”."}:turn));
            void client.invalidateQueries({queryKey:["memory"]});
            void client.invalidateQueries({queryKey:["projects"]});
            void client.invalidateQueries({queryKey:["overview"]});
          }).catch(e=>{
            setProblem(e instanceof Error?e.message:"Could not forget that memory.");
          }).finally(()=>{
            preparing.current = false;
            setBusy(false);
          });
        }};
      } else if (reply.work) {
        const work = reply.work;
        action = {label:"Prepare this work",run:()=>prepareWork(work)};
      }
      say({answer:reply,turnId:reply.turnId,workflow:reply.workflow,run:reply.run,clarification:reply.question,action});
      if(reply.thread&&reply.turnId)onSavedThread(reply.thread);
    } catch (e) {
      setProblem(e instanceof Error?e.message:"The request could not be completed.");
      setFailedRequest(request);
    } finally {
      preparing.current = false;
      setBusy(false);
    }
  }

  async function updatePolicy(next:"ask"|"local"|"full") {
    setSavingPolicy(true);
    setProblem("");
    try {
      const updated = await api<Settings>("settings/approval","PUT",{approvalPolicy:next});
      client.setQueryData(["settings"],updated);
      void client.invalidateQueries({queryKey:["settings"]});
    } catch (e) {
      setProblem(e instanceof Error?e.message:"Could not update approval mode.");
    } finally {
      setSavingPolicy(false);
    }
  }

  async function clearConversation() {
    if (preparing.current) return;
    setProblem("");
    setFailedRequest(undefined);
    setCloudReview(undefined);
    try {
      if (onClear) await onClear();
      else setTurns([]);
    } catch (e) {
      setProblem(e instanceof Error?e.message:"Could not clear conversation.");
    }
  }

  const latestReply=turns.findLast(turn=>turn.answer||turn.text||turn.workflow||turn.run||turn.action);


  const contextTurn=inspectedTurn&&(turns.includes(inspectedTurn)?inspectedTurn:turns.find(turn=>turn.turnId!==undefined&&turn.turnId===inspectedTurn.turnId))||latestReply;
  const contextAnswer=contextTurn?.answer;
  const inspectedProject=contextAnswer?.context?.projects;
  const contextSources=contextAnswer?.citations??[];
  const relatedSources=(contextAnswer?.results??[]).filter(source=>!contextSources.some(citation=>citation.id===source.id));
  const hasContext=!!contextTurn&&(!!contextAnswer||!!contextTurn.text||!!contextTurn.workflow||!!contextTurn.run||!!contextTurn.action);
  const sourceEvidence=(items:Source[])=><ul>{items.map(source=>{
    const original=safeLink(source.url);
    const excerpt=source.evidence?.map(span=>span.text).join("\n").trim()||source.body;
    return <li key={source.id}><a href={"/?view=memory&source="+encodeURIComponent(source.id)}>{source.title||pretty(source.kind)}</a>
      <small>{pretty(source.provider??"")}{source.occurred_at&&" · "+date(source.occurred_at)}</small>
      {excerpt&&<p className="preline">{excerpt}</p>}
      {original&&<a href={original}>Original source</a>}
    </li>;
  })}</ul>;
  return <section className={thread?"assistant-conversation thread-view":"assistant-conversation home-view"} aria-label={thread?"Conversation":"Home briefing and composer"}>
    {thread?<header className="conversation-header">
      <div className="conversation-heading"><h1>Threads</h1>
        <small>{[activeThread?.project_name??draftProjectName,activeThread?.title??"New thread"].filter(Boolean).join(" / ")}</small>
      </div>
      <div className="inline">
        <Button variant="ghost" aria-expanded={threadMenu} aria-controls="thread-switcher" onClick={()=>setThreadMenu(!threadMenu)}>Recent threads</Button>
        <Button variant="ghost" disabled={busy||editingThread} onClick={()=>{setThreadMenu(false);onNewThread();}}>New thread</Button>
        {hasContext&&<Button variant="ghost" aria-expanded={showContext} aria-controls="thread-context" onClick={()=>{setInspectedTurn(undefined);setShowContext(!showContext);}}>{showContext?"Hide context":"Inspect context"}</Button>}
        {turns.length>0&&<Button variant="ghost" disabled={busy||offline||editingThread} onClick={()=>void clearConversation()}>Clear conversation</Button>}
      </div>
      {threadMenu&&<div className="thread-switcher stack" id="thread-switcher">
        {threadListError&&<p role="alert">{threadListError}</p>}
        {threadList.length>0?<ul className="memory-items">{threadList.map(item=><li key={item.id}>
          <button className="memory-item" aria-current={threadId===item.id?"true":undefined} disabled={busy||editingThread} onClick={()=>{
            setThreadMenu(false);onSelectThread(item.id);
          }}>{item.title}<small>{[item.project_name,item.updated_at&&date(item.updated_at,true)].filter(Boolean).join(" · ")}</small></button>
        </li>)}</ul>:<p className="muted">No saved threads yet.</p>}
        {threadId&&<div className="inline">
          <Button variant="ghost" disabled={busy||offline||editingThread} onClick={()=>setThreadEdit("rename")}>Rename thread</Button>
          <Button variant="ghost" disabled={busy||offline||editingThread} onClick={()=>setThreadEdit("delete")}>Delete thread</Button>
        </div>}
        {threadEdit&&<form className="inline" onSubmit={async event=>{
          event.preventDefault();
          const title=String(new FormData(event.currentTarget).get("title")??"").trim();
          if(threadEdit==="rename"&&!title)return;
          setEditingThread(true);setProblem("");
          try {
            if(threadEdit==="rename")await onRenameThread(title);
            else await onDeleteThread();
            setThreadEdit(undefined);setThreadMenu(false);
          }catch(e){setProblem(e instanceof Error?e.message:"Could not update the thread.");}
          finally{setEditingThread(false);}
        }}>
          {threadEdit==="rename"?<label>Thread title <input name="title" required maxLength={120} defaultValue={activeThread?.title}/></label>:<p>Delete this thread and its chat messages? Saved memories stay in Memory.</p>}
          <Button type="submit" disabled={editingThread}>{threadEdit==="rename"?"Save title":"Confirm delete"}</Button>
          <Button type="button" variant="ghost" disabled={editingThread} onClick={()=>setThreadEdit(undefined)}>Cancel</Button>
        </form>}
      </div>}
    </header>:children}
    {historyError&&<p className="form-error" role="alert">{historyError} <Button variant="ghost" disabled={offline} onClick={retryHistory}>Retry</Button></p>}
    {thread&&hasContext&&<aside className="thread-inspector" id="thread-context" hidden={!showContext} aria-label="Context in use">{showContext&&<>
      <h2>Context in use</h2>
      <section><h3>I understood</h3><p>{contextTurn?.question}</p>
        {contextAnswer?.context?.ambiguous&&<p>Several projects matched.</p>}
        {inspectedProject?.map(project=><Button key={project.id} variant="ghost" onClick={()=>navigate("memory",project.id)}>{project.name}</Button>)}
      </section>
      <section><h3>Used</h3>{contextSources.length?sourceEvidence(contextSources):<p className="muted">No cited sources for this reply.</p>}</section>
      {!!relatedSources.length&&<section><h3>Related / not cited</h3>{sourceEvidence(relatedSources)}</section>}
      <section><h3>Answered by</h3><p>{settings?.inference==="cloud"?"Hosted reasoning available with per-request consent":settings?.inference==="ollama"?"Local Ollama configured":settings?"Workspace data and rules":"Model settings unavailable"}</p>
        <small>Current workspace configuration</small></section>
      <section><h3>Can act in</h3><p>{policy==="ask"?"Ask before every action":policy==="local"?"Local changes and drafts preapproved":"External actions may be preapproved"}</p>
        <p>{grantedTools.length?[...new Set(grantedTools)].join(" · "):!githubInstallation&&"No connected write permissions shown."}</p>
        {githubInstallation&&<p>GitHub actions depend on the repository’s app permissions.</p>}</section>
    </>}</aside>}
    {thread&&<div className="conversation-scroll" ref={messageArea}>
      {historyPending&&<p className="muted" role="status">Loading your conversation…</p>}
      {!turns.length&&!historyPending&&!historyError&&<div className="conversation-empty">
        <h2>What are we working on?</h2>
        <p className="muted">Ask about your projects, recall a decision, or prepare an action.</p>
      </div>}
      {!!turns.length&&<ol className="assistant-turns" aria-live="polite">{turns.map((turn,index)=>{
        const answer = turn.answer;
        const project = !answer?.context?.ambiguous&&answer?.context?.projects?.length===1?answer.context.projects[0]:undefined;
        const related = ["sources","ambiguous","unsupported"].includes(answer?.status??"");
        const showRanked = answer?.status==="sources"||answer?.status==="ambiguous";
        const recalledCount = new Set([...(answer?.citations??[]),...(answer?.results??[])].map(item=>item.id)).size;
        const sources = (answer?.citations?.length ? answer.citations : showRanked ? answer?.results??[] : [])
          .filter(item=>item.id&&(item.title?.trim()||item.body?.trim()||item.evidence?.some(span=>span.text?.trim())));
        return <li key={index} id={"conversation-turn-"+index} tabIndex={-1} ref={index===turns.length-1?latestTurn:undefined}>
          {turn.question&&<p className="assistant-question"><span className="sr-only">You: </span>{turn.question}</p>}
          {(turn.text||answer||turn.action||turn.workflow||turn.run)&&<div className="assistant-reply">
            <span className="assistant-avatar"><span className="brand-symbol" aria-hidden="true"/><span className="sr-only">Continuum: </span></span>
            <div className="assistant-reply-content">
              {project?.name&&<p className="project-context">Project · <a href={"/?view=memory&project="+project.id+"#project-memory"} onClick={event=>{
                  if(!event.metaKey&&!event.ctrlKey&&!event.shiftKey&&!event.altKey){
                    event.preventDefault();navigate("memory",project.id);
                  }
                }}>{project.name}</a></p>}
              {(turn.text||(answer?.answer&&!(turn.workflow&&turn.workflowState&&turn.workflowState!=="awaiting_approval")))&&<p className="preline">{turn.text||answer?.answer}</p>}
              {!!answer?.items?.length&&<ul className="assistant-rows">{answer.items.map((item,i)=>{
                const link = safeLink(item.url);
                const task = item.task;
                return <li key={task??i}>
                  <div>
                    {link?<a href={link}>{item.title}</a>:<strong>{item.title}</strong>}
                    {item.detail&&<small>{item.detail}</small>}
                  </div>
                  {task&&<Button variant="outline" aria-label={"Open "+item.title} onClick={()=>openTask(task)}>Open<ChevronRight size={14}/></Button>}
                </li>;
              })}</ul>}
              {answer?.warning&&<p className="muted">{answer.warning}</p>}
              <div className="inline">
                <button type="button" className="turn-context-link" aria-label={"Inspect reply "+(index+1)+" context"} aria-controls="thread-context" aria-expanded={showContext&&contextTurn===turn}
                  onClick={()=>{setInspectedTurn(turn);setShowContext(true);}}>{recalledCount > 0 ? `▸ Recalled ${recalledCount} ${recalledCount === 1 ? "source" : "sources"} · Inspect context →` : "▸ Inspect context →"}</button>
                {turn.turnId!==undefined&&turn.question&&!promoted[turn.turnId]&&<Button variant="ghost" disabled={busy||offline}
                  onClick={()=>setPromoting({turnId:turn.turnId!,statement:turn.question,kind:"note",project:activeThread?.project??projectScope??"",includeAssistant:false,busy:false})}>Save to memory</Button>}
                {turn.turnId!==undefined&&promoted[turn.turnId]&&<a href={promoted[turn.turnId].url}>Saved to Memory</a>}
              </div>
              {turn.turnId!==undefined&&promoting?.turnId===turn.turnId&&<form className="stack" aria-label="Save turn to memory" onSubmit={async event=>{
                event.preventDefault();
                setPromoting(current=>current?{...current,busy:true,error:undefined}:current);
                try {
                  const res=await api<{source:string;url:string}>("assistant/turns/"+promoting.turnId+"/promote","POST",{
                    statement:promoting.statement,
                    kind:promoting.kind,
                    project:projects?.length?promoting.project:promoting.project||undefined,
                    includeAssistant:promoting.includeAssistant,
                  });
                  setPromoted(prev=>({...prev,[promoting.turnId]:{source:res.source,url:res.url||"/?view=memory&source="+res.source}}));
                  setPromoting(undefined);
                  void client.invalidateQueries({queryKey:["memory"]});
                  void client.invalidateQueries({queryKey:["projects"]});
                  void client.invalidateQueries({queryKey:["overview"]});
                } catch(e) {
                  setPromoting(current=>current?{...current,busy:false,error:e instanceof Error?e.message:"Could not save to Memory."}:current);
                }
              }}>
                <label className="field">Statement to save<Textarea value={promoting.statement} maxLength={3000} required disabled={promoting.busy}
                  onChange={event=>setPromoting(current=>current?{...current,statement:event.target.value}:current)}/></label>
                <div className="inline">
                  <label className="field">Type<select value={promoting.kind} disabled={promoting.busy} onChange={event=>setPromoting(current=>current?{...current,kind:event.target.value}:current)}>
                    <option value="note">Fact / Note</option>
                    <option value="preference">Preference</option>
                    <option value="decision">Decision</option>
                    <option value="commitment">Work / Commitment</option>
                  </select></label>
                  {!!projects?.length&&<label className="field">Project<select value={promoting.project} disabled={promoting.busy} onChange={event=>setPromoting(current=>current?{...current,project:event.target.value}:current)}>
                    <option value="">Personal / All</option>
                    {projects.map(item=><option key={item.id} value={item.id}>{item.name}</option>)}
                  </select></label>}
                </div>
                {!!answer?.answer&&<label className="check"><input type="checkbox" checked={promoting.includeAssistant} disabled={promoting.busy}
                  onChange={event=>setPromoting(current=>current?{...current,includeAssistant:event.target.checked}:current)}/> Include assistant reply as unconfirmed note</label>}
                <p className="muted">Saved memories persist even if you clear or delete this conversation.</p>
                {promoting.error&&<p role="alert" className="form-error">{promoting.error}</p>}
                <div className="inline">
                  <Button type="submit" disabled={promoting.busy}>Save to Memory</Button>
                  <Button type="button" variant="ghost" disabled={promoting.busy} onClick={()=>setPromoting(undefined)}>Cancel</Button>
                </div>
              </form>}
              {!!sources.length&&<details open={showRanked||undefined}>
                <summary>{related?"Related sources":"Supporting sources"}</summary>
                <ul className="stack">{sources.map(item=>{
                  const text = item.evidence?.map(span=>span.text).join("\n").trim()||item.body?.trim();
                  const title = item.title?.trim()||pretty(item.kind||"source");
                  const original = safeLink(item.url);
                  return <li key={item.id}>
                    <a href={"/?view=memory&source="+item.id}>{title}</a>
                    {original&&<> · <a href={original}>Original source</a></>}
                    {text&&<p className="preline">{text}</p>}
                  </li>;
                })}</ul>
              </details>}
              {turn.action&&<Button variant="outline" disabled={busy} onClick={turn.action.run}>{turn.action.label}</Button>}
              {turn.workflow&&<PersonalActions key={turn.workflow} chat initialWorkflow={turn.workflow} openTask={openTask} openConnections={()=>navigate("connections")}
                onReviseInChat={()=>{setComposerHint("Describe how to change this proposal…");composerRef.current?.focus();}}
                onStateChange={state=>setTurns(previous=>previous.map(t=>t===turn&&t.workflowState!==state?{...t,workflowState:state}:t))}
                onPrepared={id=>setTurns(previous=>previous.map(t=>t===turn?{...t,workflow:id,workflowState:undefined}:t))}/>}
              {turn.run&&renderRun(turn.run)}
            </div>
          </div>}
        </li>;
      })}</ol>}
      {cloudReview&&<section className="answer stack" aria-label="Home cloud disclosure review" ref={reviewSection} tabIndex={-1}>
        <h2>Review hosted request</h2>
        <p>Home will send the payload below to {cloudReview.disclosure.endpoint} for one model call.</p>
        <pre className="preline max-h-64 overflow-auto" tabIndex={0} aria-label="Exact hosted payload">{cloudReview.disclosure.payload}</pre>
        <div className="inline">
          <Button type="button" disabled={offline||busy} onClick={()=>void submitHome({...cloudReview.request,cloudApproval:cloudReview.disclosure.token})}>Approve this request</Button>
          <Button type="button" disabled={busy} variant="ghost" onClick={()=>void submitHome({...cloudReview.request,thread:cloudReview.threadId??cloudReview.request.thread,hosted:false,continuation:undefined,cloudApproval:undefined})}>Continue locally</Button>
        </div>
      </section>}
      {busy&&<p role="status" className="conversation-progress muted"><span aria-hidden="true"/> Working on your request…</p>}
      {problem&&<p role="alert" className="conversation-progress form-error">{problem}{failedRequest&&<> <Button type="button" variant="ghost" disabled={offline||busy} onClick={()=>void submitHome(failedRequest)}>Retry</Button></>}</p>}
    </div>}
    <div className="conversation-footer">
      {!thread&&<div className="composer-shortcuts" aria-label="Suggested prompts">
        {["What needs my attention?", "What’s on my calendar today?", "What should I work on next?"].map(prompt=><Button key={prompt} variant="outline" onClick={()=>{
          setQuestion(prompt);composerRef.current?.focus();
        }}>{prompt}</Button>)}
      </div>}
      <form onSubmit={ask} className="assistant-composer">
        <label className="sr-only" htmlFor="assistant-question">Ask Continuum</label>
        <div className="assistant-input"><Textarea ref={composerRef} id="assistant-question" value={question} maxLength={3000}
          onChange={event=>setQuestion(event.target.value)} placeholder={composerHint||(turns.at(-1)?.clarification?"Reply with the requested detail…":thread?"Reply to Continuum…":"Ask, recall, or hand something off…")} rows={1}
          onKeyDown={event=>{if(event.key==="Enter"&&!event.shiftKey&&!event.nativeEvent.isComposing){event.preventDefault();event.currentTarget.form?.requestSubmit();}}}/>
          <Button className="composer-send" type="submit" disabled={offline||historyPending||!!historyError||busy||!!cloudReview||!question.trim()} aria-label="Ask"><ArrowUp size={20}/></Button></div>
        <div className="composer-meta">
          <details className="composer-policy" ref={policyMenu}>
            <summary aria-label="Approval mode" aria-disabled={offline||!settings||savingPolicy}
              onClick={event=>{if(offline||!settings||savingPolicy)event.preventDefault();}}>
              <span className="muted">Approval</span> {policy==="ask"?"Ask first":policy==="local"?"Local & drafts":"Full approval"}
            </summary>
            <fieldset className="policy-choices" aria-label="Approval choices" disabled={offline||!settings||savingPolicy}>
              {([
                ["ask","Ask before every action"],["local","Approve local & drafts"],["full","Full approval (include external)"],
              ] as const).map(([value,label])=><label className="check" key={value}>
                <input type="radio" name="composerApproval" checked={policy===value} onChange={()=>{
                  if(policyMenu.current)policyMenu.current.open=false;
                  policyMenu.current?.querySelector("summary")?.focus();
                  void updatePolicy(value);
                }}/>{label}
              </label>)}
            </fieldset>
          </details>
          {settings?.inference==="cloud"&&<label className="inline"><input type="checkbox" checked={hosted} disabled={offline||busy||!!cloudReview} onChange={event=>setHosted(event.target.checked)}/> Use hosted reasoning for this request</label>}
          {policy==="full"&&<span className="composer-policy-note">Runs requested writes automatically (25/day external limit). Proactive Prepare stays gated.</span>}
        </div>
      </form>

    </div>
  </section>;
}
