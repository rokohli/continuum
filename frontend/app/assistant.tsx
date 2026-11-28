"use client";

import { useRef, useState, type Dispatch, type SetStateAction, type FormEvent } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { ArrowUp, CalendarDays, ChevronRight, Inbox, Sparkles } from "lucide-react";
import { Button, Textarea } from "../components/ui";
import { actionStatus, api, date, pretty, safeLink, tools, type Action, type Run, type Source, type Task, type View } from "./api";
import { DailyBriefing, type Briefing, type BriefingPlan } from "./proactive";

type Workflow = {id:string; goal:string; state:string; created_at:string; completed_at?:string; task?:string; automatic?:boolean; unavailable?:boolean};
type Entry = {id:string; title:string; status:string; at?:string; open:()=>void};
type Answer = {answer:string; status?:string; citations?:Source[]; results?:Source[]; warning?:string; connectCalendar?:boolean;
  items?:{title:string; detail?:string; url?:string; task?:string}[];
  context?:{ambiguous?:boolean; projects?:{id:string}[]}};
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
export type Turn = {question:string; text?:string; answer?:Answer; action?:{label:string; run:()=>void; confirm?:boolean}};

function useWork() {
  const workflows = useQuery({queryKey:["workflows"],queryFn:()=>api<Workflow[]>("workflows"),refetchInterval:10000});
  const runs = useQuery({queryKey:["runs"],queryFn:()=>api<Run[]>("runs"),refetchInterval:10000});
  const suggested = useQuery({queryKey:["tasks","suggested"],queryFn:()=>api<Task[]>("tasks?status=suggested"),refetchInterval:15000});
  const humanReview = useQuery({queryKey:["tasks","awaiting_review"],queryFn:()=>api<Task[]>("tasks?status=awaiting_review"),refetchInterval:15000});
  return {workflows,runs,suggested,humanReview};
}

export function ActionInbox({openWorkflow,openRun,openTask,activity=false}:{
  openWorkflow:(id:string)=>void; openRun:(id:string)=>void;
  openTask:(id:string)=>void; activity?:boolean;
}) {
  const {workflows,runs,suggested,humanReview} = useWork();
  const workflowRows = (workflows.data??[]).filter(item=>activity||!item.unavailable);
  const plannedTasks = new Set(workflowRows.filter(item=>!item.unavailable&&["Ready for review","Needs attention"].includes(actionStatus(item.state))).map(item=>item.task));
  const entries:Entry[] = [
    ...workflowRows.map(item=>({id:item.id,title:item.goal,status:item.unavailable?"Unavailable":actionStatus(item.state),at:item.completed_at??item.created_at,open:()=>openWorkflow(item.id)})),
    ...(runs.data??[]).map(item=>({id:item.id,
      title:item.payload.subject||item.payload.title||tools[item.tool]||item.tool,
      status:actionStatus(item.state),at:item.completed_at??item.created_at,open:()=>openRun(item.id)})),
    ...[...(suggested.data??[]),...(humanReview.data??[])].filter(task=>!plannedTasks.has(task.id)).map(task=>({id:task.id,title:task.title,
      status:task.status==="suggested"?"Suggested":"Ready for review",open:()=>openTask(task.id)})),
  ];
  const ready = entries.filter(item=>["Ready for review","Needs attention","Suggested"].includes(item.status))
    .sort((a,b)=>["Needs attention","Ready for review","Suggested"].indexOf(a.status)-["Needs attention","Ready for review","Suggested"].indexOf(b.status));
  const rest = entries.filter(item=>!ready.includes(item)).sort((a,b)=>(b.at??"").localeCompare(a.at??""));
  const error = workflows.error||runs.error||suggested.error||humanReview.error;
  const list = (items:Entry[], review:boolean) => <ul className="assistant-rows">{items.map(item=><li key={item.id}>
    <div><strong>{item.title}</strong><small>{item.status}{item.at&&!review?" · "+date(item.at,true):""}</small></div>
    <Button variant="outline" aria-label={(review?"Review ":"View ")+item.title} onClick={item.open}>{review?"Review":"View"}<ChevronRight size={14}/></Button>
  </li>)}</ul>;
  return <div className="stack">
    <section className="panel assistant-card" id="review-inbox" tabIndex={-1} aria-label="Review inbox">
      <h2><Inbox size={18}/> Ready for review</h2>
      {error&&<p className="form-error" role="alert">{error.message}</p>}
      {ready.length?list(activity?ready:ready.slice(0,5),true):!error&&<p className="muted">
        {workflows.isPending||runs.isPending||suggested.isPending||humanReview.isPending?"Checking for work to review…":"You’re all caught up."}</p>}
      {!activity&&ready.length>5&&<a href="/?view=activity">See all reviews</a>}
    </section>
    {activity&&<section className="panel assistant-card" aria-label="Work history">
      <h2>Work history</h2>{rest.length?list(rest,false):<p className="muted">Work in progress and completed actions will appear here.</p>}
    </section>}
  </div>;
}

export function Assistant({data,error,settings,review,openRun,openTask,prepare,navigate,turns,setTurns}:{
  data?:Briefing; error:unknown; settings:()=>void; review:(id:string)=>void;
  openRun:(id:string)=>void; openTask:(id:string)=>void; prepare:(plan?:BriefingPlan)=>void;
  navigate:(view:View)=>void; turns:Turn[]; setTurns:Dispatch<SetStateAction<Turn[]>>;
}) {
  const client = useQueryClient();
  const [question,setQuestion] = useState("");

  const [busy,setBusy] = useState(false);
  const [problem,setProblem] = useState("");
  const [pending,setPending] = useState<{tool:string; payload:Action; field:keyof Action}>();
  const preparing = useRef(false);

  const append = (turn:Turn) => setTurns(previous=>[...previous,turn].slice(-10));
  const say = (result:Omit<Turn,"question">) => append({question:"",...result});

  async function stage(path:string, payload:unknown, open:(id:string)=>void) {
    if (preparing.current) return;
    preparing.current = true;
    setBusy(true);
    setProblem("");
    try {
      const result = await api<{id:string}>(path,"POST",payload);
      void client.invalidateQueries({queryKey:[path]});
      say({text:path==="tasks"?"I created the task.":"Your proposal is ready. Review its exact details to approve it.",
        action:{label:path==="tasks"?"Open task":"Review proposal",run:()=>open(result.id)}});
      open(result.id);
    } catch (e) {
      const message = e instanceof Error?e.message:"Preparation failed. Try again.";
      if (/^(?:Connect |Connection unavailable|Authorize |Select the (?:calendar|repository))/.test(message)) {
        say({text:message,action:{label:"Open Connections",run:()=>navigate("connections")}});
      } else if (path==="workflows" && /(?:Ollama|explicit steps|supported plan)/i.test(message)) {
        say({text:"I need a more specific action to prepare this. For a file, send `Create file folder/notes.md:` followed by the full contents on the next line. For a Calendar event, email, or GitHub issue, tell me which action to prepare and I’ll ask for the details. You can also enable local Ollama in Settings for free-form plans."});
      } else {
        setProblem(message);
      }
    } finally {
      preparing.current = false;
      setBusy(false);
    }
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
      void stage("workflows",{goal:payload.title,steps:[{tool,payload}]},review);
    } else {
      void stage("runs",{tool,payload},openRun);
    }
  }


  async function ask(event:FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const prompt = question.trim();
    if (!prompt||busy) return;
    const q = prompt.toLowerCase().replaceAll("’","'").replace(/^please\s+/,"");
    const add = (result:Omit<Turn,"question">) => {append({question:prompt,...result});setQuestion("");};
    const show = (id:string) => document.getElementById(id)?.focus();
    setProblem("");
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
    if (/^(?:help|what can you (?:do|help me with))[?.!]*$/.test(q)) {
      add({text:"Ask about something you remember, create a task, prepare a personal workflow or coding run, check activity, or ask to open a workspace setting."});
    } else if (/^(?:approve|accept|run (?:it|that))\b|^sounds good[.!]?$/.test(q)) {
      add({text:"Open the action to review its exact steps and approve it.",action:{label:"Go to review inbox",run:()=>show("review-inbox")}});
    } else if (/\b(prepared|awaiting approval|ready for review|recommend this|why did you recommend|for my review)\b/.test(q)&&!/^prepare\b/.test(q)) {
      add({text:"Open a review to see what’s prepared, the supporting evidence, and the proposed changes.",action:{label:"Go to review inbox",run:()=>show("review-inbox")}});
    } else if (/\b(today|daily briefing|needs my attention)\b/.test(q)&&/\b(important|briefing|attention|due)\b/.test(q)) {
      const titles = data?.suggestions.slice(0,3).map(item=>item.title);
      add({text:titles?.length?"Your briefing highlights "+titles.join(", ")+".":"See your briefing for deadlines, blockers, and suggestions.",action:{label:"Go to daily briefing",run:()=>show("daily-briefing")}});
    } else if (/\b(finished|completed|did you do|execution history)\b/.test(q)&&/\b(you|history)\b/.test(q)) {
      const yesterday = new Date();
      yesterday.setDate(yesterday.getDate()-1);
      const dated = /\byesterday\b/.test(q);
      const records = [...(client.getQueryData<Workflow[]>(["workflows"])??[]).map(item=>({title:item.goal,at:item.completed_at})),
        ...(client.getQueryData<Run[]>(["runs"])??[]).map(item=>({title:item.payload.subject||item.payload.title||tools[item.tool],at:item.completed_at}))];
      const finished = records.filter(item=>item.at&&(!dated||new Date(item.at).toDateString()===yesterday.toDateString()))
        .sort((a,b)=>b.at!.localeCompare(a.at!)).slice(0,3).map(item=>item.title);
      add({text:finished.length?finished.join(" · "):dated?"I didn’t find any completed actions from yesterday.":"Your activity history shows completed actions and receipts.",
        action:{label:"Open Activity",run:()=>navigate("agent")}});
    } else {
      const task = prompt.match(/^(?:please\s+)?(?:(?:create|add|make) (?:a )?task(?: (?:to|for))?|remind me to)(?:[: ]+)\s*(.+)$/i);
      if (task) {
        const title = task[1].slice(0,240);
        offer("Create the task “"+title+"”?", "Create task",()=>void stage("tasks",{title},openTask));
        return;
      }
      if (/^(?:show|open|view|check)\b.*\b(?:coding (?:runs?|sessions?|agent)|code review history)\b/.test(q)) {
        add({text:"Coding sessions contains previous reviews, patches, and runner results.",action:{label:"Open coding sessions",run:()=>navigate("coding")}});
        return;
      }
      const repository = repositoryFrom(prompt);
      const coding = /^(?:use|ask|have|run|start|prepare|delegate)\b.*\b(?:codex|claude code|coding agent|coding run)\b/.test(q)
        || /^(?:fix|debug|refactor|implement|review|triage|audit)\b/.test(q) && (!!repository || /\b(?:code|repository|repo|pull request|pr|tests?)\b/.test(q));
      if (coding) {
        const intent = /\b(?:review|audit)\b/.test(q) ? "review" : /\btriage\b/.test(q) ? "triage" : "coding";
        const agent = /\bclaude code\b/.test(q) ? "claude" : /\bcodex\b/.test(q) ? "codex" : undefined;
        offer("Do you want to prepare this coding run? You’ll see the exact proposal before it can run.",
          "Prepare coding run",()=>collect("coding.run",{repository,prompt,intent,agent}));
        return;
      }
      const destination: [RegExp,View,string][] = [
        [/^(?:open|show|browse|manage)\b.*\b(?:memory|indexed (?:sources|documents)|project history)\b|\b(?:cloud|advanced) memory search\b/,"memory","Open Memory"],
        [/^(?:open|show|manage|view)\b.*\b(?:open loops|my tasks|task list)\b/,"loops","Open tasks"],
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
        offer("Do you want to prepare this action? I’ll ask here for any missing details.",
          email?"Prepare email":"Prepare comment",()=>collect(tool,comment?{repository,number,body}:{to:field("To")??to,subject:field("Subject"),body}));
        return;
      }
      const issue = /^(?:create|open|file|prepare) (?:an? )?(?:github )?issue\b/.test(q);
      const calendar = /^(?:create|schedule|prepare) (?:an? )?(?:calendar event|event)\b/.test(q);
      if (issue||calendar) {
        const tool = issue?"github.issue":"calendar.create";
        const title = field("Title")??prompt.match(/["“]([^"”]+)["”]/)?.[1];
        offer("Do you want to prepare this "+(issue?"issue":"event")+"? I’ll ask for the remaining details here.",
          "Prepare workflow",()=>collect(tool,issue?{title,repository,body}:{title,start:field("Starts"),end:field("Ends"),timezone:field("Time zone"),attendees:[]}));
        return;
      }
      const file = prompt.match(/^(?:please\s+)?(create|update|edit) file (.+):\r?\n([\s\S]+)$/i);
      if (file) {
        const tool = file[1].toLowerCase()==="create"?"file.create":"file.edit";
        const goal = file[1]+" file "+file[2];
        offer("Do you want to prepare a file change? You’ll see the exact diff before approval.","Prepare workflow",
          ()=>void stage("workflows",{goal,steps:[{tool,payload:{file:{path:file[2]},body:file[3]}}]},review));
        return;
      }
      setBusy(true);
      try {
        if (/^(?:prepare|draft|schedule|plan|create|update|edit|write|move|send|take care of|follow up)\b/.test(q)) {
          if (/\b(follow-ups|everything|unfinished)\b/.test(q)) {
            const focus = await api<Pick<Task,"id"|"title">[]>("workflows/focus");
            if (focus.length!==1) {
              add({text:focus.length?"Several tasks match. Choose a task so I can use the right evidence.":"No confirmed tasks are available to plan from.",action:{label:"Open tasks",run:()=>navigate("loops")}});
              return;
            }
            const item = focus[0];
            offer("I found "+item.title+". Do you want to prepare a workflow for it?","Prepare workflow",
              ()=>void stage("workflows",{task:item.id,goal:item.title},review));
            return;
          }
          offer("Do you want to prepare a workflow for this? You’ll see the exact steps before approval.",
            "Prepare workflow",()=>void stage("workflows",{goal:prompt},review));
        } else {
          const previous = turns.findLast(turn=>turn.answer)?.answer?.context;
          const answer = await api<Answer>("memory/search","POST",{question:prompt,cloudConsent:false,assistant:true,
            recentEntity:!previous?.ambiguous&&previous?.projects?.length===1?previous.projects[0].id:undefined});
          add({answer,action:answer.connectCalendar?{label:"Open Settings",run:()=>navigate("settings")}:undefined});
        }
      } catch (e) {
        setProblem(e instanceof Error?e.message:"The request could not be completed.");
      } finally { setBusy(false); }
    }
  }

  const mode = data?.mode==="prepare"?"Prepare":"Observe";
  return <>
    <div className="assistant-status">
      <span className={data?.enabled&&!data.unhealthy?"monitor-on":""}>{error||data?.unhealthy?"Monitoring needs attention":data?.enabled?"Monitoring active":data?"Monitoring paused":"Checking monitoring"}</span>
      <span>{mode}{data?.notify?" · New briefing items":""}</span>
      <Button variant="ghost" onClick={settings}>Monitoring settings</Button>
    </div>
    <section className="panel assistant-composer" aria-label="Conversation">
      {!!turns.length&&<ol className="assistant-turns" aria-live="polite">{turns.map((turn,index)=>{
        const answer = turn.answer;
        const related = ["sources","ambiguous","unsupported"].includes(answer?.status??"");
        const showRanked = answer?.status==="sources"||answer?.status==="ambiguous";
        const sources = answer?.citations?.length ? answer.citations : showRanked ? answer?.results??[] : [];
        return <li key={index}>
          {turn.question&&<p className="assistant-question">{turn.question}</p>}
          <p className="preline">{turn.text||answer?.answer}</p>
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
        </li>;
      })}</ol>}
      <form onSubmit={ask} className="stack">
        <label htmlFor="assistant-question"><Sparkles size={18}/> Ask Continuum</label>
        <div className="assistant-input"><Textarea id="assistant-question" value={question} maxLength={1000}
          onChange={event=>setQuestion(event.target.value)} placeholder={pending?"Reply with the requested detail…":"Ask anything or tell Continuum what you need done."} rows={2}
          onKeyDown={event=>{if(event.key==="Enter"&&!event.shiftKey&&!event.nativeEvent.isComposing){event.preventDefault();event.currentTarget.form?.requestSubmit();}}}/>
          <Button type="submit" disabled={busy||!question.trim()} aria-label="Ask"><ArrowUp size={18}/></Button></div>
      </form>
      {busy&&<p role="status" className="muted">Working on your request…</p>}
      {problem&&<p role="alert" className="form-error">{problem}</p>}
    </section>
    <div className="assistant-today">
      <div>
        <DailyBriefing data={data} error={error} openTask={openTask} prepare={prepare} icon={<CalendarDays size={18}/>}/>
      </div>
      <div><ActionInbox openWorkflow={review} openRun={openRun} openTask={openTask}/></div>
    </div>
  </>;
}
