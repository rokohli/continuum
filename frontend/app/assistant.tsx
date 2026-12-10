"use client";

import { useEffect, useRef, useState, type Dispatch, type SetStateAction, type FormEvent, type ReactNode } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { ArrowUp, ChevronRight, Inbox, MessageSquareText, Sparkles } from "lucide-react";
import { Button, Textarea } from "../components/ui";
import { actionStatus, api, date, pretty, runState, safeLink, tools, type ActivityGroup, type Run, type Settings, type Source, type Task, type View } from "./api";
import { BriefingGroups, type Briefing, type BriefingPlan } from "./proactive";
import { PersonalActions } from "./personal-actions";

type Workflow = {id:string; title?:string; activity_group?:ActivityGroup; goal:string; state:string; created_at:string; completed_at?:string; task?:string; automatic?:boolean; unavailable?:boolean};
type Entry = {id:string;title:string;state:string;group:ActivityGroup;kind:"workflow"|"run"|"task";task?:string;at?:string;unavailable?:boolean};
type Selection = {id:string;kind:"workflow"|"run"};
type Work = {title:string; task?:string; repository?:string; intent?:string; url?:string};
type Answer = {answer:string; status?:string; citations?:Source[]; results?:Source[]; warning?:string; connectCalendar?:boolean; connectGitHub?:boolean; work?:Work; workflow?:string;
  items?:{title:string; detail?:string; url?:string; task?:string}[];
  context?:{ambiguous?:boolean; projects?:{id:string;name?:string}[]}};
type HomeReply = Answer & {run?:string; taskTitle?:string; view?:Exclude<View,"home">|"approvals"; question?:boolean; replaces?:string;
  cloudDisclosure?:{endpoint:string;payload:string;token:string}; continuation?:string};
type HomeRequest = {message:string;history:{question:string;answer:string}[];recentEntity?:string;workflow?:string;hosted:boolean;
  continuation?:string;cloudApproval?:string};
const homeDestinations:Record<NonNullable<HomeReply["view"]>,string> = {
  approvals:"Go to review inbox", agent:"Open Activity", coding:"Open coding sessions",
  connections:"Open Connections", loops:"Open tasks", memory:"Open Memory", settings:"Open Settings",
};
export type Turn = {question:string; text?:string; answer?:Answer; workflow?:string; workflowState?:string; run?:string; clarification?:boolean; action?:{label:string; run:()=>void}};

function useWork() {
  const workflows = useQuery({queryKey:["workflows"],queryFn:()=>api<Workflow[]>("workflows"),
    refetchInterval:query=>query.state.data?.some(item=>item.state==="running")?2000:10000});
  const runs = useQuery({queryKey:["runs"],queryFn:()=>api<Run[]>("runs"),
    refetchInterval:query=>query.state.data?.some(item=>["queued","executing"].includes(item.state))?2000:10000});
  const suggested = useQuery({queryKey:["tasks","suggested"],queryFn:()=>api<Task[]>("tasks?status=suggested"),refetchInterval:15000});
  const humanReview = useQuery({queryKey:["tasks","awaiting_review"],queryFn:()=>api<Task[]>("tasks?status=awaiting_review"),refetchInterval:15000});
  return {workflows,runs,suggested,humanReview};
}

export function ActionInbox({openTask,activity=false,data,error,prepare,selection,select,renderReview,turns=[]}:{
  openTask:(id:string)=>void; activity?:boolean; data?:Briefing; error?:unknown; prepare?:(plan:BriefingPlan)=>void;
  selection?:Selection; select:(value?:Selection)=>void; renderReview:(value:Selection)=>ReactNode; turns?:Turn[];
}) {
  const {workflows,runs,suggested,humanReview}=useWork();
  const taskHistory=useQuery({queryKey:["tasks","activity-history"],queryFn:()=>api<Task[]>("tasks?activity=history"),
    enabled:activity,refetchInterval:15000});
  const records:Entry[]=[
    ...(workflows.data??[]).map(item=>({id:item.id,title:item.title||item.goal,state:item.state,
      group:item.activity_group??activityGroup(item.state,item.unavailable),kind:"workflow" as const,task:item.task,
      at:item.completed_at??item.created_at,unavailable:item.unavailable})),
    ...(runs.data??[]).map(item=>({id:item.id,title:item.title||item.payload.subject||item.payload.title||tools[item.tool]||item.tool,
      state:runState(item),group:item.activity_group??activityGroup(runState(item)),kind:"run" as const,
      task:item.task,at:item.completed_at??item.created_at})),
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
  const isExpanded=(item:Entry)=>item.kind===selection?.kind&&item.id===selection.id;
  const list=(items:Entry[],review=false)=>!!items.length&&<ul className="assistant-rows">
    {items.map(item=>{
      const expanded=isExpanded(item);
      const turn=turns.findIndex(turn=>turn[item.kind==="workflow"?"workflow":"run"]===item.id);
      return <li className="activity-row" key={item.kind+item.id}>
        <div className="activity-row-main">
          <div><strong>{item.title}</strong><small>{item.unavailable&&item.group==="attention"?"Needs attention":actionStatus(item.state)}{item.at&&" · "+date(item.at,true)}</small>
          </div>
          <Button variant="outline" aria-label={(expanded?"Close ":review?"Review ":"View ")+item.title}
            aria-haspopup={activity?"dialog":undefined} aria-expanded={!activity&&item.kind!=="task"&&turn<0?expanded:undefined} onClick={()=>{
              if(item.kind==="task"){openTask(item.id);return;}
              if(turn>=0){
                const target=document.getElementById("conversation-turn-"+turn);
                target?.scrollIntoView({behavior:"smooth",block:"nearest"});
                target?.focus();
                return;
              }
              select(expanded?undefined:{kind:item.kind,id:item.id});
            }}>{expanded?"Close":review?"Review":"View"}<ChevronRight size={14}/></Button>
        </div>
        {expanded&&selection&&renderReview(selection)}
      </li>;
    })}
  </ul>;
  const queryError=workflows.error||runs.error||suggested.error||humanReview.error||taskHistory.error;
  const showReview=selection&&!waiting.some(isExpanded);
  return <div className="assistant-today" data-has-items={activity||!!(showReview||queryError||error||waiting.length||tasks.length||data?.suggestions.length)}>
    {showReview&&<div className="stack">
      <div><Button variant="ghost" onClick={()=>select()}>Close review</Button></div>{renderReview(selection)}
    </div>}
    {queryError&&<p role="alert" className="form-error">{queryError.message}</p>}
    {(activity||!!waiting.length)&&<section className="stack home-group" id="review-inbox" tabIndex={-1} aria-label="Needs your approval">
      <h2>Needs your approval</h2>
      {waiting.length?list(waiting,true):<p className="muted">No changes are waiting for approval.</p>}
    </section>}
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
    </>:prepare&&<BriefingGroups data={data} error={error} covered={[...waiting,...running]}
      openTask={openTask} prepare={prepare} extra={list(tasks)||undefined}/>}
  </div>;
}

function activityGroup(state:string, unavailable?:boolean):ActivityGroup {
  if (["approval","awaiting_approval"].includes(state)&&!unavailable) return "approval";
  if (["queued","executing","running"].includes(state)&&!unavailable) return "running";
  if (state!=="expired"&&(unavailable||["failed","partially_completed","waiting","uncertain"].includes(state))) return "attention";
  return "history";
}

export function Assistant({data,error,openTask,navigate,turns,setTurns,onClear,renderRun,approvalCount}:{
  data?:Briefing; error:unknown;
  openTask:(id:string)=>void; renderRun:(id:string)=>ReactNode; approvalCount:number;
  navigate:(view:View,project?:string)=>void; turns:Turn[]; setTurns:Dispatch<SetStateAction<Turn[]>>;
  onClear?:()=>Promise<void>|void;
}) {
  const client = useQueryClient();
  const [question,setQuestion] = useState("");

  const [busy,setBusy] = useState(false);
  const [savingPolicy,setSavingPolicy] = useState(false);
  const [problem,setProblem] = useState("");
  const [composerHint,setComposerHint] = useState("");
  const [hosted,setHosted] = useState(false);
  const [cloudReview,setCloudReview] = useState<{request:HomeRequest; disclosure:NonNullable<HomeReply["cloudDisclosure"]>}>();
  const {data:settings} = useQuery({queryKey:["settings"],queryFn:()=>api<Settings>("settings")});
  const policy = settings?.approvalPolicy ?? "ask";
  const preparing = useRef(false);
  const composerRef = useRef<HTMLTextAreaElement>(null);
  const messageArea = useRef<HTMLDivElement>(null);
  const latestTurn = useRef<HTMLLIElement>(null);
  const reviewSection = useRef<HTMLElement>(null);
  useEffect(()=>{
    const area=messageArea.current;
    const turn=latestTurn.current;
    if (area&&turn) area.scrollTop=turn.offsetHeight>area.clientHeight-40 ? turn.offsetTop-20 : area.scrollHeight;
  },[turns,busy,problem]);

  useEffect(()=>{
    if (cloudReview) reviewSection.current?.focus();
  },[cloudReview]);


  const append = (turn:Turn) => setTurns(previous=>[...previous,turn].slice(-10));
  const say = (result:Omit<Turn,"question">) => setTurns(previous=>{
    const last=previous.at(-1);
    if(last?.question&&!last.text&&!last.answer&&!last.action&&!last.workflow&&!last.run)return [...previous.slice(0,-1),{...last,...result}];
    return [...previous,{question:"",...result}].slice(-10);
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
      setProblem(e instanceof Error?e.message:"Preparation failed. Check Activity before trying again.");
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
    if (!prompt || preparing.current || cloudReview) return;
    setComposerHint("");
    setQuestion("");
    append({question:prompt});
    const recent = turns.findLast(turn=>turn.answer?.context)?.answer?.context;
    const recentEntity = !recent?.ambiguous && recent?.projects?.length===1?recent.projects[0].id:undefined;
    const workflow = turns.findLast(turn=>turn.workflow)?.workflow;
    const bounded = (value:string) => new TextDecoder().decode(new TextEncoder().encode(value).slice(0,2996));
    const history = turns.slice(-8).map(turn=>({
      question:bounded(turn.question),answer:bounded(turn.text||turn.answer?.answer||""),
    }));
    setHosted(false);
    await submitHome({message:prompt,history,recentEntity,workflow,hosted:hosted&&settings?.inference==="cloud"});
  }

  async function submitHome(request:HomeRequest) {
    if (preparing.current) return;
    preparing.current = true;
    setBusy(true);
    setProblem("");
    setCloudReview(undefined);
    try {
      const reply = await api<HomeReply>("assistant/turn","POST",request);
      if (reply.cloudDisclosure && reply.continuation) {
        setCloudReview({request:{...request,continuation:reply.continuation},disclosure:reply.cloudDisclosure});
        return;
      }
      if (reply.workflow || reply.run) {
        void client.invalidateQueries({queryKey:[reply.workflow?"workflows":"runs"]});
        void client.invalidateQueries({queryKey:["overview"]});
      }
      if (reply.replaces) {
        setTurns(previous=>previous.map(turn=>turn.workflow===reply.replaces?{...turn,workflow:undefined,text:"This proposal was replaced."}:turn));
      }
      const view = reply.view || (reply.connectCalendar || reply.connectGitHub ? "connections" : undefined);
      let action:Turn["action"];
      if (view) {
        action = {label:homeDestinations[view],run:()=>{
          if (view==="approvals") {
            const inbox = document.getElementById("review-inbox");
            if (inbox?.checkVisibility()) inbox.focus();
            else navigate("agent");
          } else navigate(view);
        }};
      } else if (reply.taskTitle) {
        const title = reply.taskTitle;
        action = {label:"Create task",run:()=>{
          if (preparing.current) return;
          setTurns(previous=>previous.map(turn=>turn.action===action?{...turn,action:undefined}:turn));
          void stage("tasks",{title});
        }};
      } else if (reply.work) {
        const work = reply.work;
        action = {label:"Prepare this work",run:()=>prepareWork(work)};
      }
      say({answer:reply,workflow:reply.workflow,run:reply.run,clarification:reply.question,action});
    } catch (e) {
      setProblem(e instanceof Error?e.message:"The request could not be completed.");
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
    setCloudReview(undefined);
    try {
      if (onClear) await onClear();
      else setTurns([]);
    } catch (e) {
      setProblem(e instanceof Error?e.message:"Could not clear conversation.");
    }
  }

  return <section className="assistant-conversation" aria-label="Conversation">
    <header className="conversation-header">
      <div className="conversation-heading">
        <span className="conversation-mark" aria-hidden="true"><MessageSquareText size={18}/></span>
        <div>
          <h1>Assistant</h1>
          <div className="assistant-status">
            {(error||data?.unhealthy||data?.enabled)&&<span className={data?.enabled&&!data.unhealthy&&!error?"monitor-on":""}>{error||data?.unhealthy?"Proactive assistance needs attention":"Monitoring active"}</span>}
            {" "}<span role="status">{data?.notify?"New briefing items":""}</span>
          </div>
        </div>
      </div>
      <div className="inline">
        {turns.length>0&&<Button variant="ghost" disabled={busy} onClick={()=>void clearConversation()}>New chat</Button>}
        {approvalCount>0&&<Button className="conversation-approvals" variant="outline" onClick={()=>document.getElementById("review-inbox")?.focus()}>
          <Inbox size={16} aria-hidden="true"/> Approvals <span>{approvalCount}</span>
        </Button>}
      </div>
    </header>
    <div className="conversation-scroll" ref={messageArea}>
      {!turns.length&&<div className="conversation-empty">
        <div className="conversation-emblem" aria-hidden="true"><Sparkles size={30} strokeWidth={1.55}/></div>
        <h2>What are we working on?</h2>
      </div>}
      {!!turns.length&&<ol className="assistant-turns" aria-live="polite">{turns.map((turn,index)=>{
        const answer = turn.answer;
        const project = !answer?.context?.ambiguous&&answer?.context?.projects?.length===1?answer.context.projects[0]:undefined;
        const related = ["sources","ambiguous","unsupported"].includes(answer?.status??"");
        const showRanked = answer?.status==="sources"||answer?.status==="ambiguous";
        const sources = (answer?.citations?.length ? answer.citations : showRanked ? answer?.results??[] : [])
          .filter(item=>item.id&&(item.title?.trim()||item.body?.trim()||item.evidence?.some(span=>span.text?.trim())));
        return <li key={index} id={"conversation-turn-"+index} tabIndex={-1} ref={index===turns.length-1?latestTurn:undefined}>
          {turn.question&&<p className="assistant-question"><span className="sr-only">You: </span>{turn.question}</p>}
          {(turn.text||answer||turn.action||turn.workflow||turn.run)&&<div className="assistant-reply">
            <span className="assistant-avatar"><Sparkles size={16} aria-hidden="true"/><span className="sr-only">Continuum: </span></span>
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
          <Button type="button" disabled={busy} onClick={()=>void submitHome({...cloudReview.request,cloudApproval:cloudReview.disclosure.token})}>Approve this request</Button>
          <Button type="button" disabled={busy} variant="ghost" onClick={()=>void submitHome({...cloudReview.request,hosted:false,continuation:undefined,cloudApproval:undefined})}>Continue locally</Button>
        </div>
      </section>}
      {busy&&<p role="status" className="conversation-progress muted"><span aria-hidden="true"/> Working on your request…</p>}
      {problem&&<p role="alert" className="conversation-progress form-error">{problem}</p>}
    </div>
    <div className="conversation-footer">
      <form onSubmit={ask} className="assistant-composer">
        <label className="sr-only" htmlFor="assistant-question">Ask Continuum</label>
        <div className="assistant-input"><Textarea ref={composerRef} id="assistant-question" value={question} maxLength={3000}
          onChange={event=>setQuestion(event.target.value)} placeholder={composerHint||(turns.at(-1)?.clarification?"Reply with the requested detail…":"Message Continuum…")} rows={1}
          onKeyDown={event=>{if(event.key==="Enter"&&!event.shiftKey&&!event.nativeEvent.isComposing){event.preventDefault();event.currentTarget.form?.requestSubmit();}}}/>
          <Button className="composer-send" type="submit" disabled={busy||!!cloudReview||!question.trim()} aria-label="Ask"><ArrowUp size={20}/></Button></div>
        <div className="composer-meta">
          <label className="composer-policy">
            <span>Approval</span>
            <select aria-label="Approval mode" disabled={!settings||savingPolicy} value={policy}
              onChange={event=>void updatePolicy(event.target.value as "ask"|"local"|"full")}>
              <option value="ask">Ask before every action</option>
              <option value="local">Approve local &amp; drafts</option>
              <option value="full">Full approval (include external)</option>
            </select>
          </label>
          {settings?.inference==="cloud"&&<label className="inline"><input type="checkbox" checked={hosted} disabled={busy||!!cloudReview} onChange={event=>setHosted(event.target.checked)}/> Use hosted reasoning for this request</label>}
          {policy==="full"&&<span className="composer-policy-note">Runs requested writes automatically (25/day external limit). Proactive Prepare stays gated.</span>}
        </div>
      </form>

    </div>
  </section>;
}
