"use client";

import { useEffect, useRef, useState, type Dispatch, type SetStateAction, type FormEvent, type ReactNode } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { ArrowUp, ArrowUpRight, CalendarDays, ChevronRight, ClipboardCheck, Inbox, MessageSquareText, Search, Sparkles } from "lucide-react";
import { Button, Textarea } from "../components/ui";
import { actionStatus, api, ApiError, date, pretty, runState, safeLink, tools, type Action, type Run, type Source, type Task, type View } from "./api";
import { BriefingGroups, type Briefing, type BriefingPlan, type MonitoringConfig } from "./proactive";
import { PersonalActions } from "./personal-actions";

type Workflow = {id:string; goal:string; state:string; created_at:string; completed_at?:string; task?:string; automatic?:boolean; unavailable?:boolean};
type Entry = {id:string;title:string;state:string;kind:"workflow"|"run"|"task";task?:string;at?:string;unavailable?:boolean};
type Selection = {id:string;kind:"workflow"|"run"};
type Work = {title:string; task?:string; repository?:string; intent?:string; url?:string};
type Answer = {answer:string; status?:string; citations?:Source[]; results?:Source[]; warning?:string; connectCalendar?:boolean; connectGitHub?:boolean; work?:Work; workflow?:string;
  items?:{title:string; detail?:string; url?:string; task?:string}[];
  context?:{ambiguous?:boolean; projects?:{id:string;name?:string}[]}};
const repositoryFrom = (text:string) => text.replace(/https?:\/\/(?:www\.)?github\.com\//gi,"")
  .match(/(?:^|\s)([a-z0-9_.-]+\/[a-z0-9_.-]+)(?=$|[\s/#?,!])/i)?.[1]?.replace(/\.(?:git)?$/i,"");
const preparationFields:Record<string,{field:keyof Action;question:string}[]> = {
  "coding.run":[{field:"repository",question:"Which repository? Reply with owner/repo."}],
  "email.send":[{field:"to",question:"What email address should receive the message?"},{field:"subject",question:"What’s the subject?"},{field:"body",question:"What should the message say? Reply with the full text."}],
  "email.draft":[{field:"to",question:"What email address should this draft go to?"},{field:"subject",question:"What’s the subject?"},{field:"body",question:"What should the draft say? Reply with the full text."}],
  "github.comment":[{field:"repository",question:"Which repository? Reply with owner/repo."},{field:"number",question:"What’s the issue or pull request number?"},{field:"body",question:"What should the comment say? Reply with the full text."}],
  "github.issue":[{field:"repository",question:"Which repository? Reply with owner/repo."},{field:"title",question:"What’s the issue title?"},{field:"body",question:"What should the issue description say?"}],
  "calendar.create":[{field:"title",question:"What’s the event title?"},{field:"start",question:"When should it start? Include the date and offset, for example 2026-12-03T10:00:00-08:00."},{field:"end",question:"When should it end? Use the same date and time format."},{field:"timezone",question:"Which time zone should I use? For example America/Los_Angeles."}],
};
const checklistPaths = (message:string) => message.split("\n").slice(1).map(line=>line.match(/^\d+\. (.+)$/)?.[1]??"").filter(Boolean);
function chosenChecklist(prompt:string, paths:string[]) {
  const text = prompt.trim().replace(/[.!?]+$/,"");
  const numbered = text.match(/^([1-8])(?:\s*[.):-]\s*|\s+)?(.*)$/);
  if (numbered) {
    const item = paths[Number(numbered[1])-1];
    const rest = numbered[2].trim();
    if (item && (rest==="" || rest===item || item.endsWith("/"+rest))) return item;
    const named = paths.find(path=>path===rest || path.endsWith("/"+rest));
    if (named) return named;
  }
  return paths.find(path=>path===text) ?? (paths.filter(path=>path.endsWith("/"+text)).length===1 ? paths.find(path=>path.endsWith("/"+text)) : undefined);
}
const starters = [
  {label:"Find a project decision", prompt:"What did I decide about my project architecture?", icon:Search},
  {label:"See my calendar", prompt:"What’s on my calendar this week?", icon:CalendarDays},
  {label:"Plan a project review", prompt:"Review my project, update the checklist, and schedule 30 minutes to finish it.", icon:ClipboardCheck},
];
export type Turn = {question:string; text?:string; answer?:Answer; workflow?:string; run?:string; action?:{label:string; run:()=>void; confirm?:boolean}};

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
  const records:Entry[]=[
    ...(workflows.data??[]).map(item=>({id:item.id,title:item.goal,state:item.state,kind:"workflow" as const,task:item.task,at:item.completed_at??item.created_at,unavailable:item.unavailable})),
    ...(runs.data??[]).map(item=>({id:item.id,title:item.payload.subject||item.payload.title||tools[item.tool]||item.tool,
      state:runState(item),kind:"run" as const,task:item.task,at:item.completed_at??item.created_at})),
  ];
  const waiting=records.filter(item=>!item.unavailable&&["approval","awaiting_approval"].includes(item.state));
  const needsAttention=records.filter(item=>item.unavailable||["failed","partially_completed","waiting","uncertain","expired"].includes(item.state));
  const actionable=[...waiting,...needsAttention];
  const linkedTasks=new Set(actionable.map(item=>item.task).filter(Boolean));
  // TODO: A shared backend identity is needed to dedupe source-only suggestions without a task or workflow link.
  const briefTasks=new Set(data?.suggestions.filter(item=>item.classification!=="informational").map(item=>item.task));
  const tasks:Entry[]=[...(suggested.data??[]),...(humanReview.data??[])].filter(task=>!linkedTasks.has(task.id)&&(activity||!briefTasks.has(task.id)))
    .map(task=>({id:task.id,title:task.title,state:task.status,kind:"task",task:task.id}));
  const history=records.filter(item=>!actionable.includes(item)).sort((a,b)=>(b.at??"").localeCompare(a.at??""));
  const isExpanded=(item:Entry)=>item.kind===selection?.kind&&item.id===selection.id;
  const list=(items:Entry[],review=false)=>!!items.length&&<ul className="assistant-rows panel">
    {items.map(item=>{
      const expanded=isExpanded(item);
      const turn=turns.findIndex(turn=>turn[item.kind==="workflow"?"workflow":"run"]===item.id);
      const alsoInBriefing=!activity&&data?.suggestions.some(s=>s.workflow===item.id||!!item.task&&s.task===item.task);
      return <li className="activity-row" key={item.kind+item.id}>
        <div className="activity-row-main">
          <div><strong>{item.title}</strong><small>{item.unavailable?"Needs attention":actionStatus(item.state)}{item.at&&" · "+date(item.at,true)}</small>
            {alsoInBriefing&&<small>Also surfaced by monitoring</small>}</div>
          <Button variant="outline" aria-label={(expanded?"Close ":review?"Review ":"View ")+item.title}
            aria-expanded={item.kind!=="task"&&turn<0?expanded:undefined} onClick={()=>{
              if(item.kind==="task"){openTask(item.id);return;}
              if(turn>=0){document.getElementById("conversation-turn-"+turn)?.focus();return;}
              select(expanded?undefined:{kind:item.kind,id:item.id});
            }}>{expanded?"Close":review?"Review":"View"}<ChevronRight size={14}/></Button>
        </div>
        {expanded&&selection&&renderReview(selection)}
      </li>;
    })}
  </ul>;
  const queryError=workflows.error||runs.error||suggested.error||humanReview.error;
  const attentionList=activity?[...actionable,...tasks.filter(item=>item.state==="awaiting_review")]:waiting;
  const shown=activity?[...attentionList,...history]:attentionList;
  return <div className="assistant-today">
    {selection&&!shown.some(isExpanded)&&<div className="stack">
      <div><Button variant="ghost" onClick={()=>select()}>Close review</Button></div>{renderReview(selection)}
    </div>}
    <section className="stack home-group" id="review-inbox" tabIndex={-1} aria-label={activity?"Needs your attention":"Needs your approval"}>
      <h2>{activity?"Needs your attention":"Needs your approval"}</h2>
      {queryError&&<p role="alert" className="form-error">{queryError.message}</p>}
      {attentionList.length?list(attentionList,true):<p className="muted">{activity?"Nothing needs your attention.":"No changes are waiting for your approval."}</p>}
    </section>
    {activity?<section className="stack home-group" aria-label="What happened">
      <h2>What happened</h2>{history.length?list(history):<p className="muted">No action history yet.</p>}
    </section>:prepare&&<BriefingGroups data={data} error={error} covered={records.filter(item=>!item.unavailable&&["approval","awaiting_approval","queued","executing","running"].includes(item.state))}
      openTask={openTask} prepare={prepare} extra={list(tasks)||undefined}/>}
  </div>;
}

export function Assistant({data,error,settings,openTask,navigate,turns,setTurns,renderRun,approvalCount}:{
  data?:Briefing; error:unknown; settings:()=>void;
  openTask:(id:string)=>void; renderRun:(id:string)=>ReactNode; approvalCount:number;
  navigate:(view:View,project?:string)=>void; turns:Turn[]; setTurns:Dispatch<SetStateAction<Turn[]>>;
}) {
  const client = useQueryClient();
  const [question,setQuestion] = useState("");

  const [busy,setBusy] = useState(false);
  const [problem,setProblem] = useState("");
  const [pending,setPending] = useState<{tool:string; payload:Action; field:keyof Action}>();
  const [reviewFollowup,setReviewFollowup] = useState<{goal:string; project?:string; checklist?:string; calendarTiming?:string; checklists?:string[]; needsTiming?:boolean}>();
  const [taskChoice,setTaskChoice] = useState<{goal:string; tasks:{id:string; title:string}[]}>();
  const preparing = useRef(false);
  const messageArea = useRef<HTMLDivElement>(null);
  const latestTurn = useRef<HTMLLIElement>(null);
  const composer = useRef<HTMLTextAreaElement>(null);
  const [pausing,setPausing]=useState(false);
  const [monitorError,setMonitorError]=useState("");
  useEffect(()=>{
    const area=messageArea.current;
    const turn=latestTurn.current;
    if (area&&turn) area.scrollTop=turn.offsetHeight>area.clientHeight-40 ? turn.offsetTop-20 : area.scrollHeight;
  },[turns,busy,problem]);
  async function pause() {
    setPausing(true);setMonitorError("");
    try {
      const config=await api<MonitoringConfig>("proactive/settings");
      await api("proactive/settings","PUT",{...config,enabled:false});
      await client.invalidateQueries();
    } catch(e) {setMonitorError(e instanceof Error?e.message:"Could not pause monitoring");}
    finally {setPausing(false);}
  }

  const append = (turn:Turn) => setTurns(previous=>[...previous,turn].slice(-10));
  const say = (result:Omit<Turn,"question">) => setTurns(previous=>{
    const last=previous.at(-1);
    if(last?.question&&!last.text&&!last.answer&&!last.action&&!last.workflow&&!last.run)return [...previous.slice(0,-1),{...last,...result}];
    return [...previous,{question:"",...result}].slice(-10);
  });

  async function stage(path:"runs"|"tasks"|"workflows", payload:unknown, projectReviewGoal="") {
    if (preparing.current) return;
    preparing.current = true;
    setBusy(true);
    setProblem("");
    try {
      const result = await api<{id:string}>(path,"POST",payload);
      void client.invalidateQueries({queryKey:[path]});
      void client.invalidateQueries({queryKey:["overview"]});
      say({text:path==="tasks"?"I created the task.":undefined,
        workflow:path==="workflows"?result.id:undefined,
        run:path==="runs"?result.id:undefined,
        action:path==="tasks"?{label:"Open task",run:()=>openTask(result.id)}:undefined});
      if(path==="tasks")openTask(result.id);
    } catch (e) {
      const message = e instanceof Error?e.message:"Preparation failed. Try again.";
      // TODO: Consume structured project resolution, evidence and slot choices when preparation can stream intermediate steps.
      const review = typeof payload==="object" && payload ? payload as {project?:string; checklist?:string; calendarTiming?:string} : {};
      const checklists = checklistPaths(message);
      if (projectReviewGoal && e instanceof ApiError && e.status===422 && message.startsWith("Which project")) {
        setReviewFollowup({goal:projectReviewGoal,calendarTiming:review.calendarTiming});
        say({text:message});
      } else if (projectReviewGoal && e instanceof ApiError && e.status===422 && message.startsWith("Which checklist") && checklists.length) {
        setReviewFollowup({goal:projectReviewGoal,project:review.project,calendarTiming:review.calendarTiming,checklists});
        say({text:message});
      } else if (projectReviewGoal && e instanceof ApiError && e.code==="project_calendar_time") {
        setReviewFollowup({goal:projectReviewGoal,project:review.project,checklist:review.checklist,needsTiming:true});
        say({text:message+". Reply with Start and End timestamps and a Time zone, or “cancel”."});
      } else if (message==="Calendar authorization unavailable") {
        say({text:"Google Calendar couldn’t renew its authorization. Reconnect the same account, then retry your request.",
          action:{label:"Reconnect Google Calendar",run:()=>navigate("connections")}});
      } else if (/^(?:Connect |Connection unavailable|Authorize |Select the (?:calendar|repository))/.test(message)) {
        say({text:message,action:{label:"Open Connections",run:()=>navigate("connections")}});
      } else if (message==="Enable the isolated runner before requesting a live run" || message==="Repository is outside the configured coding allowlist") {
        say({text:message,action:{label:"Open coding sessions",run:()=>navigate("coding")}});
      } else if (!projectReviewGoal && path==="workflows" && /(?:Ollama|explicit steps|supported plan)/i.test(message)) {
        say({text:"I need a more specific action to prepare this. For a file, send `Create file folder/notes.md:` followed by the full contents on the next line. For a Calendar event, email, or GitHub issue, tell me which action to prepare and I’ll ask for the details. You can also enable local Ollama in Settings for free-form plans."});
      } else {
        setProblem(message);
      }
    } finally {
      preparing.current = false;
      setBusy(false);
    }
  }

  function prepareWork(work:Work) {
    const tool = work.repository?"coding.run":"task.update";
    const payload = work.repository?{repository:work.repository,intent:work.intent,
      prompt:"Work on "+work.title+"."+(work.url?"\nGitHub issue: "+work.url:"\nContinuum task: "+work.task)+
      "\nCheck the current state and scope before editing. Report what you changed and verified."}:
      {status:"in_progress",body:"Start working on "+work.title+"."};
    return stage("runs",{tool,payload,task:work.task,startWork:true});
  }

  function collect(tool:string, payload:Action) {
    const missing = preparationFields[tool].find(({field})=>!payload[field]);
    if (missing) {
      setPending({tool,payload,field:missing.field});
      say({text:missing.question+" Reply “cancel” to stop preparing."});
      return;
    }
    setPending(undefined);
    if (tool==="calendar.create"||tool==="github.issue") {
      void stage("workflows",{goal:payload.title,steps:[{tool,payload}]});
    } else {
      void stage("runs",{tool,payload});
    }
  }


  async function ask(event:FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const prompt = question.trim();
    if (!prompt||busy||preparing.current) return;
    const q = prompt.toLowerCase().replaceAll("’","'").replace(/^please\s+/,"");
    const add = (result:Omit<Turn,"question">) => {append({question:prompt,...result});setQuestion("");};
    const show = (id:string) => document.getElementById(id)?.focus();
    setProblem("");
    if (reviewFollowup) {
      if (/^cancel[.!]?$/.test(q)) {
        setReviewFollowup(undefined);
        add({text:"Preparation canceled."});
        return;
      }
      const {goal,project,checklist,calendarTiming,checklists,needsTiming}=reviewFollowup;
      const review = {goal,projectReview:true,project,checklist,calendarTiming};
      if (checklists?.length) {
        const picked=chosenChecklist(prompt, checklists);
        if (!picked) {
          add({text:"Reply with the checklist number or its exact path. Reply “cancel” to stop."});
          return;
        }
        setReviewFollowup(undefined);
        add({});
        void stage("workflows",{...review,checklist:picked},goal);
        return;
      }
      setReviewFollowup(undefined);
      add({});
      void stage("workflows",needsTiming?{...review,calendarTiming:prompt}:{...review,project:prompt},goal);
      return;
    }
    if (taskChoice) {
      if (/^cancel[.!]?$/.test(q)) {
        setTaskChoice(undefined);
        add({text:"Preparation canceled."});
        return;
      }
      const index=/^[1-8]$/.test(prompt)?Number(prompt)-1:-1;
      const picked=index>=0?taskChoice.tasks[index]:taskChoice.tasks.find(item=>item.title.toLowerCase()===q);
      if (!picked) {
        add({text:"Reply with the task number or its exact name. Reply “cancel” to stop."});
        return;
      }
      const goal=taskChoice.goal;
      setTaskChoice(undefined);
      add({text:"I found "+picked.title+"."});
      void stage("workflows",{task:picked.id,goal});
      return;
    }
    const offer = (text:string,label:string,run:()=>void) => {
      let used = false;
      const accept = () => {
        if (used || preparing.current) return;
        used = true;
        setTurns(previous=>previous.map(turn=>turn.action?.run===accept?{...turn,action:undefined}:turn));
        run();
      };
      add({text,action:{label,run:accept,confirm:true}});
    };
    if (pending) {
      if (/^cancel[.!]?$/.test(q)) {
        setPending(undefined);
        add({text:"Preparation canceled."});
        return;
      }
      const value = pending.field==="repository"?repositoryFrom(prompt):pending.field==="number"?prompt.replace(/^#/,""):prompt;
      const valid = value && (pending.field!=="to"||/^[^\s@,]+@[^\s@,]+\.[^\s@,]+$/.test(value))
        && (pending.field!=="number"||/^[1-9]\d*$/.test(value))
        && (!["start","end"].includes(pending.field)||(/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:Z|[+-]\d{2}:\d{2})$/.test(value)&&Number.isFinite(Date.parse(value))));
      add({text:valid?"Got it.":"I couldn’t use that value."});
      collect(pending.tool,valid?{...pending.payload,[pending.field]:value}:pending.payload);
      return;
    }
    const lastAction = turns.at(-1)?.action;
    if (lastAction?.confirm && /^(?:yes(?:,? please)?|go ahead|do it|prepare it|sounds good)[.!]?$/.test(q)) {
      add({text:"I’ll use the details from your request."});
      lastAction.run();
      return;
    }
    if (/^(?:(?:can|could) (?:we|you) )?start (?:that|this|the) (?:work|task|item|issue)(?: now)?[.!?]*$/.test(q)) {
      const last = turns.at(-1)?.answer;
      if (last?.work) {
        add({});
        void prepareWork(last.work);
      } else if (last?.connectGitHub) {
        add({text:last.answer,action:{label:"Open GitHub Connections",run:()=>navigate("connections")}});
      } else {
        add({text:"Which task or GitHub issue should I prepare? You can ask for the next open item in a project."});
      }
      return;
    }
    if (/^(?:help|what can you (?:do|help me with))[?.!]*$/.test(q)) {
      add({text:"Ask about something you remember, create a task, prepare a personal workflow or coding run, check activity, or ask to open a workspace setting."});
    } else if (/^(?:approve|accept|run (?:it|that))\b|^sounds good[.!]?$/.test(q)) {
      add({text:"Open the action to review its exact steps and approve it.",action:{label:"Go to review inbox",run:()=>show("review-inbox")}});
    } else if (/\b(prepared|awaiting approval|ready for review|recommend this|why did you recommend|for my review)\b/.test(q)&&!/^prepare\b/.test(q)) {
      add({text:"Open a review to see what’s prepared, the supporting evidence, and the proposed changes.",action:{label:"Go to review inbox",run:()=>show("review-inbox")}});
    } else if (/\b(today|daily briefing|needs my attention)\b/.test(q)&&/\b(important|briefing|attention|due)\b/.test(q)) {
      const titles = data?.suggestions.slice(0,3).map(item=>item.title);
      add({text:titles?.length?"Your briefing highlights "+titles.join(", ")+".":"See your briefing for deadlines, blockers, and suggestions.",action:{label:"Go to daily briefing",run:()=>show("daily-briefing")}});
    } else if (/\b(finished|completed|did you do|execution history)\b/.test(q)&&/\b(you|history)\b/.test(q)&&
      !/^(?:what (?:did you (?:do|finish|complete)|have you (?:done|finished|completed))|(?:show (?:me )?)?(?:the )?execution history) (?:for|on|in)\s+\S/.test(q)) {
      const yesterday = new Date();
      yesterday.setDate(yesterday.getDate()-1);
      const dated = /\byesterday\b/.test(q);
      const records = [...(client.getQueryData<Workflow[]>(["workflows"])??[]).filter(item=>item.state==="completed").map(item=>({title:item.goal,at:item.completed_at})),
        ...(client.getQueryData<Run[]>(["runs"])??[]).filter(item=>item.state==="verified").map(item=>({title:item.payload.subject||item.payload.title||tools[item.tool],at:item.completed_at}))];
      const finished = records.filter(item=>item.at&&(!dated||new Date(item.at).toDateString()===yesterday.toDateString()))
        .sort((a,b)=>b.at!.localeCompare(a.at!)).slice(0,3).map(item=>item.title);
      add({text:finished.length?finished.join(" · "):dated?"I didn’t find any completed actions from yesterday.":"Your activity history shows completed actions and receipts.",
        action:{label:"Open Activity",run:()=>navigate("agent")}});
    } else {
      const task = prompt.match(/^(?:please\s+)?(?:(?:create|add|make) (?:a )?task(?: (?:to|for))?|remind me to)(?:[: ]+)\s*(.+)$/i);
      if (task) {
        const title = task[1].slice(0,240);
        offer("Create the task “"+title+"”?", "Create task",()=>void stage("tasks",{title}));
        return;
      }
      if (/^(?:show|open|view|check)\b.*\b(?:coding (?:runs?|sessions?|agent)|code review history)\b/.test(q)) {
        add({text:"Coding sessions contains previous reviews, patches, and runner results.",action:{label:"Open coding sessions",run:()=>navigate("coding")}});
        return;
      }
      const repository = repositoryFrom(prompt);
      const explicitCoding = /^(?:use|ask|have|run|start|prepare|delegate)\b.*\b(?:codex|claude code|grok build|antigravity|coding agent|coding run)\b/.test(q);
      const destination: [RegExp,View,string][] = [
        [/^(?:open|show|browse|manage)\b.*\b(?:memory|indexed (?:sources|documents)|project history)\b|\b(?:cloud|advanced) memory search\b/,"memory","Open Memory"],
        [/^(?:open|show|manage|view)\b.*\b(?:open loops|commitments|my tasks|task list)\b/,"loops","Open tasks"],
        [/^(?:open|show|view|inspect)\b.*\b(?:activity|receipts?|run history|failed (?:runs?|actions?))\b/,"agent","Open Activity"],
        [/^(?:connect|disconnect|reconnect|authorize|revoke|manage)\b.*\b(?:accounts?|connections|gmail|(?:google )?calendar|github|folders?)\b|^(?:open|show)\b.*\b(?:connections|connected accounts|folder access)\b/,"connections","Open Connections"],
        [/^(?:import|pause|resume|enable|disable|change|open|show)\b.*\b(?:imports?|chatgpt|claude|monitoring|preparation|settings|privacy|models?|permissions)\b|^import\b/,"settings","Open Settings"],
      ];
      const scheduleQuestion = /^show (?:me )?(?:what(?:'s| is) (?:on my calendar|scheduled)|my (?:calendar|schedule))\b.*\b(?:today|tomorrow|week|days)\b/.test(q);
      const handoff = scheduleQuestion ? undefined : destination.find(([pattern])=>pattern.test(q));
      if (handoff) {
        const [,view,label] = handoff;
        add({text:"You can choose what to use or change there.",action:{label,run:()=>navigate(view)}});
        return;
      }
      const field = (name:string) => prompt.match(new RegExp("^"+name+":[ \t]*(.+)$","im"))?.[1].trim();
      const body = prompt.match(/^Body:[ \t]*([\s\S]+)$/im)?.[1].trim();
      const email = /^(?:send|draft|write|prepare) (?:an? )?(?:email|gmail message)\b/.test(q);
      const comment = /^(?:post|create|write) (?:a )?(?:github )?comment\b/.test(q);
      if (email||comment) {
        const tool = comment?"github.comment":q.startsWith("send")?"email.send":"email.draft";
        const to = prompt.match(/\bto\s+([^\s@,]+@[^\s@,]+\.[^\s@,]+)\b/i)?.[1];
        const number = prompt.match(/#([1-9]\d*)\b/)?.[1];
        const payload = comment?{repository,number,body}:{to:field("To")??to,subject:field("Subject"),body};
        add({});
        collect(tool,payload);
        return;
      }
      const issue = /^(?:create|open|file|prepare) (?:an? )?(?:github )?issue\b/.test(q);
      const calendar = /^(?:create|schedule|prepare) (?:an? )?(?:calendar event|event)\b/.test(q);
      if (issue||calendar) {
        const tool = issue?"github.issue":"calendar.create";
        const title = field("Title")??prompt.match(/["“]([^"”]+)["”]/)?.[1];
        add({});
        collect(tool,issue?{title,repository,body}:{title,start:field("Starts"),end:field("Ends"),timezone:field("Time zone"),attendees:[]});
        return;
      }
      const file = prompt.match(/^(?:please\s+)?(create|update|edit) file (.+):\r?\n([\s\S]+)$/i);
      if (file) {
        const tool = file[1].toLowerCase()==="create"?"file.create":"file.edit";
        const goal = file[1]+" file "+file[2];
        add({});
        void stage("workflows",{goal,steps:[{tool,payload:{file:{path:file[2]},body:file[3]}}]});
        return;
      }
      const projectReview = /^(?:(?:can|could|would|will) you )?(?:please )?(?:review|check|look at|go through|update|edit|revise)\b/.test(q)
        && /\b(?:update|edit|revise)\b[^.!?;]*\bchecklist\b/.test(q)
        && /\b(?:schedule|reserve|block|book)\b[^.!?;]*\b(?:time|session|slot|calendar|event|minutes?|hours?)\b/.test(q)
        && !/\b(?:do not|don't|never|without)\s+(?:update|edit|revise|schedule|reserve|block|book)\b/.test(q);
      if (projectReview) {
        add({});
        void stage("workflows",{goal:prompt,projectReview:true},prompt);
        return;
      }
      let coordinated: {action:string; note?:string} = {action:explicitCoding?"coding":"fallback"};
      if (!explicitCoding) {
        setBusy(true);
        try { coordinated = await api("assistant/route","POST",{message:prompt}); }
        catch { coordinated = {action:"fallback"}; }
        setBusy(false);
      }
      const fallback = coordinated.action==="fallback";
      const outcome = fallback && /^(?:review|check|look at|go through|finish|handle)\b/.test(q)
        && /\b(?:update|edit|revise|create|write|schedule|reserve|block|book|draft|file|open)\b/.test(q)
        && /\b(?:checklist|calendar|event|email|issue|document|\.md|\.txt)\b/.test(q);
      if (outcome || coordinated.action==="workflow" || coordinated.action==="project_review") {
        add({});
        void stage("workflows", coordinated.action==="project_review"?{goal:prompt,projectReview:true}:{goal:prompt}, coordinated.action==="project_review"?prompt:"");
        return;
      }
      if (coordinated.action==="coding" || fallback && /^(?:fix|debug|refactor|implement|review|triage|audit)\b/.test(q)
        && (!!repository || /\b(?:code|repository|repo|pull request|pr|tests?)\b/.test(q))) {
        const intent = /\b(?:review|audit)\b/.test(q) ? "review" : /\btriage\b/.test(q) ? "triage" : "coding";
        const agent = /\bclaude code\b/.test(q) ? "claude" : /\bcodex\b/.test(q) ? "codex" :
          /\bgrok build\b/.test(q) ? "grok" : /\bantigravity\b/.test(q) ? "antigravity" : undefined;
        add({});
        collect("coding.run",{repository,prompt,intent,agent});
        return;
      }
      if (coordinated.action==="clarify" && coordinated.note) {
        add({text:coordinated.note});
        return;
      }
      setBusy(true);
      try {
        if (coordinated.action!=="memory" && /^(?:prepare|draft|schedule|plan|create|update|edit|write|move|send|take care of|follow up)\b/.test(q)) {
          if (/\b(follow-ups|everything|unfinished)\b/.test(q)) {
            const focus = await api<Pick<Task,"id"|"title">[]>("workflows/focus");
            if (focus.length!==1) {
              if (focus.length>1) {
                setTaskChoice({goal:prompt,tasks:focus.map(item=>({id:item.id,title:item.title}))});
                add({text:"Several tasks match. Reply with a number or the exact name.\n"+focus.map((item,index)=>`${index+1}. ${item.title}`).join("\n")});
              } else add({text:"No confirmed tasks are available to plan from.",action:{label:"Open Commitments",run:()=>navigate("loops")}});
              return;
            }
            const item = focus[0];
            add({text:"I found "+item.title+"."});
            await stage("workflows",{task:item.id,goal:prompt});
            return;
          }
          add({});
          await stage("workflows",{goal:prompt});
        } else {
          const previous = turns.findLast(turn=>turn.answer)?.answer?.context;
          const answer = await api<Answer>("memory/search","POST",{question:prompt,cloudConsent:false,assistant:true,
            recentEntity:!previous?.ambiguous&&previous?.projects?.length===1?previous.projects[0].id:undefined});
          const work = answer.work;
          if (work && /^(?:(?:can we|could you) )?start (?:work on )?(?:the )?next\b/.test(q)) {
            add({answer});
            await prepareWork(work);
          } else {
            add({answer,workflow:answer.workflow,action:answer.connectCalendar?{label:"Open Settings",run:()=>navigate("settings")}:
              answer.connectGitHub?{label:"Open GitHub Connections",run:()=>navigate("connections")}:
              work?{label:"Prepare this work",run:()=>void prepareWork(work)}:undefined});
          }
        }
      } catch (e) {
        setProblem(e instanceof Error?e.message:"The request could not be completed.");
      } finally { setBusy(false); }
    }
  }


  return <section className="assistant-conversation" aria-label="Conversation">
    <header className="conversation-header">
      <div className="conversation-heading">
        <span className="conversation-mark" aria-hidden="true"><MessageSquareText size={18}/></span>
        <div>
          <h1>Assistant</h1>
          <div className="assistant-status">
            <span className={data?.enabled&&!data.unhealthy?"monitor-on":""}>{error||data?.unhealthy?"Monitoring needs attention":data?.enabled?"Monitoring active":data?"Monitoring paused":"Checking monitoring"}</span>
            {" "}<span role="status">{data?.notify?"New briefing items":""}</span>
          </div>
        </div>
      </div>
      <Button className="conversation-approvals" variant="outline" onClick={()=>document.getElementById("review-inbox")?.focus()}>
        <Inbox size={16} aria-hidden="true"/> Approvals{approvalCount>0&&<span>{approvalCount}</span>}
      </Button>
    </header>
    <div className="conversation-scroll" ref={messageArea}>
      {!turns.length&&<div className="conversation-empty">
        <div className="conversation-emblem" aria-hidden="true"><Sparkles size={30} strokeWidth={1.55}/></div>
        <h2>What are we working on?</h2>
        <p>Pick up a project, find something you remember, or make a plan for what’s next.</p>
        <div className="home-starters">{starters.map(({label,prompt,icon:Icon})=>
          <button type="button" key={label} onClick={()=>{setQuestion(prompt);composer.current?.focus();}}>
            <Icon size={18} aria-hidden="true"/><span>{label}</span><ArrowUpRight size={14} aria-hidden="true"/>
          </button>)}</div>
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
              {(turn.text||answer?.answer)&&<p className="preline">{turn.text||answer?.answer}</p>}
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
              {turn.workflow&&<PersonalActions key={turn.workflow} initialWorkflow={turn.workflow} openTask={openTask} openConnections={()=>navigate("connections")}
                onPrepared={id=>setTurns(previous=>previous.map(t=>t===turn?{...t,workflow:id}:t))}/>}
              {turn.run&&renderRun(turn.run)}
            </div>
          </div>}
        </li>;
      })}</ol>}
      {busy&&<p role="status" className="conversation-progress muted"><span aria-hidden="true"/> Working on your request…</p>}
      {problem&&<p role="alert" className="conversation-progress form-error">{problem}</p>}
    </div>
    <div className="conversation-footer">
      <form onSubmit={ask} className="assistant-composer">
        <label className="sr-only" htmlFor="assistant-question">Ask Continuum</label>
        <div className="assistant-input"><Textarea id="assistant-question" ref={composer} value={question} maxLength={1000}
          onChange={event=>setQuestion(event.target.value)} placeholder={pending||reviewFollowup?"Reply with the requested detail…":"Message Continuum…"} rows={1}
          onKeyDown={event=>{if(event.key==="Enter"&&!event.shiftKey&&!event.nativeEvent.isComposing){event.preventDefault();event.currentTarget.form?.requestSubmit();}}}/>
          <Button className="composer-send" type="submit" disabled={busy||!question.trim()} aria-label="Ask"><ArrowUp size={20}/></Button></div>
      </form>
      <div className="conversation-footer-meta">
        <small>Enter to send · Shift+Enter for a new line</small>
        {data?.enabled?<Button variant="ghost" disabled={pausing} onClick={()=>void pause()}>Pause monitoring</Button>:
          <Button variant="ghost" onClick={settings}>Monitoring settings</Button>}
      </div>
      {monitorError&&<p role="alert" className="form-error">{monitorError}</p>}
    </div>
  </section>;
}
