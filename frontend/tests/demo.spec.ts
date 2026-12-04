import { test, expect } from "@playwright/test";

test.beforeEach(async ({page})=>{
  await page.goto("/");
  await page.getByLabel("Email address").fill("demo-"+Date.now()+"@example.test");
  await page.getByLabel("Password").fill("A synthetic local passphrase");
  await page.getByRole("button",{name:"Create account",exact:true}).click();
  await page.getByText("Try sample data",{exact:true}).click();
  await page.getByRole("button",{name:"Load demo workspace"}).click();
  await expect(page.getByText("Demo workspace",{exact:true})).toBeVisible();
});

test.afterEach(async ({page,baseURL})=>{
  await page.request.delete("/api/me",{headers:{Origin:new URL(baseURL!).origin},data:{confirmation:"DELETE"}});
});

test("Google Connect requests write scopes on the first authorization", async ({page})=>{
  let connected=false;
  const providers=[["gmail","Gmail","gmail.readonly"],["calendar","Google Calendar","calendar.readonly"]];
  await page.route("**/api/connections", async route=>{
    const response=await route.fetch();
    await route.fulfill({response,json:[...await response.json(),...connected?providers.map(([provider,,scope])=>({
      id:"fixture-"+provider,provider,account:"fixture@example.test",status:"connected",
      scopes:"https://www.googleapis.com/auth/"+scope,config:{},
    })):[]]});
  });
  await page.route("**/api/connections/*/start", route=>route.fulfill({status:409,json:{error:"Fixture stopped before provider authorization"}}));
  await page.getByRole("button",{name:"Settings",exact:true}).click();
  for(const [provider,name] of providers){
    const card=page.locator("section.connection").filter({has:page.getByRole("heading",{name,exact:true})});
    const request=page.waitForRequest("**/api/connections/"+provider+"/start");
    await card.getByRole("button",{name:"Connect",exact:true}).click();
    expect((await request).postDataJSON()).toEqual({write:true});
  }
  connected=true;
  await page.reload();
  for(const [provider,name] of providers){
    const card=page.locator("section.connection").filter({has:page.getByRole("heading",{name,exact:true})});
    const request=page.waitForRequest("**/api/connections/"+provider+"/start");
    await card.getByRole("button",{name:"Authorize writes",exact:true}).click();
    expect((await request).postDataJSON()).toEqual({write:true});
  }
});

test("correcting a preference clears the previous Memory answer", async ({page})=>{
  await page.getByRole("button",{name:"Memory",exact:true}).click();
  await page.getByText("All memory records",{exact:true}).click();
  await page.getByRole("button",{name:"Add preference",exact:true}).click();
  const original="I prefer amethyst as my document scanner color.";
  const corrected="I prefer tangerine as my document scanner color.";
  await page.getByLabel("Statement",{exact:true}).fill(original);
  await page.getByRole("button",{name:"Save memory",exact:true}).click();
  await expect(page.getByRole("dialog",{name:"Add preference"})).toBeHidden();
  await expect(page.getByText("Memory saved",{exact:true})).toBeVisible();
  const question=page.getByRole("textbox",{name:"Ask your memory",exact:true});
  await question.fill("What is my document scanner color preference?");
  await expect(question).toHaveValue("What is my document scanner color preference?");
  await page.getByRole("button",{name:"Search",exact:true}).click();
  await expect(page.locator(".answer")).toContainText("amethyst");
  await page.locator(".records li").filter({hasText:original}).getByRole("button",{name:"Correct",exact:true}).click();
  const editor=page.getByRole("dialog",{name:"Correct memory",exact:true});
  const statement=editor.getByRole("textbox",{name:"Statement",exact:true});
  await expect(statement).toHaveValue(original);
  await statement.fill(corrected);
  await editor.getByRole("button",{name:"Save memory",exact:true}).click();
  await expect(page.locator(".answer")).toHaveCount(0);
  await page.getByRole("button",{name:"Search",exact:true}).click();
  await expect(page.locator(".answer")).toContainText("tangerine");
  await expect(page.locator(".answer")).not.toContainText("amethyst");
});

test("Gmail recovery keeps the requested scope and explains initial sync", async ({page})=>{
  await page.route("**/api/connections", async route=>{
    const response=await route.fetch();
    await route.fulfill({response,json:[...await response.json(),{
      id:"fixture-gmail",provider:"gmail",account:"fixture@example.test",status:"connected",
      scopes:"https://www.googleapis.com/auth/gmail.readonly",error:"reconnect required",config:{},
      sync_state:"retrying",sync_at:"2026-12-04T20:00:00Z",initial_indexing:true,needs_reconnect:true,
    }]});
  });
  await page.route("**/api/connections/gmail/start", route=>route.fulfill({status:409,json:{error:"Fixture stopped before provider authorization"}}));
  await page.getByRole("button",{name:"Settings",exact:true}).click();
  const card=page.locator("section.connection").filter({has:page.getByRole("heading",{name:"Gmail",exact:true})});
  await expect(card.getByText("Waiting for the first successful sync")).toBeVisible();
  await expect(card.getByText("Retry scheduled")).toBeVisible();
  await expect(card.getByText("Initial indexing")).toBeVisible();
  await expect(card.getByText("Reconnect Gmail to restore indexing.")).toBeVisible();
  const reconnect=page.waitForRequest("**/api/connections/gmail/start");
  await page.getByRole("button",{name:"Reconnect Gmail",exact:true}).click();
  expect((await reconnect).postDataJSON()).toEqual({write:false});
});

test("GitHub connection explains retry and provider-side revocation", async ({page})=>{
  await page.route("**/api/connections", async route=>{
    const response=await route.fetch();
    await route.fulfill({response,json:[...await response.json(),{
      id:"fixture-github",provider:"github",account:"fixture",status:"connected",
      scopes:"",error:"provider returned HTTP 401",config:{},sync_state:"retrying",
      sync_at:"2026-12-04T20:00:00Z",needs_reconnect:true,
    }]});
  });
  await page.route("**/api/connections/github/start", route=>route.fulfill({status:409,json:{error:"Fixture stopped before provider authorization"}}));
  await page.getByRole("button",{name:"Settings",exact:true}).click();
  const github=page.locator("section.connection").filter({has:page.getByRole("heading",{name:"GitHub",exact:true})});
  await expect(github.getByText("Reconnect GitHub to restore indexing.")).toBeVisible();
  await expect(github.getByRole("button",{name:"Cancel sync",exact:true})).toBeVisible();
  const reconnect=page.waitForRequest("**/api/connections/github/start");
  await github.getByRole("button",{name:"Reconnect GitHub",exact:true}).click();
  expect((await reconnect).postDataJSON()).toEqual({write:false});
  await github.getByRole("button",{name:"Disconnect",exact:true}).click();
  const dialog=page.getByRole("dialog",{name:"Disconnect GitHub"});
  await expect(dialog.getByRole("link",{name:"GitHub revocation guide"})).toHaveAttribute("href",/^https:\/\/docs.github.com\//);
});

test("local account, source evidence, and simulated agent approvals", async ({page})=>{
  await page.getByRole("button",{name:"Memory",exact:true}).click();
  const project=page.getByRole("region",{name:"Project memory"});
  await project.getByText("Related entities",{exact:true}).click();
  await project.getByRole("combobox",{name:"Entity type",exact:true}).selectOption("person");
  await project.getByLabel("Entity name",{exact:true}).fill("Devon");
  await project.getByRole("button",{name:"Search entities",exact:true}).click();
  const related=project.getByRole("group",{name:"Project entities that share evidence"});
  await expect(related.getByRole("link",{name:"Architecture decision for Studio Relay"})).toHaveCount(1);
  await expect(related.getByText("devon@example.test",{exact:false})).toBeVisible();
  await related.getByRole("button",{name:"Explore devon@example.test",exact:true}).press("Enter");
  const person=project.getByRole("group",{name:"Entities that share evidence with devon@example.test"});
  await expect(person.getByRole("heading",{name:/devon@example.test/})).toBeFocused();
  await expect(person.getByRole("button",{name:"Explore studio/relay",exact:true})).toBeVisible();
  await expect(person.getByRole("link",{name:"Architecture decision for Studio Relay"}).first()).toBeVisible();
  const desktop = page.viewportSize()!;
  await page.setViewportSize({width:390,height:844});
  await project.getByRole("combobox",{name:"Zoom",exact:true}).selectOption("150");
  await expect(person).toHaveCSS("font-size","24px");
  await project.getByRole("button",{name:"Pan right",exact:true}).click();
  await expect.poll(()=>person.evaluate(element=>element.scrollLeft)).toBeGreaterThan(0);
  await project.getByRole("button",{name:"Pan left",exact:true}).click();
  await expect.poll(()=>person.evaluate(element=>element.scrollLeft)).toBe(0);
  await project.getByRole("button",{name:"Back to studio/relay",exact:true}).click();
  await expect(related).toBeVisible();
  await page.setViewportSize(desktop);
  await page.getByRole("textbox",{name:"Ask your memory"}).fill("What did I decide about my project architecture?");
  await page.getByRole("button",{name:"Search",exact:true}).click();
  await expect(page.getByRole("heading",{name:"Answer",exact:true})).toBeVisible();
  await expect(page.locator(".answer").getByText(/Go modular monolith/).first()).toBeVisible();
  await page.getByLabel("Ask your memory").fill("What is the emergency pager PIN for Studio Relay?");
  await page.getByRole("button",{name:"Search",exact:true}).click();
  await expect(page.locator(".answer")).toContainText("couldn’t find evidence that answers this question");
  await expect(page.locator(".answer")).toContainText("studio/relay");
  await expect(page.getByRole("heading",{name:"Cited evidence"})).toHaveCount(0);
  await page.getByText(/^Retrieved sources/).click();
  await expect(page.locator(".answer .source-list")).toBeVisible();
  await page.getByRole("button",{name:"Activity",exact:true}).click();
  await page.getByRole("button",{name:"Commitments",exact:true}).click();
  await page.getByRole("button",{name:/share the latest design handoff/i}).click();
  await expect(page.getByRole("heading",{name:"Source evidence"})).toBeVisible();
  await page.getByRole("button",{name:"Confirm",exact:true}).click();
  await page.getByRole("button",{name:"Prepare action"}).click();
  await expect(page.getByLabel("Recipient")).toHaveValue("mira@example.test");
  await page.getByRole("button",{name:"Request approval"}).click();
  await page.getByRole("button",{name:"Reject",exact:true}).click();
  await expect(page.getByRole("dialog").locator(".state-rejected")).toBeVisible();
  await page.getByRole("button",{name:"Close",exact:true}).click();
  await page.getByRole("button",{name:"Activity",exact:true}).click();
  await page.getByRole("button",{name:"Commitments",exact:true}).click();
  await page.getByRole("button",{name:/share the latest design handoff/i}).click();
  await page.getByRole("button",{name:"Prepare action"}).click();
  await page.getByRole("button",{name:"Request approval"}).click();
  await page.getByRole("button",{name:"Approve version 1"}).click();
  await expect(page.getByText("Verified the synthetic receipt locally")).toBeVisible({timeout:15_000});
  await page.getByRole("button",{name:"Close",exact:true}).click();
  await page.getByRole("button",{name:"Activity",exact:true}).click();
  await page.getByRole("button",{name:"Commitments",exact:true}).click();
  await expect(page.getByRole("button",{name:/share the latest design handoff/i})).toContainText("Waiting");
});

test("availability and interchangeable coding provider previews", async ({page})=>{
  await page.getByRole("button",{name:"Activity",exact:true}).click();
  await page.getByRole("button",{name:"Commitments",exact:true}).click();
  await page.getByRole("button",{name:/Schedule: Plan a Studio Relay discussion/}).click();
  await page.getByRole("button",{name:"Prepare action"}).click();
  await expect(page.getByLabel("Time zone")).toHaveValue("America/Los_Angeles");
  await expect(page.getByLabel("Attendee emails, separated by commas")).toHaveValue("devon@example.test");
  await page.getByRole("button",{name:"Request approval"}).click();
  await page.getByRole("button",{name:"Approve version 1"}).click();
  await expect(page.getByText("Verified the synthetic receipt locally")).toBeVisible({timeout:15_000});
  await page.getByRole("button",{name:"Close",exact:true}).click();
  for(const provider of ["codex","claude"]){
    await page.getByRole("button",{name:"Activity",exact:true}).click();
  await page.getByRole("button",{name:"Commitments",exact:true}).click();
    await page.getByRole("button",{name:/Fix delayed webhook retries/}).click();
    await page.getByRole("button",{name:"Prepare action"}).click();
    await page.getByRole("combobox",{name:"Provider",exact:true}).selectOption(provider);
    await page.getByRole("button",{name:"Request approval"}).click();
    await expect(page.getByRole("dialog").getByText(provider,{exact:true})).toBeVisible();
    await page.getByRole("button",{name:"Approve version 1"}).click();
    await expect(page.getByText("fixture unit suite: passed")).toBeVisible({timeout:15_000});
    await expect(page.getByRole("dialog").getByText(/-const retrySeconds/)).toBeVisible();
    if(provider==="claude"){
      await page.getByRole("button",{name:"Propose GitHub comment"}).click();
      await expect(page.getByLabel("Issue or PR number")).toHaveValue("42");
      await expect(page.getByRole("textbox",{name:"Comment",exact:true})).toHaveValue(/Coding agent report/);
      await page.getByRole("button",{name:"Request approval"}).click();
      await page.getByRole("button",{name:"Approve version 1"}).click();
      await expect(page.getByText("Verified the synthetic receipt locally")).toBeVisible({timeout:15_000});
    }
    await page.getByRole("button",{name:"Close",exact:true}).click();
  }
  await page.getByRole("button",{name:"Settings",exact:true}).click();
  await page.getByRole("button",{name:"Disconnect",exact:true}).click();
  await page.getByRole("button",{name:"Remove imported data"}).click();
  await expect(page.getByRole("button",{name:"Load demo",exact:true})).toBeVisible();
});
