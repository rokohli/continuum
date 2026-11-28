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
  await page.getByText("Try sample data",{exact:true}).click();
  await page.getByRole("button",{name:"Load demo workspace"}).click();
  await expect(page.getByText("Demo workspace",{exact:true})).toBeVisible();
  const conversation = page.getByRole("region",{name:"Conversation"});
  const input = conversation.getByLabel("Ask Continuum");
  await input.fill("What did I decide about my project architecture?");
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
  await expect(conversation.getByRole("button",{name:"Open Settings"})).toBeVisible();
  await page.route("**/api/memory/search", route=>route.fulfill({json:{
    answer:"Here’s what’s on your selected calendars for Nov 30–Dec 6, 2026.",
    items:[{title:"Weekly sync",detail:"Mon, Nov 30, 10:00 AM PST",url:"https://calendar.google.com/calendar/event?eid=fixture"}],
  }}));
  await input.fill("Show me what's on my calendar next week");
  await input.press("Enter");
  await expect(conversation.getByRole("link",{name:"Weekly sync"})).toHaveAttribute("href","https://calendar.google.com/calendar/event?eid=fixture");
  await expect(conversation.getByText("Mon, Nov 30, 10:00 AM PST")).toBeVisible();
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
  await input.fill("What have you prepared for me?");
  await input.press("Enter");
  await conversation.getByRole("button",{name:"Go to review inbox"}).click();
  const inbox = page.getByRole("region",{name:"Review inbox"});
  await expect(inbox).toBeFocused();
  await page.keyboard.press("Tab");
  await expect(inbox.getByRole("button").first()).toBeFocused();
  await page.keyboard.press("Enter");
  await expect(page.getByRole("dialog")).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(page.getByRole("dialog")).toHaveCount(0);
  expect(await page.evaluate(()=>document.documentElement.scrollWidth)).toBeLessThanOrEqual(390);

});

test("prepared workflow and recovery surfaces share one exact review", async ({page, context}) => {
  if (process.env.CONTINUUM_SCREENSHOTS) await page.setViewportSize({width:1280,height:1100});
  await page.goto("/");
  await page.getByLabel("Email address").fill("review-"+Date.now()+"@example.test");
  await page.getByLabel("Password").fill("A synthetic review passphrase");
  await page.getByRole("button",{name:"Create account",exact:true}).click();
  await expect(page.getByRole("heading",{name:"Your assistant"})).toBeVisible();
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
  await context.route("**/api/workflows", route=>route.fulfill({json:[{id,goal:"Reserve time and prepare a reply for Atlas",state,automatic:true,created_at:new Date().toISOString()}]}));
  await page.route("**/api/workflows/"+id, route=>route.fulfill({json:{
    id,state,plan_hash:hash,version:1,goal:"Reserve time and prepare a reply for Atlas",expires_at:new Date(Date.now()+86400000).toISOString(),
    evidence:{reason:"A confirmed review request is due soon.",sourceTitle:"Atlas review request"},steps,
  }}));
  await page.route("**/api/workflows/"+id+"/approve",async route=>{
    expect(route.request().postDataJSON()).toEqual({hash,version:1});
    state = "failed";
    steps[0].state="failed";
    await route.fulfill({json:true});
  });
  await page.route("**/api/workflows/"+id+"/retry",async route=>{
    expect(route.request().postDataJSON()).toEqual({hash,version:1});
    recoveries++;
    state="completed";
    steps.forEach(step=>step.state="verified");
    await route.fulfill({json:true});
  });
  await context.route("**/api/proactive/briefing",route=>route.fulfill({json:{
    enabled:true,mode:"prepare",lastScan:new Date().toISOString(),suggestions:[
      {id:"deadline",title:"Send the Atlas review by Monday",reason:"task_due",provider:"tasks",classification:"confirmed",confidence:100},
      {id:"blocker",title:"Confirm launch dependencies",reason:"task_blocked",provider:"tasks",classification:"confirmed",confidence:100},
    ],
  }}));

  await page.reload();
  const inbox = page.getByRole("region",{name:"Review inbox"});
  const review = inbox.getByRole("button",{name:"Review Reserve time and prepare a reply for Atlas"});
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
  const dialog = page.getByRole("dialog",{name:"Workflow details"});
  await expect(dialog.getByText("teammate@example.test",{exact:true})).toBeVisible();
  await expect(dialog.getByText("2026-11-27T10:00:00-08:00",{exact:true})).toBeVisible();
  const reviewMs = Math.round(performance.now()-reviewStart);
  const evidenceStart=performance.now();
  await dialog.getByText("Supporting evidence",{exact:true}).click();
  await expect(dialog.getByText("A confirmed review request is due soon.")).toBeVisible();
  console.info("review_open_ms=%d evidence_open_ms=%d", reviewMs,Math.round(performance.now()-evidenceStart));
  if (process.env.CONTINUUM_SCREENSHOTS) {
    await page.screenshot({path:join(process.env.CONTINUUM_SCREENSHOTS,"workflow-review.png"),animations:"disabled"});
  }
  await dialog.getByRole("button",{name:"Approve exact workflow"}).click();
  await expect(dialog.getByRole("button",{name:"Retry failed step"})).toBeVisible();
  await dialog.getByRole("button",{name:"Close",exact:true}).click();
  await page.getByRole("button",{name:"Activity",exact:true}).click();
  await expect(inbox.getByText("Needs attention",{exact:true})).toBeVisible();
  await inbox.getByRole("button",{name:"Review Reserve time and prepare a reply for Atlas"}).click();
  await dialog.getByRole("button",{name:"Retry failed step"}).click();
  await expect(dialog.getByText("Completed",{exact:true})).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(page.getByRole("region",{name:"Work history"}).getByText("Reserve time and prepare a reply for Atlas")).toBeVisible();
  expect(recoveries).toBe(1);
  if (process.env.CONTINUUM_SCREENSHOTS) await page.screenshot({path:join(process.env.CONTINUUM_SCREENSHOTS,"activity.png"),fullPage:true,animations:"disabled"});
  await page.getByRole("button",{name:"Settings",exact:true}).click();
  await page.getByText("Models, privacy and advanced settings",{exact:true}).click();
  await expect(page.getByText("Diagnostics",{exact:true})).toBeVisible();
  await page.getByText("Models, privacy and advanced settings",{exact:true}).click();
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
  page.on("request",request=>{
    if(request.method()!=="POST")return;
    const path=new URL(request.url()).pathname;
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
  await expect(page.getByRole("button",{name:"Prepare workflow",exact:true})).toBeVisible();
  expect(writes).toEqual([]);
  await submit("yes please");
  const file=page.getByRole("dialog",{name:"Workflow details"});
  await expect(file.getByText("+# Launch notes",{exact:true})).toBeVisible();
  await expect(file.getByRole("button",{name:"Approve exact workflow"})).toBeVisible();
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
  await page.getByRole("button",{name:"Prepare coding run",exact:true}).click();
  await expect(page.getByText(/Which repository/)).toBeVisible();
  expect(writes).toEqual(["/api/workflows"]);
  await submit("https://github.com/example/atlas");
  const coding=page.getByRole("dialog",{name:"Delegate coding task"});
  await expect(coding.getByText("example/atlas",{exact:true})).toBeVisible();
  await expect(coding.getByText("review",{exact:true})).toBeVisible();
  await expect(coding.getByRole("button",{name:"Approve action"})).toBeVisible();
  expect(writes).toEqual(["/api/workflows","/api/runs"]);
  await page.keyboard.press("Escape");

  await submit("Show coding sessions");
  await page.getByRole("button",{name:"Open coding sessions"}).click();
  await expect(page.getByRole("heading",{name:"Coding sessions"})).toBeVisible();
  await page.getByRole("navigation").getByRole("button",{name:"Home"}).click();
  await submit("Send an email to launch@example.test");
  await page.getByRole("button",{name:"Prepare email"}).click();
  await expect(page.getByText("What’s the subject?",{exact:false})).toBeVisible();
  await submit("Launch review");
  await expect(page.getByText(/What should the message say/)).toBeVisible();
  await submit("Could you review the launch notes?");
  await expect(page.getByText("Connect the required account",{exact:true})).toBeVisible();
  await page.getByRole("button",{name:"Open Connections",exact:true}).click();
  await expect(page.getByRole("heading",{name:"Connections",exact:true})).toBeVisible();
});
