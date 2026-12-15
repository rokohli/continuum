import { expect, test } from "@playwright/test";
import { join } from "node:path";

test.afterEach(async ({page, baseURL}) => {
  await page.request.delete("/api/me",{headers:{Origin:new URL(baseURL!).origin},data:{confirmation:"DELETE"}});
});

test("Home answers questions, reviews a personal task, and works by keyboard on mobile", async ({page}) => {
  await page.setViewportSize({width:390,height:844});
  await page.emulateMedia({colorScheme:"dark"});
  await page.goto("/");
  await page.getByLabel("Email address").fill("assistant-"+Date.now()+"@example.test");
  await page.getByLabel("Password").fill("A synthetic assistant passphrase");
  await page.getByRole("button",{name:"Create account",exact:true}).click();
  const menu = page.getByRole("button",{name:"Open navigation"});
  await menu.click();
  const nav = page.getByRole("navigation",{name:"Main navigation"});
  await expect(nav.getByRole("button")).toHaveText(["Home","Threads","Memory","Agents"]);
  expect(await nav.getByRole("button",{name:"Home"}).evaluate(el=>el.getBoundingClientRect().height)).toBeGreaterThanOrEqual(44);
  await page.getByRole("button",{name:"Settings",exact:true}).click();
  await page.getByRole("link",{name:"Sources",exact:true}).click();
  await page.getByRole("button",{name:"Load demo workspace"}).click();
  await expect(page.getByText("Demo workspace",{exact:true})).toBeVisible();
  await page.getByRole("button",{name:"Dismiss notification"}).click();
  await menu.click();
  await page.getByRole("button",{name:"Home",exact:true}).click();
  const conversation = page.getByRole("region",{name:"Conversation"});
  const input = page.getByLabel("Ask Continuum");
  await page.route("**/api/assistant/turn",route=>{
    const {message}=route.request().postDataJSON();
    if(message==="What did I decide about my project architecture?")return route.fulfill({json:{
      answer:"We chose a Go modular monolith.",citations:[{id:"source",title:"Architecture",body:"Go modular monolith.",kind:"decision"}],
      results:[{id:"other",title:"Related architecture notes",body:"Earlier options.",kind:"decision"}],
    }});
    if(message==="I need to work on sift")return route.fulfill({json:{
      answer:"Here is your tracked work.",items:[{title:"Review matching rules",task:taskID}],
    }});
    if(message==="do i have anything on my calendar for this coming week")return route.fulfill({json:{
      answer:"Connect Google Calendar in Settings so I can check your schedule.",connectCalendar:true,
    }});
    if(message==="Show me what's on my calendar next week")return route.fulfill({json:{
      answer:"Here’s what’s on your selected calendars.",
      items:[{title:"Weekly sync",detail:"Mon, Nov 30, 10:00 AM PST",url:"https://calendar.google.com/calendar/event?eid=fixture"}],
    }});
    if(message==="What did we approve for the missing project?")return route.fulfill({json:{
      answer:"I couldn’t find enough evidence to answer that.",status:"unsupported",
    }});
    if(message==="Remind me to check the fixture launch notes")return route.fulfill({json:{
      answer:"Create the task “check the fixture launch notes”?",taskTitle:"check the fixture launch notes",
    }});
    expect(message).toBe("What have you prepared for me?");
    return route.fulfill({json:{answer:"Open your pending reviews.",view:"approvals"}});
  });
  let taskID:string;
  await input.fill("What did I decide about my project architecture?");
  await expect(input).toBeFocused();
  await input.press("Enter");
  await expect(conversation.getByText(/Go modular monolith/).first()).toBeVisible();
  await conversation.getByText("Supporting sources",{exact:true}).click();
  await expect(conversation.locator("details a").first()).toBeVisible();
  await conversation.getByRole("button",{name:"Inspect context"}).click();
  await expect(page.getByRole("complementary",{name:"Context in use"}).getByRole("link",{name:"Architecture",exact:true})).toBeVisible();
  await conversation.getByRole("button",{name:"Hide context"}).click();
  const taskFixture = await page.request.post("/api/tasks",{
    headers:{Origin:new URL(page.url()).origin},
    data:{title:"Review matching rules",project:"Sift"},
  });
  expect(taskFixture.ok()).toBeTruthy();
  taskID=(await taskFixture.json()).id;
  await input.fill("I need to work on sift");
  await input.press("Enter");
  await expect(conversation.getByText("Here is your tracked work.")).toBeVisible();
  await conversation.getByRole("button",{name:"Inspect reply 1 context"}).click();
  const earlierContext=page.getByRole("complementary",{name:"Context in use"});
  await expect(earlierContext.getByRole("heading",{name:"Related / not cited"})).toBeVisible();
  await expect(earlierContext.getByRole("link",{name:"Related architecture notes"})).toBeVisible();
  await expect(earlierContext.getByText("Go modular monolith.",{exact:true})).toBeVisible();
  await conversation.getByRole("button",{name:"Hide context"}).click();

  await expect(conversation.getByText("Review matching rules",{exact:true})).toBeVisible();
  await conversation.getByRole("button",{name:"Open Review matching rules"}).click();
  await expect(page.getByRole("dialog")).toBeVisible();
  await page.keyboard.press("Escape");
  await input.fill("do i have anything on my calendar for this coming week");
  await input.press("Enter");
  await expect(conversation.getByText(/Connect Google Calendar in Settings/)).toBeVisible();
  await expect(conversation.getByRole("button",{name:"Open Connections"})).toBeVisible();
  await input.fill("Show me what's on my calendar next week");
  await input.press("Enter");
  await expect(conversation.getByRole("link",{name:"Weekly sync"})).toHaveAttribute("href","https://calendar.google.com/calendar/event?eid=fixture");
  await expect(conversation.getByText("Mon, Nov 30, 10:00 AM PST")).toBeVisible();
  await expect(input).toBeInViewport();
  if (process.env.CONTINUUM_SCREENSHOTS) await page.screenshot({path:join(process.env.CONTINUUM_SCREENSHOTS,"chat-mobile.png"),animations:"disabled"});
  await input.fill("What did we approve for the missing project?");
  await input.press("Enter");
  await expect(conversation.getByText("I couldn’t find enough evidence to answer that.")).toBeVisible();
  await expect(conversation.locator(".assistant-reply-content > details")).toHaveCount(1);
  await input.fill("Remind me to check the fixture launch notes");
  await input.press("Enter");
  await conversation.getByRole("button",{name:"Create task",exact:true}).click();
  await expect(page.getByRole("dialog",{name:"check the fixture launch notes"})).toBeVisible();
  await page.keyboard.press("Escape");
  const workflow="11111111-2222-4444-8888-999999999999";
  await page.route("**/api/workflows",route=>route.fulfill({json:[{id:workflow,goal:"Review mobile fixture",state:"awaiting_approval"}]}));
  await page.route("**/api/overview",route=>route.fulfill({json:{demo:true,approval:1}}));
  await page.route("**/api/workflows/"+workflow,route=>route.fulfill({json:{
    id:workflow,goal:"Review mobile fixture",state:"awaiting_approval",version:1,expires_at:"2030-01-01T00:00:00Z",evidence:{},
    steps:[{id:"step",tool:"file.create",payload:{file:{displayPath:"work/mobile.md",diff:"+Fixture"}}}],
  }}));
  await page.reload();
  await expect(page.getByRole("heading",{name:"Threads"})).toBeVisible();
  await input.fill("What have you prepared for me?");
  await input.press("Enter");
  await conversation.getByRole("button",{name:"Go to review inbox"}).click();
  const inbox = page.getByRole("region",{name:"Needs your approval"});
  const reviewButton=inbox.getByRole("button",{name:"Review Review mobile fixture"});
  await expect(reviewButton).toBeVisible();
  await expect(inbox).toBeFocused();
  await page.keyboard.press("Tab");
  await expect(reviewButton).toBeFocused();
  await page.keyboard.press("Enter");
  const reviewDialog=page.getByRole("dialog",{name:"Action details"});
  await expect(reviewDialog.getByRole("article",{name:"Action review"})).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(inbox.getByRole("button").first()).toBeFocused();
  expect(await page.evaluate(()=>getComputedStyle(document.body).backgroundColor)).toBe("rgb(14, 15, 17)");
  expect(await page.evaluate(()=>document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);

});

test("prepared workflow and recovery surfaces share one exact review", async ({page, context}) => {
  if (process.env.CONTINUUM_SCREENSHOTS) await page.setViewportSize({width:1280,height:900});
  await page.goto("/");
  await page.getByLabel("Email address").fill("review-"+Date.now()+"@example.test");
  await page.getByLabel("Password").fill("A synthetic review passphrase");
  await page.getByRole("button",{name:"Create account",exact:true}).click();
  await expect(page.getByLabel("Ask Continuum")).toBeVisible();
  const id = "11111111-2222-4444-8888-999999999999";
  const hash = "fixture-plan-hash";
  let state = "awaiting_approval";
  let recoveries = 0;
  const steps = [
    {id:"calendar-step",workflow_step:1,workflow_retries:0,tool:"calendar.create",account:"workspace@example.test",state:"approval",
      payload:{calendar:"primary",timezone:"America/Los_Angeles",title:"Work on Atlas review",start:"2026-11-27T10:00:00-08:00",end:"2026-11-27T10:30:00-08:00"}},
    {id:"gmail-step",workflow_step:2,workflow_retries:0,tool:"email.draft",account:"workspace@example.test",state:"approval",
      payload:{to:"teammate@example.test",subject:"Re: Atlas review",body:"Hi,\n\nThanks for your message.\n"}},
  ];
  await context.route("**/api/workflows", route=>route.fulfill({json:[
    {id,goal:"Reserve time and prepare a reply for Atlas",state,task:"atlas-task",automatic:true,created_at:new Date().toISOString()},
    {id:"expired-ack",title:"Draft a reply for Atlas",goal:"Prepare an acknowledgment whose authorization window has elapsed.",state:"expired",activity_group:"history"},
    {id:"running-work",title:"Review Atlas docs",goal:"Internal fixture instructions for checking the project documents.",state:"running",activity_group:"running"},
  ]}));
  await page.route("**/api/workflows/"+id, route=>route.fulfill({json:{
    id,state,plan_hash:hash,version:1,goal:"Reserve time and prepare a reply for Atlas",expires_at:new Date(Date.now()+86400000).toISOString(),
    evidence:{reason:"A confirmed review request is due soon.",sourceTitle:"Atlas review request"},steps,
  }}));
  await page.route("**/api/workflows/"+id+"/approve",async route=>{
    expect(route.request().postDataJSON()).toEqual({hash,version:1});
    state = "waiting";
    steps[0].state="uncertain";
    await route.fulfill({json:true});
  });
  await page.route("**/api/workflows/"+id+"/reconcile",async route=>{
    expect(route.request().postDataJSON()).toEqual({hash,version:1});
    recoveries++;
    state="completed";
    steps.forEach(step=>step.state="verified");
    await route.fulfill({json:true});
  });
  await context.route("**/api/proactive/briefing",route=>route.fulfill({json:{
    enabled:true,mode:"prepare",lastScan:new Date().toISOString(),suggestions:[
      {id:"deadline",title:"Send the Atlas review by Monday",reason:"task_due",provider:"tasks",classification:"confirmed",confidence:100,task:"atlas-task",workflow:id},
      {id:"blocker",title:"Confirm launch dependencies",reason:"task_blocked",provider:"tasks",classification:"confirmed",confidence:100},
    ],
  }}));

  await page.reload();
  const inbox = page.getByRole("region",{name:"Needs your approval"});
  const review = inbox.getByRole("button",{name:"Review Reserve time and prepare a reply for Atlas"});
  await expect(page.getByText("Send the Atlas review by Monday")).toHaveCount(0);
  await expect(review).toHaveCount(1);
  if (process.env.CONTINUUM_SCREENSHOTS) {
    await expect(page.getByText("Monitoring active")).toBeVisible();
    await page.screenshot({path:join(process.env.CONTINUUM_SCREENSHOTS,"home.png"),fullPage:true,animations:"disabled"});
    const mobile = await context.newPage();
    await mobile.setViewportSize({width:390,height:844});
    await mobile.goto("/");
    await expect(mobile.getByText("Monitoring active")).toBeVisible();
    await expect(mobile.getByRole("button",{name:"Review Reserve time and prepare a reply for Atlas"})).toBeVisible();
    await mobile.screenshot({path:join(process.env.CONTINUUM_SCREENSHOTS,"home-mobile.png"),animations:"disabled"});
    await mobile.close();
  }
  const reviewStart = performance.now();
  await review.click();
  const dialog = page.getByRole("article",{name:"Action review"});
  await expect(dialog.getByText("teammate@example.test",{exact:true})).toBeVisible();
  await expect(dialog.locator('time[datetime="2026-11-27T10:00:00-08:00"]')).toBeVisible();
  const reviewMs = Math.round(performance.now()-reviewStart);
  const evidenceStart=performance.now();
  await dialog.getByText("Supporting sources",{exact:true}).click();
  await expect(dialog.getByText("A confirmed review request is due soon.")).toBeVisible();
  console.info("review_open_ms=%d evidence_open_ms=%d", reviewMs,Math.round(performance.now()-evidenceStart));
  if (process.env.CONTINUUM_SCREENSHOTS) {
    await page.screenshot({path:join(process.env.CONTINUUM_SCREENSHOTS,"workflow-review.png"),animations:"disabled"});
  }
  await dialog.getByRole("button",{name:"Approve",exact:true}).click();
  await expect(dialog.getByRole("button",{name:"Check calendar outcome"})).toBeVisible();
  await expect(dialog.getByRole("status")).toHaveText("Awaiting check");
  await page.getByRole("dialog",{name:"Action details"}).getByRole("button",{name:"Close",exact:true}).click();
  await page.getByRole("button",{name:"Agents",exact:true}).click();
  const attention=page.getByRole("region",{name:"Needs your attention"});
  await expect(attention.getByText("Draft a reply for Atlas")).toHaveCount(0);
  await expect(page.getByRole("region",{name:"Recent activity"}).getByText("Draft a reply for Atlas")).toBeVisible();
  await expect(page.getByRole("region",{name:"In progress"}).getByText("Review Atlas docs")).toBeVisible();
  await expect(page.getByText("Internal fixture instructions for checking the project documents.",{exact:true})).toHaveCount(0);
  await attention.getByRole("button",{name:"Review Reserve time and prepare a reply for Atlas"}).click();
  await dialog.getByRole("button",{name:"Check calendar outcome"}).click();
  await expect(dialog.getByRole("status")).toHaveText("Complete");
  await page.getByRole("button",{name:/Back to Runs/}).click();
  await expect(page.getByRole("region",{name:"Recent activity"}).getByText("Reserve time and prepare a reply for Atlas").first()).toBeVisible();
  expect(recoveries).toBe(1);
  if (process.env.CONTINUUM_SCREENSHOTS) await page.screenshot({path:join(process.env.CONTINUUM_SCREENSHOTS,"activity.png"),fullPage:true,animations:"disabled"});
  await page.getByRole("button",{name:"Settings",exact:true}).click();
  await page.getByRole("link",{name:"Advanced",exact:true}).click();
  await page.getByRole("button",{name:"Diagnostics and audit log",exact:true}).click();
  await expect(page.getByText("Diagnostics",{exact:true})).toBeVisible();
  await page.getByRole("button",{name:"Hide diagnostics and audit log",exact:true}).click();
  if (process.env.CONTINUUM_SCREENSHOTS) {
    await page.evaluate(()=>window.scrollTo(0,0));
    await page.screenshot({path:join(process.env.CONTINUUM_SCREENSHOTS,"settings.png"),animations:"disabled"});
  }
  await page.getByRole("button",{name:"Home",exact:true}).click();
  await page.route("**/api/assistant/turn", route=>route.fulfill({status:503,json:{error:"Memory service unavailable"}}));
  await page.getByLabel("Ask Continuum").fill("Where was the launch decision recorded?");
  await page.getByLabel("Ask Continuum").press("Enter");
  await expect(page.getByRole("region",{name:"Conversation"}).getByRole("alert")).toContainText("Memory service unavailable");
});

test("Home sends natural follow-ups and replaces a pending review without approving it",async ({page})=>{
  await page.goto("/");
  await page.getByLabel("Email address").fill("home-revision-"+Date.now()+"@example.test");
  await page.getByLabel("Password").fill("Synthetic plan revision passphrase");
  await page.getByRole("button",{name:"Create account",exact:true}).click();
  const initial="Put the reed count in the field log and hold 25 minutes for a second survey.";
  const correction="Actually there were fourteen reeds. Leave the timing where it is.";
  const first="11111111-2222-4444-8888-999999999999";
  const revised="22222222-3333-4444-8888-999999999999";
  let approved=0;
  let checklistAttempts=0;
  await page.route("**/api/assistant/turn",route=>{
    const body=route.request().postDataJSON();
    if(body.message===initial) {
      expect(body.history).toBeUndefined();
      return route.fulfill({json:{workflow:first,answer:"I prepared this for your review."}});
    }
    if(body.message==="Update the project checklist.") {
      return route.fulfill({json:{turnId:42,question:true,answer:"Which checklist should I update?"}});
    }
    if(body.message==="2") {
      expect(body.replyTo).toBe(42);
      expect(body.history).toBeUndefined();
      checklistAttempts++;
      return checklistAttempts===1
        ?route.fulfill({status:503,json:{error:"Temporarily unavailable"}})
        :route.fulfill({json:{answer:"The second checklist was selected."}});
    }
    expect(body.message).toBe(correction);
    expect(body.workflow).toBe(first);
    expect(body.history).toBeUndefined();
    return route.fulfill({json:{workflow:revised,replaces:first,answer:"I prepared this for your review."}});
  });
  for (const [id,version,count] of [[first,1,12],[revised,2,14]] as const) {
    await page.route("**/api/workflows/"+id,route=>route.fulfill({json:{
      id,state:approved?"completed":"awaiting_approval",goal:initial,version,plan_hash:"fixture-"+version,
      expires_at:"2030-01-01T00:00:00Z",evidence:{},
      steps:[
        {id:"file",workflow_step:1,tool:"file.edit",state:approved?"verified":"approval",
          payload:{body:"Reeds: "+count,file:{displayPath:"work/field-log.md",diff:"+Reeds: "+count}}},
        {id:"event",workflow_step:2,tool:"calendar.create",state:approved?"verified":"approval",
          payload:{title:"Second survey",calendar:"primary",start:"2030-04-01T16:00:00Z",end:"2030-04-01T16:25:00Z",timezone:"UTC"}},
      ],
    }}));
  }
  await page.route("**/api/workflows/*/approve",route=>{
    expect(route.request().url()).toContain(revised);
    expect(route.request().postDataJSON()).toEqual({hash:"fixture-2",version:2});
    approved++;
    return route.fulfill({json:true});
  });
  const ask=page.getByLabel("Ask Continuum");
  const submit=async(message:string)=>{await ask.fill(message);await ask.press("Enter");};
  await submit(initial);
  await expect(page.getByRole("button",{name:"Approve",exact:true})).toBeVisible();
  await page.getByRole("button",{name:"Revise",exact:true}).click();
  await expect(ask).toBeFocused();
  await expect(ask).toHaveAttribute("placeholder","Describe how to change this proposal…");
  await submit(correction);
  await expect(page.getByText("This proposal was replaced.")).toBeVisible();
  await expect(page.getByRole("button",{name:"Approve",exact:true})).toHaveCount(0);
  const review=page.getByRole("article",{name:"Action review"});
  await expect(review.getByText("Second survey",{exact:true})).toBeVisible();
  await expect(review.getByText(/Reeds: 14/).first()).toBeVisible();
  expect(approved).toBe(0);
  await review.getByRole("button",{name:"Approve version 2"}).click();
  await expect(review.getByRole("status").first()).toHaveText("Complete");
  await expect(page.getByText("I prepared this for your review.")).toHaveCount(0);
  expect(approved).toBe(1);
  await submit("Update the project checklist.");
  await expect(page.getByText("Which checklist should I update?")).toBeVisible();
  await submit("2");
  await expect(page.getByRole("region",{name:"Conversation"}).getByRole("alert")).toContainText("Temporarily unavailable");
  await submit("2");
  await expect(page.getByText("The second checklist was selected.")).toBeVisible();
  expect(checklistAttempts).toBe(2);
});

test("Memory displays the exact cloud request before consenting",async ({page})=>{
  await page.goto("/");
  await page.getByLabel("Email address").fill("memory-consent-"+Date.now()+"@example.test");
  await page.getByLabel("Password").fill("Synthetic inference policy passphrase");
  await page.getByRole("button",{name:"Create account",exact:true}).click();
  await page.getByRole("button",{name:"Memory",exact:true}).click();
  const question="What is the survey launch plan?";
  const local={answer:"Saved local evidence",status:"supported",citations:[],results:[],context:{}};
  const requests:(string|undefined)[]=[];
  await page.route("**/api/memory/search",route=>{
    const {cloudApproval,question:asked}=route.request().postDataJSON();
    expect(asked).toBe(question);
    requests.push(cloudApproval);
    if(cloudApproval==="updated-review")return route.fulfill({json:{...local,answer:"Reviewed synthesis"}});
    return route.fulfill({json:{...local,cloudDisclosure:{
      endpoint:"https://fixture.example.test/chat",payload:cloudApproval?"Revised survey date":"Original survey date",
      token:cloudApproval?"updated-review":"first-review",
    }}});
  });
  await page.getByLabel("Ask your memory").fill(question);
  await page.getByRole("button",{name:"Search",exact:true}).click();
  const review=page.getByRole("region",{name:"Cloud disclosure review"});
  await expect(review.getByText("Original survey date")).toBeVisible();
  expect(requests).toEqual([undefined]);
  await review.getByRole("button",{name:"Approve this request"}).click();
  await expect(review.getByText("Revised survey date")).toBeVisible();
  expect(requests).toEqual([undefined,"first-review"]);
  await review.getByRole("button",{name:"Approve this request"}).click();
  await expect(page.getByText("Reviewed synthesis")).toBeVisible();
  await expect(review).toHaveCount(0);
  expect(requests).toEqual([undefined,"first-review","updated-review"]);
});

test("Memory drops delayed cloud previews after changing projects",async ({page})=>{
  const first="11111111-1111-4111-8111-111111111111",second="22222222-2222-4222-8222-222222222222";
  const projects=[{id:first,name:"First fixture"},{id:second,name:"Second fixture"}];
  await page.route(/\/api\/projects(?:\?.*)?$/,route=>route.fulfill({json:projects}));
  await page.route(/\/api\/projects\/[a-f0-9-]+(?:\?.*)?$/,route=>route.fulfill({json:{
    name:route.request().url().includes(second)?"Second fixture":"First fixture",events:[],tasks:[],relationships:[],decisions:[],activities:[],
  }}));
  let release!:()=>void;
  const delayed=new Promise<void>(resolve=>{release=resolve;});
  await page.route("**/api/memory/search",async route=>{
    await delayed;
    await route.fulfill({json:{answer:"Old project answer",status:"supported",context:{},citations:[],results:[],cloudDisclosure:{
      endpoint:"https://fixture.example.test/chat",payload:"Old project excerpts",token:"old-review",
    }}});
  });
  await page.goto("/?view=memory&project="+first);
  await page.getByLabel("Email address").fill("memory-switch-"+Date.now()+"@example.test");
  await page.getByLabel("Password").fill("Synthetic project switch passphrase");
  await page.getByRole("button",{name:"Create account",exact:true}).click();
  await expect(page.getByText("Searching First fixture")).toBeVisible();
  await page.getByLabel("Ask your memory").fill("What is the launch plan?");
  const request=page.waitForRequest("**/api/memory/search");
  await page.getByRole("button",{name:"Search",exact:true}).click();
  await request;
  await page.getByRole("button",{name:"Change project"}).click();
  await page.getByRole("region",{name:"Project memory"}).getByRole("button",{name:"Second fixture",exact:true}).click();
  await expect(page.getByText("Searching Second fixture")).toBeVisible();
  const response=page.waitForResponse("**/api/memory/search");
  release();
  await (await response).finished();
  await expect(page.getByLabel("Ask your memory")).toHaveValue("What is the launch plan?");
  await expect(page.getByRole("region",{name:"Cloud disclosure review"})).toHaveCount(0);
  await expect(page.getByText("Old project answer")).toHaveCount(0);
});

test("Home asks before each hosted call and allows local continuation",async ({page})=>{
  await page.route("**/api/settings",async route=>{
    const response=await route.fetch();
    if(!response.ok()) return route.fulfill({response});
    return route.fulfill({response,json:{...await response.json(),inference:"cloud"}});
  });
  const requests:{hosted:boolean;cloudApproval?:string;continuation?:string}[]=[];
  await page.route("**/api/assistant/turn",route=>{
    const request=route.request().postDataJSON();
    requests.push(request);
    if(!request.hosted) return route.fulfill({json:{answer:"Local answer"}});
    const next=request.cloudApproval==="first";
    return route.fulfill({json:{continuation:next?"second-state":"first-state",cloudDisclosure:{
      endpoint:"https://fixture.example.test/chat",payload:next?"Fresh observation":"Original Home request",token:next?"second":"first",
    }}});
  });
  await page.goto("/");
  await page.getByLabel("Email address").fill("home-cloud-"+Date.now()+"@example.test");
  await page.getByLabel("Password").fill("Synthetic hosted Home passphrase");
  await page.getByRole("button",{name:"Create account",exact:true}).click();
  const hosted=page.getByRole("checkbox",{name:"Use hosted reasoning for this request"});
  await expect(hosted).not.toBeChecked();
  await hosted.check();
  await page.getByLabel("Ask Continuum").fill("Find the current observation.");
  await page.getByRole("button",{name:"Ask",exact:true}).click();
  const review=page.getByRole("region",{name:"Home cloud disclosure review"});
  await expect(review.getByText("Original Home request",{exact:true})).toBeVisible();
  await expect(review).toBeFocused();
  expect(requests.map(r=>r.cloudApproval)).toEqual([undefined]);
  await review.getByRole("button",{name:"Approve this request"}).click();
  await expect(review.getByText("Fresh observation",{exact:true})).toBeVisible();
  expect(requests.map(r=>r.continuation)).toEqual([undefined,"first-state"]);
  await review.getByRole("button",{name:"Continue locally"}).click();
  await expect(page.getByText("Local answer",{exact:true})).toBeVisible();
  expect(requests.map(r=>[r.hosted,r.cloudApproval])).toEqual([[true,undefined],[true,"first"],[false,undefined]]);
  await expect(hosted).not.toBeChecked();
});

test("Approval policy picker and persisted turns survive reload and clear from Threads",async ({page})=>{
  let currentPolicy:"ask"|"local"|"full" = "ask";
  let savedTurns = [{id:1,question:"Saved prior question",reply:{answer:"Saved prior answer"}}];
  await page.route("**/api/settings",route=>route.fulfill({json:{inference:"ollama",approvalPolicy:currentPolicy,timezone:"UTC"}}));
  await page.route("**/api/settings/approval",route=>{
    const body = route.request().postDataJSON();
    currentPolicy = body.approvalPolicy;
    return route.fulfill({json:{inference:"ollama",approvalPolicy:currentPolicy,timezone:"UTC"}});
  });
  const thread="159172ac-78c5-4ef3-9ac7-39e305892cb1";
  await page.route("**/api/assistant/threads",route=>route.fulfill({json:[{id:thread,title:"Saved conversation",turn_count:savedTurns.length}]}));
  await page.route("**/api/assistant/turns?thread="+thread,route=>{
    if (route.request().method() === "DELETE") {
      savedTurns = [];
      return route.fulfill({json:true});
    }
    return route.fulfill({json:savedTurns});
  });
  await page.goto("/");
  await page.getByLabel("Email address").fill("home-persist-"+Date.now()+"@example.test");
  await page.getByLabel("Password").fill("Synthetic persistence passphrase");
  await page.getByRole("button",{name:"Create account",exact:true}).click();

  await page.getByRole("button",{name:"Threads",exact:true}).click();
  await expect(page.getByText("Saved prior question")).toBeVisible();
  await expect(page.getByText("Saved prior answer")).toBeVisible();
  await page.reload();
  await expect(page.getByText("Saved prior answer")).toBeVisible();
  const picker = page.getByLabel("Approval mode");
  await expect(picker).toContainText("Ask first");
  await picker.click();
  await page.getByRole("radio",{name:"Full approval (include external)"}).click();
  await expect(picker).toContainText("Full approval");
  await expect(page.getByText(/25\/day external limit/)).toBeVisible();

  await page.getByRole("button",{name:"Clear conversation"}).click();
  await expect(page.getByRole("heading",{name:"What are we working on?"})).toBeVisible();
  await expect(page.getByText("Saved prior answer")).toHaveCount(0);
});


test("Command search keeps the query out of the URL and Home explains offline mode",async ({page,context})=>{
  await page.goto("/");
  await page.getByLabel("Email address").fill("commands-"+Date.now()+"@example.test");
  await page.getByLabel("Password").fill("Synthetic command passphrase");
  await page.getByRole("button",{name:"Create account",exact:true}).click();
  await expect(page.getByRole("button",{name:/Search or jump to/})).toBeVisible();
  const preference=await page.request.post("/api/memory",{
    headers:{Origin:new URL(page.url()).origin},data:{statement:"Prefer short meeting briefs"},
  });
  expect(preference.ok()).toBeTruthy();
  await page.keyboard.press("Control+k");
  const command=page.getByRole("dialog",{name:"Search or jump to"});
  await expect(command.getByRole("combobox")).toBeFocused();
  await command.getByRole("combobox").fill("Private launch note");
  await command.getByRole("combobox").press("ArrowDown");
  await command.getByRole("combobox").press("Enter");
  await expect(page.getByRole("heading",{name:"Memory",exact:true})).toBeVisible();
  await expect(page.getByLabel("Ask your memory")).toHaveValue("Private launch note");
  expect(page.url()).not.toContain("Private");
  const record=page.getByRole("button",{name:/Prefer short meeting briefs/});
  await record.click();
  const inspector=page.getByRole("region",{name:"Selected memory"});
  await expect(inspector).toBeFocused();
  await inspector.getByRole("button",{name:"Close details"}).click();
  await expect(record).toBeFocused();
  await page.getByRole("button",{name:"Home",exact:true}).click();
  await expect(page.getByLabel("Approval mode")).toBeEnabled();
  await context.setOffline(true);
  await expect(page.getByText("Offline · New requests and live updates are unavailable.")).toBeVisible();
  await page.getByLabel("Ask Continuum").fill("Where is the launch note?");
  await expect(page.getByRole("button",{name:"Ask",exact:true})).toBeDisabled();
  await context.setOffline(false);
  await expect(page.getByRole("button",{name:"Ask",exact:true})).toBeEnabled();
  await page.getByRole("button",{name:"Full briefing"}).click();
  await expect(page.getByRole("heading",{name:"Prepare",exact:true})).toBeVisible();
  await page.getByRole("button",{name:"Set up assistance"}).click();
  await expect(page.getByRole("heading",{name:"Proactive assistance",exact:true})).toBeVisible();
});

test("Threads save independent conversations and clear only the selected one", async ({page})=>{
  await page.goto("/");
  await page.getByLabel("Email address").fill("thread-"+Date.now()+"@example.test");
  await page.getByLabel("Password").fill("Synthetic thread persistence passphrase");
  await page.getByRole("button",{name:"Create account",exact:true}).click();

  const input=page.getByLabel("Ask Continuum");
  const first="My first separate conversation";
  const second="A different conversation";
  await input.fill(first);
  await page.getByRole("button",{name:"Ask",exact:true}).click();
  await expect(page).toHaveURL(/thread=[a-f0-9-]{36}/);
  const firstURL=page.url();
  await page.getByRole("button",{name:"New thread",exact:true}).click();
  await expect(page.getByText(first,{exact:true})).toHaveCount(0);
  await input.fill(second);
  await page.getByRole("button",{name:"Ask",exact:true}).click();
  await expect(page).toHaveURL(/thread=[a-f0-9-]{36}/);
  expect(page.url()).not.toBe(firstURL);
  await expect(page.getByText(first,{exact:true})).toHaveCount(0);
  await page.getByRole("button",{name:"Clear conversation",exact:true}).click();
  await page.getByRole("button",{name:"Recent threads",exact:true}).click();
  await page.getByRole("button",{name:new RegExp(first)}).click();
  await expect(page).toHaveURL(firstURL);
  await expect(page.getByRole("listitem").filter({hasText:first})).toBeVisible();
  await expect(page.getByText(second,{exact:true})).toHaveCount(0);
});

test("Home Retry preserves requestId after a dropped submission response", async ({page})=>{
  const threadId="11111111-1111-4111-8111-111111111111";
  const requestIds:string[]=[];
  let attempts=0;
  await page.route("**/api/**",async route=>{
    const url=new URL(route.request().url());
    if(url.pathname==="/api/me")return route.fulfill({json:{id:"fixture-owner",email:"retry@example.test"}});
    if(url.pathname==="/api/assistant/turn"){
      const body=route.request().postDataJSON() as {requestId?:string};
      if(body.requestId)requestIds.push(body.requestId);
      attempts++;
      if(attempts===1)return route.fulfill({status:503,json:{error:"Temporary connection error"}});
      return route.fulfill({json:{answer:"Recovered answer",turnId:1,thread:{id:threadId,title:"Retry test"}}});
    }
    return route.fulfill({json:url.pathname==="/api/overview"?{hasSources:true}:[]});
  });
  await page.goto("/");
  await page.getByLabel("Ask Continuum").fill("Check status");
  await page.getByRole("button",{name:"Ask",exact:true}).click();
  await expect(page.getByRole("alert")).toContainText("Temporary connection error");
  await page.getByRole("button",{name:"Retry",exact:true}).click();
  await expect(page.getByText("Recovered answer",{exact:true})).toBeVisible();
  expect(requestIds.length).toBe(2);
  expect(requestIds[0]).toBe(requestIds[1]);
});
