import { expect, test } from "@playwright/test";
import { join } from "node:path";

test.afterEach(async ({page, baseURL}) => {
  await page.request.delete("/api/me",{headers:{Origin:new URL(baseURL!).origin},data:{confirmation:"DELETE"}});
});

test("Home answers questions, reviews a personal task, and works by keyboard on mobile", async ({page}) => {
  await page.setViewportSize({width:390,height:844});
  await page.goto("/");
  await page.getByLabel("Email address").fill("assistant-"+Date.now()+"@example.test");
  await page.getByLabel("Password").fill("A synthetic assistant passphrase");
  await page.getByRole("button",{name:"Create account",exact:true}).click();
  const nav = page.getByRole("navigation",{name:"Main navigation"});
  await expect(nav.getByRole("button")).toHaveText(["Home","Activity","Memory","Settings"]);
  await page.getByRole("button",{name:"Settings",exact:true}).click();
  await page.getByRole("link",{name:"Connections and data",exact:true}).click();
  await page.getByRole("button",{name:"Load demo workspace"}).click();
  await expect(page.getByText("Demo workspace",{exact:true})).toBeVisible();
  await page.getByRole("button",{name:"Dismiss notification"}).click();
  await page.getByRole("button",{name:"Home",exact:true}).click();
  const conversation = page.getByRole("region",{name:"Conversation"});
  const input = conversation.getByLabel("Ask Continuum");
  await input.fill("What did I decide about my project architecture?");
  await expect(input).toBeFocused();
  await input.press("Enter");
  await expect(conversation.getByText(/Go modular monolith/).first()).toBeVisible();
  await conversation.getByText("Supporting sources",{exact:true}).click();
  await expect(conversation.locator("details a").first()).toBeVisible();
  const taskFixture = await page.request.post("/api/tasks",{
    headers:{Origin:new URL(page.url()).origin},
    data:{title:"Review matching rules",project:"Sift"},
  });
  expect(taskFixture.ok()).toBeTruthy();
  await input.fill("I need to work on sift");
  await input.press("Enter");
  await expect(conversation.getByText("Review matching rules",{exact:true})).toBeVisible();
  await conversation.getByRole("button",{name:"Open Review matching rules"}).click();
  await expect(page.getByRole("dialog")).toBeVisible();
  await page.keyboard.press("Escape");
  await input.fill("do i have anything on my calendar for this coming week");
  await input.press("Enter");
  await expect(conversation.getByText(/Connect Google Calendar in Settings/)).toBeVisible();
  await expect(conversation.getByRole("button",{name:"Open Connections"})).toBeVisible();
  await page.route("**/api/memory/search", route=>route.fulfill({json:{
    answer:"Here’s what’s on your selected calendars for Nov 30–Dec 6, 2026.",
    items:[{title:"Weekly sync",detail:"Mon, Nov 30, 10:00 AM PST",url:"https://calendar.google.com/calendar/event?eid=fixture"}],
  }}));
  await input.fill("Show me what's on my calendar next week");
  await input.press("Enter");
  await expect(conversation.getByRole("link",{name:"Weekly sync"})).toHaveAttribute("href","https://calendar.google.com/calendar/event?eid=fixture");
  await expect(conversation.getByText("Mon, Nov 30, 10:00 AM PST")).toBeVisible();
  await expect(input).toBeInViewport();
  if (process.env.CONTINUUM_SCREENSHOTS) await page.screenshot({path:join(process.env.CONTINUUM_SCREENSHOTS,"chat-mobile.png"),animations:"disabled"});
  await page.unroute("**/api/memory/search");
  await page.route("**/api/memory/search", route=>route.fulfill({json:{
    answer:"I couldn’t find enough evidence to answer that.",status:"unsupported",
    results:[{id:"fixture",title:" ",body:"",kind:"issue"}],
  }}));
  await input.fill("What did we approve for the missing project?");
  await input.press("Enter");
  await expect(conversation.getByText("I couldn’t find enough evidence to answer that.")).toBeVisible();
  await expect(conversation.locator("details")).toHaveCount(1);
  await page.unroute("**/api/memory/search");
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
  await expect(page.getByRole("button",{name:"Review Review mobile fixture"})).toBeVisible();
  await input.fill("What have you prepared for me?");
  await input.press("Enter");
  await conversation.getByRole("button",{name:"Go to review inbox"}).click();
  const inbox = page.getByRole("region",{name:"Needs your approval"});
  await expect(inbox).toBeFocused();
  await conversation.getByRole("button",{name:/^Approvals/}).click();
  await expect(inbox).toBeFocused();
  await page.keyboard.press("Tab");
  await expect(inbox.getByRole("button").first()).toBeFocused();
  await page.keyboard.press("Enter");
  await expect(inbox.getByRole("article",{name:"Action review"})).toBeVisible();
  await inbox.getByRole("button",{name:/^Close /}).first().click();
  await expect(inbox.getByRole("article",{name:"Action review"})).toHaveCount(0);
  expect(await nav.getByRole("button",{name:"Home"}).evaluate(el=>el.getBoundingClientRect().height)).toBeGreaterThanOrEqual(44);
  expect(await page.evaluate(()=>getComputedStyle(document.body).backgroundColor)).toBe("rgb(21, 23, 27)");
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
  await dialog.getByText("Supporting evidence",{exact:true}).click();
  await expect(dialog.getByText("A confirmed review request is due soon.")).toBeVisible();
  console.info("review_open_ms=%d evidence_open_ms=%d", reviewMs,Math.round(performance.now()-evidenceStart));
  if (process.env.CONTINUUM_SCREENSHOTS) {
    await page.screenshot({path:join(process.env.CONTINUUM_SCREENSHOTS,"workflow-review.png"),animations:"disabled"});
  }
  await dialog.getByRole("button",{name:"Approve version 1"}).click();
  await expect(dialog.getByRole("button",{name:"Check calendar outcome"})).toBeVisible();
  await expect(dialog.getByRole("status")).toHaveText("Awaiting check");
  await page.getByRole("button",{name:"Activity",exact:true}).click();
  const attention=page.getByRole("region",{name:"Needs your attention"});
  await expect(attention.getByText("Draft a reply for Atlas")).toHaveCount(0);
  await expect(page.getByRole("region",{name:"Recent activity"}).getByText("Draft a reply for Atlas")).toBeVisible();
  await expect(page.getByRole("region",{name:"In progress"}).getByText("Review Atlas docs")).toBeVisible();
  await expect(page.getByText("Internal fixture instructions for checking the project documents.",{exact:true})).toHaveCount(0);
  await attention.getByRole("button",{name:"Review Reserve time and prepare a reply for Atlas"}).click();
  await dialog.getByRole("button",{name:"Check calendar outcome"}).click();
  await expect(dialog.getByRole("status")).toHaveText("Complete");
  await page.getByRole("dialog",{name:"Action details"}).getByRole("button",{name:"Close",exact:true}).click();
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
  await page.route("**/api/memory/search", route=>route.fulfill({status:503,json:{error:"Memory service unavailable"}}));
  await page.getByLabel("Ask Continuum").fill("Where was the launch decision recorded?");
  await page.getByLabel("Ask Continuum").press("Enter");
  await expect(page.getByRole("region",{name:"Conversation"}).getByRole("alert")).toContainText("Memory service unavailable");
});

test("Home stages exact proposals without an intermediate form",async ({page})=>{
  await page.goto("/");
  await page.getByLabel("Email address").fill("routing-"+Date.now()+"@example.test");
  await page.getByLabel("Password").fill("Synthetic workspace routing passphrase");
  await page.getByRole("button",{name:"Create account",exact:true}).click();
  const ask = page.getByLabel("Ask Continuum");
  const submit = async (text:string) => {await ask.fill(text);await ask.press("Enter");};
  const writes:string[]=[];
  let classifierCalls=0;
  page.on("request",request=>{
    if(request.method()!=="POST")return;
    const path=new URL(request.url()).pathname;
    if(path==="/api/assistant/route")classifierCalls++;
    if(path==="/api/workflows"||path.startsWith("/api/runs"))writes.push(path);
  });

  const workflow="11111111-2222-4444-8888-999999999999";
  await page.route("**/api/workflows",route=>{
    if(route.request().method()!=="POST")return route.fallback();
    expect(route.request().postDataJSON()).toEqual({goal:"Create file work/launch.md",
      steps:[{tool:"file.create",payload:{file:{path:"work/launch.md"},body:"# Launch notes"}}]});
    return route.fulfill({json:{id:workflow}});
  });
  await page.route("**/api/workflows/"+workflow,route=>route.fulfill({json:{
    id:workflow,state:"awaiting_approval",plan_hash:"workflow-approval-hash",version:1,
    goal:"Create file work/launch.md",expires_at:"2030-01-01T00:00:00Z",evidence:{},
    steps:[{id:"file-step",workflow_step:1,tool:"file.create",payload:{file:{path:"work/launch.md",displayPath:"work/launch.md",diff:"+# Launch notes"}}}],
  }}));
  await submit("Create file work/launch.md:\n# Launch notes");
  const file=page.getByRole("article",{name:"Action review"}).filter({hasText:"Create file work/launch.md"});
  await expect(file.getByText("+# Launch notes",{exact:true})).toBeVisible();
  await expect(file.getByRole("button",{name:"Approve version 1"})).toBeVisible();
  expect(writes).toEqual(["/api/workflows"]);
  await page.keyboard.press("Escape");

  const run="22222222-3333-4444-8888-999999999999";
  const prompt="Ask Codex to review the repository for test coverage";
  const payload={repository:"example/atlas",prompt,intent:"review",agent:"codex"};
  await page.route("**/api/runs",route=>{
    if(route.request().method()!=="POST"||route.request().postDataJSON().tool!=="coding.run")return route.fallback();
    expect(route.request().postDataJSON()).toEqual({tool:"coding.run",payload});
    return route.fulfill({json:{id:run}});
  });
  await page.route("**/api/runs/"+run,route=>route.fulfill({json:{
    id:run,tool:"coding.run",state:"approval",payload_hash:"coding-approval-hash",payload,
    execute_until:"2030-01-01T00:00:00Z",created_at:"2026-11-27T00:00:00Z",
  }}));
  await submit(prompt);
  await expect(page.getByText(/Which repository/)).toBeVisible();
  expect(writes).toEqual(["/api/workflows"]);
  await submit("https://github.com/example/atlas");
  const coding=page.getByRole("region",{name:"Conversation"}).getByRole("article",{name:"Action review"}).last();
  await expect(coding.getByText("example/atlas",{exact:true})).toBeVisible();
  await expect(coding.getByText("review",{exact:true})).toBeVisible();
  await expect(coding.getByRole("button",{name:"Approve version 1"})).toBeVisible();
  expect(writes).toEqual(["/api/workflows","/api/runs"]);
  await page.keyboard.press("Escape");

  await submit("Show coding sessions");
  await page.getByRole("button",{name:"Open coding sessions"}).click();
  await expect(page.getByRole("heading",{name:"Coding sessions"})).toBeVisible();
  await page.getByRole("navigation").getByRole("button",{name:"Home"}).click();
  await submit("Send an email to launch@example.test");
  await expect(page.getByText("What’s the subject?",{exact:false})).toBeVisible();
  await submit("Launch review");
  await expect(page.getByText(/What should the message say/)).toBeVisible();
  await submit("Could you review the launch notes?");
  await expect(page.getByText("Connect the required account",{exact:true})).toBeVisible();
  await page.getByRole("button",{name:"Open Connections",exact:true}).click();
  await expect(page.getByRole("heading",{name:"Connections",exact:true})).toBeVisible();
  expect(classifierCalls).toBe(0);
  const explicitWrites=[...writes];

  await page.route("**/api/assistant/route",route=>route.fulfill({json:{action:"memory"}}));
  await page.route("**/api/memory/search",route=>route.fulfill({json:{answer:"The repository uses a Go worker."}}));
  await page.getByRole("navigation").getByRole("button",{name:"Home"}).click();
  await submit("Review the repository history");
  await expect(page.getByText("The repository uses a Go worker.",{exact:true})).toBeVisible();
  expect(classifierCalls).toBe(1);
  expect(writes).toEqual(explicitWrites);
});

test("Home routes a project checklist and scheduling request directly to review",async ({page})=>{
  await page.goto("/");
  await page.getByLabel("Email address").fill("project-review-"+Date.now()+"@example.test");
  await page.getByLabel("Password").fill("Synthetic project planning passphrase");
  await page.getByRole("button",{name:"Create account",exact:true}).click();
  const prompt="Review unfinished work on Atlas, use previous conversations and local documents, update the checklist, and schedule time to finish it.";
  const id="a1111111-2222-4444-8888-999999999999";
  let approved=false;
  await page.route("**/api/workflows",route=>{
    if(route.request().method()==="GET")return route.fulfill({json:approved?[{id,goal:prompt,state:"completed"}]:[]});
    const request=route.request().postDataJSON();
    if(!request.project){
      expect(request).toEqual({goal:prompt,projectReview:true});
      return route.fulfill({status:422,json:{error:"Which project should I review? Reply with its name."}});
    }
    expect(request).toEqual({goal:prompt,projectReview:true,project:"Atlas"});
    return route.fulfill({json:{id}});
  });
  await page.route("**/api/workflows/"+id,route=>route.fulfill({json:{
    id,goal:prompt,state:approved?"completed":"awaiting_approval",plan_hash:"exact-plan",version:1,
    expires_at:"2030-01-01T00:00:00Z",evidence:{project:"Atlas",projectSources:[{id:"fixture-source",title:"Atlas research notes"}]},
    steps:[{id:"file",workflow_step:1,tool:"file.edit",state:approved?"verified":"approval",payload:{file:{displayPath:"Atlas/checklist.md",diff:"+Review indexing"}}},
      {id:"calendar",workflow_step:2,tool:"calendar.create",state:approved?"verified":"approval",payload:{title:"Finish Atlas",attendees:[]}}],
  }}));
  await page.route("**/api/workflows/"+id+"/approve",route=>{
    expect(route.request().postDataJSON()).toEqual({hash:"exact-plan",version:1});
    approved=true;
    return route.fulfill({json:true});
  });
  const input=page.getByLabel("Ask Continuum");
  await input.fill(prompt);
  await input.press("Enter");
  await expect(page.getByText("Which project should I review? Reply with its name.")).toBeVisible();
  await input.fill("Atlas");
  await input.press("Enter");
  const dialog=page.getByRole("article",{name:"Action review"});
  await expect(dialog.getByText("+Review indexing",{exact:true})).toBeVisible();
  await expect(dialog.getByRole("link",{name:"Atlas research notes"})).toBeVisible();
  await expect(dialog.getByText("Finish Atlas",{exact:true})).toBeVisible();
  expect(approved).toBe(false);
  await dialog.getByRole("button",{name:"Approve version 1"}).click();
  await expect(dialog.getByRole("status")).toHaveText("Complete");
  const conversation=page.getByRole("region",{name:"Conversation"});
  await expect(conversation.getByText("Every required change was verified.")).toBeVisible();
  await page.route("**/api/memory/search",route=>{
    expect(route.request().postDataJSON()).toMatchObject({question:"What did you do for Atlas?",assistant:true});
    return route.fulfill({json:{answer:"Here’s what I verified in the latest workflow for Atlas.",workflow:id,
      items:[{title:"Updated Atlas/checklist.md"},{title:"Finish Atlas",detail:"Nov 30, 2:00–2:30 PM PST"}]}});
  });
  await page.reload();
  await input.fill("What did you do for Atlas?");
  await input.press("Enter");
  await expect(conversation.getByText("Updated Atlas/checklist.md",{exact:true})).toBeVisible();
  await expect(conversation.getByText("Finish Atlas",{exact:true}).first()).toBeVisible();
  await expect(dialog.getByRole("status")).toHaveText("Complete");
});

test("Home asks for the checklist and exact time in the same review",async ({page})=>{
  await page.goto("/");
  await page.getByLabel("Email address").fill("checklist-choice-"+Date.now()+"@example.test");
  await page.getByLabel("Password").fill("Synthetic checklist choice passphrase");
  await page.getByRole("button",{name:"Create account",exact:true}).click();
  const prompt="Could you review unfinished work on Atlas, update the checklist, and schedule time tomorrow to finish it?";
  const calendarTiming="Start 2099-10-09T15:00:00-05:00. End 2099-10-09T15:30:00-05:00. Time zone America/Chicago.";
  const id="b1111111-2222-4444-8888-999999999999";
  let classifierCalls=0;
  await page.route("**/api/assistant/route",route=>{
    classifierCalls++;
    return route.fulfill({status:503,json:{error:"Classifier unavailable"}});
  });
  await page.route("**/api/workflows",route=>{
    if(route.request().method()==="GET")return route.fulfill({json:[]});
    const request=route.request().postDataJSON();
    if(!request.checklist){
      expect(request).toEqual({goal:prompt,projectReview:true});
      return route.fulfill({status:422,json:{error:"Which checklist should I update for Atlas? Reply with the number or path.\n1. docs/checklist.md\n2. work/checklist.txt"}});
    }
    if(!request.calendarTiming){
      expect(request).toEqual({goal:prompt,projectReview:true,checklist:"work/checklist.txt"});
      return route.fulfill({status:422,json:{code:"project_calendar_time",error:"I couldn’t confirm the requested Calendar time"}});
    }
    expect(request).toEqual({goal:prompt,projectReview:true,checklist:"work/checklist.txt",calendarTiming});
    return route.fulfill({json:{id}});
  });
  await page.route("**/api/workflows/"+id,route=>route.fulfill({json:{
    id,goal:prompt,state:"awaiting_approval",plan_hash:"checklist-plan",version:1,
    expires_at:"2030-01-01T00:00:00Z",evidence:{project:"Atlas"},
    steps:[{id:"file",workflow_step:1,tool:"file.edit",state:"approval",payload:{file:{displayPath:"work/checklist.txt",diff:"+Selected checklist"}}},
      {id:"calendar",workflow_step:2,tool:"calendar.create",state:"approval",payload:{title:"Finish Atlas",start:"2099-10-09T15:00:00-05:00",end:"2099-10-09T15:30:00-05:00",timezone:"America/Chicago",attendees:[]}}],
  }}));
  const input=page.getByLabel("Ask Continuum");
  await input.fill(prompt);
  await input.press("Enter");
  await expect(page.getByText("Which checklist should I update for Atlas? Reply with the number or path.")).toBeVisible();
  await input.fill("2");
  await input.press("Enter");
  await expect(page.getByText(/I couldn’t confirm the requested Calendar time/)).toBeVisible();
  await input.fill(calendarTiming);
  await input.press("Enter");
  const review=page.getByRole("article",{name:"Action review"});
  await expect(review.getByText("+Selected checklist",{exact:true})).toBeVisible();
  await expect(review.locator('time[datetime="2099-10-09T15:00:00-05:00"]')).toBeVisible();
  expect(classifierCalls).toBe(0);
});

test("Home keeps the exact Sift issue through a start follow-up and routes the Calendar question",async ({page})=>{
  await page.goto("/");
  await page.getByLabel("Email address").fill("assistant-next-"+Date.now()+"@example.test");
  await page.getByLabel("Password").fill("Synthetic work resumption passphrase");
  await page.getByRole("button",{name:"Create account",exact:true}).click();
  const repo="sift-jobs/job-application-agent", issue="https://github.com/"+repo+"/issues/42";
  const title="#42 Fix project matching";
  const run="d1111111-2222-4444-8888-999999999999";
  const next="i want to work on the next open item for sift";
  const calendar="is there anything on my calendar for this coming week";
  const searched:string[]=[];
  await page.route("**/api/memory/search",route=>{
    const question=route.request().postDataJSON().question;
    searched.push(question);
    if(question===calendar)return route.fulfill({json:{answer:"Here’s what’s on your selected calendars for Nov 30–Dec 6, 2026.",
      items:[{title:"Weekly sync",detail:"Mon, Nov 30, 10:00 AM PST"}]}});
    expect([next,repo,"Start the next open item for Sift"]).toContain(question);
    return route.fulfill({json:{answer:"Here’s an open issue from GitHub for "+repo+".",
      items:[{title,url:issue,detail:"Open issue"}],work:{title,repository:repo,intent:"coding",url:issue}}});
  });
  let staged=0, approved=0;
  const payload={repository:repo,intent:"coding",agent:"codex",minutes:10,
    prompt:"Work on "+title+".\nGitHub issue: "+issue+"\nCheck the current state and scope before editing. Report what you changed and verified."};
  await page.route("**/api/runs",route=>{
    if(route.request().method()!=="POST")return route.fulfill({json:staged?[{id:run,state:approved?"observed":"approval",tool:"coding.run",payload}]:[]});
    expect(route.request().postDataJSON()).toEqual({tool:"coding.run",startWork:true,
      payload:{repository:repo,intent:"coding",prompt:payload.prompt}});
    staged++;
    return route.fulfill({json:{id:run}});
  });
  await page.route("**/api/runs/"+run,route=>route.fulfill({json:{
    id:run,tool:"coding.run",state:approved?"observed":"approval",payload_hash:"exact-issue",payload,
    execute_until:"2030-01-01T00:00:00Z",created_at:"2026-11-27T00:00:00Z",
    outcome:approved?{summary:"Fixture coding report"}:undefined,
  }}));
  await page.route("**/api/runs/"+run+"/approve",route=>{
    expect(route.request().postDataJSON()).toEqual({hash:"exact-issue"});
    approved++;
    return route.fulfill({json:true});
  });
  const input=page.getByLabel("Ask Continuum");
  const submit=async(text:string)=>{await input.fill(text);await input.press("Enter");};
  const conversation=page.getByRole("region",{name:"Conversation"});
  await submit(next);
  await expect(conversation.getByRole("link",{name:title,exact:true})).toHaveAttribute("href",issue);
  await submit(repo);
  await expect(conversation.getByRole("link",{name:title,exact:true})).toHaveCount(2);
  await submit("can we start that work now");
  const dialog=page.getByRole("region",{name:"Conversation"}).getByRole("article",{name:"Action review"}).last();
  await expect(dialog.getByText(repo,{exact:true})).toBeVisible();
  expect(staged).toBe(1);
  expect(approved).toBe(0);
  await dialog.getByRole("button",{name:"Approve version 1"}).click();
  await expect(dialog.getByText("Fixture coding report")).toBeVisible();
  await expect(dialog.getByRole("status")).toHaveText("Awaiting review");
  await submit(calendar);
  await expect(conversation.getByText("Weekly sync",{exact:true})).toBeVisible();
  expect(searched).toEqual([next,repo,calendar]);
  await submit("Start the next open item for Sift");
  await expect.poll(()=>staged).toBe(2);
  await expect(dialog).toBeVisible();
  expect(approved).toBe(1);
});

test("Home prepares a mixed outcome and lets the user choose among tasks", async ({page})=>{
  await page.goto("/");
  await page.getByLabel("Email address").fill("assistant-outcome-"+Date.now()+"@example.test");
  await page.getByLabel("Password").fill("Synthetic outcome planning passphrase");
  await page.getByRole("button",{name:"Create account",exact:true}).click();
  const prompt="Review unfinished work on Atlas and update docs/status.md with what is still open.";
  const id="b1111111-2222-4444-8888-999999999999";
  const goal="Prepare follow-ups for everything unfinished";
  let workflow:unknown;
  await page.route("**/api/workflows",route=>{
    const url=route.request().url();
    if(url.endsWith("/focus"))return route.fallback();
    if(route.request().method()==="GET")return route.fulfill({json:[]});
    workflow=route.request().postDataJSON();
    return route.fulfill({json:{id}});
  });
  await page.route("**/api/workflows/"+id,route=>route.fulfill({json:{
    id,goal:prompt,state:"awaiting_approval",version:1,expires_at:"2030-01-01T00:00:00Z",evidence:{},
    steps:[{id:"step",tool:"file.edit",state:"approval",payload:{file:{displayPath:"docs/status.md",diff:"+open"}}}],
  }}));
  await page.route("**/api/workflows/focus",route=>route.fulfill({json:[
    {id:"11111111-2222-4444-8888-aaaaaaaaaaaa",title:"Write the recap"},
    {id:"11111111-2222-4444-8888-bbbbbbbbbbbb",title:"File the issue"},
  ]}));
  const input=page.getByLabel("Ask Continuum");
  const submit=async(text:string)=>{await input.fill(text);await input.press("Enter");};
  await submit(prompt);
  await expect(page.getByRole("article",{name:"Action review"}).getByText("Edit document · docs/status.md")).toBeVisible();
  expect(workflow).toEqual({goal:prompt});
  await submit(goal);
  await expect(page.getByText("1. Write the recap")).toBeVisible();
  await expect(page.getByText("2. File the issue")).toBeVisible();
  await submit("2");
  await expect.poll(()=>workflow).toEqual({task:"11111111-2222-4444-8888-bbbbbbbbbbbb",goal});
});

test("Settings can restore the default project work hours", async ({page}) => {
  await page.goto("/");
  await page.getByLabel("Email address").fill("hours-" + Date.now() + "@example.test");
  await page.getByLabel("Password").fill("Synthetic hours workspace passphrase");
  await page.getByRole("button", {name:"Create account", exact:true}).click();
  await page.getByRole("button", {name:"Settings", exact:true}).click();
  await page.getByRole("link",{name:"Privacy and account",exact:true}).click();
  const custom = page.getByRole("checkbox", {name:"Use custom weekday hours"});
  await expect(custom).not.toBeChecked();
  await custom.check();
  await page.getByLabel("Weekday start").fill("13:15");
  await page.getByLabel("Weekday end").fill("16:45");
  await page.getByRole("button", {name:"Save settings", exact:true}).click();
  await expect(page.getByText("Settings saved", {exact:true})).toBeVisible();
  await page.reload();
  await expect(custom).toBeChecked();
  await expect(page.getByLabel("Weekday start")).toHaveValue("13:15");
  await custom.uncheck();
  await page.getByRole("button", {name:"Save settings", exact:true}).click();
  await expect(page.getByText("Settings saved", {exact:true})).toBeVisible();
  await page.reload();
  await expect(custom).not.toBeChecked();
  await expect(page.getByText("Default weekday hours are 09:00–17:00.")).toBeVisible();
});
