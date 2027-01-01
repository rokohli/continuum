import { test, expect } from "@playwright/test";

test.beforeEach(async ({page})=>{
  await page.goto("/");
  await page.getByLabel("Email address").fill("demo-"+Date.now()+"@example.test");
  await page.getByLabel("Password").fill("A synthetic local passphrase");
  await page.getByRole("button",{name:"Create account",exact:true}).click();
  await page.getByRole("button",{name:"Settings",exact:true}).click();
  await page.getByRole("link",{name:"Sources",exact:true}).click();
  await page.getByRole("button",{name:"Load demo workspace"}).click();
  await expect(page.getByText("Demo workspace",{exact:true})).toBeVisible();
});

test.afterEach(async ({page,baseURL})=>{
  await page.request.delete("/api/me",{headers:{Origin:new URL(baseURL!).origin},data:{confirmation:"DELETE"}});
});

test("Google Connect requests write scopes on the first authorization", async ({page})=>{
  let connected=false;
  const providers=[["gmail","Gmail","gmail.readonly"],["calendar","Google Calendar","calendar.readonly"]];
  await page.route("**/api/connections/providers", route=>route.fulfill({json:{gmail:true,calendar:true,github:true}}));
  await page.route("**/api/connections", async route=>{
    const response=await route.fetch();
    await route.fulfill({response,json:[...await response.json(),...connected?providers.map(([provider,,scope])=>({
      id:"fixture-"+provider,provider,account:"fixture@example.test",status:"connected",
      scopes:"https://www.googleapis.com/auth/"+scope,config:{},
    })):[]]});
  });
  await page.route("**/api/connections/*/start", route=>route.fulfill({status:409,json:{error:"Fixture stopped before provider authorization"}}));
  await page.reload();
  await page.getByRole("button",{name:"Settings",exact:true}).click();
  await page.getByRole("link",{name:"Sources",exact:true}).click();
  for(const [provider,name] of providers){
    const request=page.waitForRequest("**/api/connections/"+provider+"/start");
    await page.getByRole("button",{name:"Connect "+name,exact:true}).click();
    expect((await request).postDataJSON()).toEqual({write:true});
  }
  connected=true;
  await page.reload();
  for(const [provider,name] of providers){
    await page.getByRole("button",{name:"Manage "+name,exact:true}).click();
    const card=page.getByRole("region",{name:name+" details"});
    const request=page.waitForRequest("**/api/connections/"+provider+"/start");
    await card.getByRole("button",{name:provider==="gmail"?"Allow Gmail drafts and send":"Allow Calendar event changes",exact:true}).click();
    expect((await request).postDataJSON()).toEqual({write:true});
  }
});

test("correcting a preference clears the previous Memory answer", async ({page})=>{
  await page.getByRole("button",{name:"Memory",exact:true}).click();
  await page.getByRole("button",{name:"Add preference",exact:true}).click();
  const original="I prefer amethyst as my document scanner color.";
  const corrected="I prefer tangerine as my document scanner color.";
  await page.getByLabel("Statement",{exact:true}).fill(original);
  await page.getByRole("button",{name:"Save memory",exact:true}).click();
  await expect(page.getByText("Memory saved",{exact:true})).toBeVisible();
  const question=page.getByRole("searchbox",{name:"Ask your memory",exact:true});
  await question.fill("What is my document scanner color preference?");
  await expect(question).toHaveValue("What is my document scanner color preference?");
  await page.getByRole("button",{name:"Search",exact:true}).click();
  await expect(page.locator(".answer")).toContainText("amethyst");
  const editor=page.getByRole("region",{name:"Selected memory",exact:true});
  await editor.getByRole("button",{name:"Correct",exact:true}).click();
  const statement=editor.getByRole("textbox",{name:"Statement",exact:true});
  await expect(statement).toHaveValue(original);
  await statement.fill(corrected);
  await editor.getByRole("button",{name:"Save memory",exact:true}).click();
  await expect(page.locator(".answer")).toHaveCount(0);
  await question.fill("What is my document scanner color preference?");
  await page.getByRole("button",{name:"Search",exact:true}).click();
  await expect(page.locator(".answer")).toContainText("tangerine");
  await expect(page.locator(".answer")).not.toContainText("amethyst");
});

test("Gmail recovery keeps the requested scope and explains initial sync", async ({page})=>{
  await page.route("**/api/connections/providers", route=>route.fulfill({json:{gmail:true,calendar:true,github:true}}));
  await page.route("**/api/connections", async route=>{
    const response=await route.fetch();
    await route.fulfill({response,json:[...await response.json(),{
      id:"fixture-gmail",provider:"gmail",account:"fixture@example.test",status:"connected",
      scopes:"https://www.googleapis.com/auth/gmail.readonly",error:"reconnect required",config:{},
      sync_state:"retrying",sync_at:"2026-12-04T20:00:00Z",initial_indexing:true,needs_reconnect:true,
    }]});
  });
  await page.route("**/api/connections/gmail/start", route=>route.fulfill({status:409,json:{error:"Fixture stopped before provider authorization"}}));
  await page.reload();
  await page.getByRole("button",{name:"Settings",exact:true}).click();
  await page.getByRole("link",{name:"Sources",exact:true}).click();
  await page.getByRole("button",{name:"Manage Gmail",exact:true}).click();
  await expect(page.getByText("Waiting for the first update")).toBeVisible();
  await expect(page.getByText(/Trying again/)).toBeVisible();
  await expect(page.getByText("Getting your sources ready",{exact:true})).toBeVisible();
  const reconnect=page.waitForRequest("**/api/connections/gmail/start");
  await page.getByRole("button",{name:"Reconnect Gmail",exact:true}).click();
  expect((await reconnect).postDataJSON()).toEqual({write:false});
});

test("GitHub connection explains retry and provider-side revocation", async ({page})=>{
  await page.route("**/api/connections/providers", route=>route.fulfill({json:{gmail:true,calendar:true,github:true}}));
  await page.route("**/api/connections", async route=>{
    const response=await route.fetch();
    await route.fulfill({response,json:[...await response.json(),{
      id:"fixture-github",provider:"github",account:"fixture",status:"connected",
      scopes:"",error:"provider returned HTTP 401",config:{},sync_state:"retrying",
      sync_at:"2026-12-04T20:00:00Z",needs_reconnect:true,
    }]});
  });
  await page.route("**/api/connections/github/start", route=>route.fulfill({status:409,json:{error:"Fixture stopped before provider authorization"}}));
  await page.reload();
  await page.getByRole("button",{name:"Settings",exact:true}).click();
  await page.getByRole("link",{name:"Sources",exact:true}).click();
  await page.getByRole("button",{name:"Manage GitHub",exact:true}).click();
  const github=page.getByRole("region",{name:"GitHub details"});
  await expect(github.getByText("Reconnect GitHub to resume updates.")).toBeVisible();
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
  await page.getByRole("button",{name:"Graph",exact:true}).click();
  const project=page.getByRole("region",{name:"Project memory"});
  await project.getByRole("button",{name:"Graph filters",exact:true}).click();
  await project.getByRole("combobox",{name:"Entity type",exact:true}).selectOption("person");
  await project.getByLabel("Entity name",{exact:true}).fill("Devon");
  await project.getByRole("button",{name:"Search entities",exact:true}).click();
  const related=project.getByRole("group",{name:"Project entities that share evidence"});
  await expect(related.getByRole("button",{name:"Explore devon@example.test",exact:true})).toBeVisible();
  await related.getByRole("button",{name:"Explore devon@example.test",exact:true}).press("Enter");
  const entity=related.getByRole("complementary",{name:"Entity Inspector"});
  await expect(entity.getByRole("link",{name:"Architecture decision for Studio Relay"})).toBeVisible();
  await related.getByRole("button",{name:"List view",exact:true}).click();
  await expect(related.getByRole("button",{name:/devon@example.test/})).toBeVisible();
  await page.getByRole("searchbox",{name:"Ask your memory"}).fill("What did I decide about my project architecture?");
  await page.getByRole("button",{name:"Search",exact:true}).click();
  await expect(page.getByRole("heading",{name:"Answer",exact:true})).toBeVisible();
  await expect(page.locator(".answer").getByText(/Go modular monolith/).first()).toBeVisible();
  await page.getByLabel("Ask your memory").fill("What is the emergency pager PIN for Studio Relay?");
  await page.getByRole("button",{name:"Search",exact:true}).click();
  await expect(page.locator(".answer")).toContainText("couldn’t find evidence that answers this question");
  await expect(page.locator(".answer")).toContainText("studio/relay");
  await expect(page.getByRole("heading",{name:"Supporting sources"})).toHaveCount(0);
  await page.getByRole("button",{name:/^Related sources/}).click();
  await expect(page.locator(".answer .source-evidence")).toBeVisible();
  await page.getByRole("button",{name:"Agents",exact:true}).click();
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
  await page.getByRole("button",{name:"Agents",exact:true}).click();
  await page.getByRole("button",{name:"Commitments",exact:true}).click();
  await page.getByRole("button",{name:/share the latest design handoff/i}).click();
  await page.getByRole("button",{name:"Prepare action"}).click();
  await page.getByRole("button",{name:"Request approval"}).click();
  await page.getByRole("button",{name:"Approve",exact:true}).click();
  await expect(page.getByText("Demo action verified.")).toBeVisible({timeout:15_000});
  await page.getByRole("button",{name:"Close",exact:true}).click();
  await page.getByRole("button",{name:"Agents",exact:true}).click();
  await page.getByRole("button",{name:"Commitments",exact:true}).click();
  await expect(page.getByRole("button",{name:/share the latest design handoff/i})).toContainText("Waiting");
});

test("availability and interchangeable coding provider previews", async ({page})=>{
  await page.getByRole("button",{name:"Agents",exact:true}).click();
  await page.getByRole("button",{name:"Commitments",exact:true}).click();
  await page.getByRole("button",{name:/Schedule: Plan a Studio Relay discussion/}).click();
  await page.getByRole("button",{name:"Prepare action"}).click();
  await expect(page.getByLabel("Time zone")).toHaveValue("America/Los_Angeles");
  await expect(page.getByLabel("Attendee emails, separated by commas")).toHaveValue("devon@example.test");
  await page.getByRole("button",{name:"Request approval"}).click();
  await page.getByRole("button",{name:"Approve",exact:true}).click();
  await expect(page.getByText("Demo action verified.")).toBeVisible({timeout:15_000});
  await page.getByRole("button",{name:"Close",exact:true}).click();
  for(const provider of ["codex","claude"]){
    await page.getByRole("button",{name:"Agents",exact:true}).click();
  await page.getByRole("button",{name:"Commitments",exact:true}).click();
    await page.getByRole("button",{name:/Fix delayed webhook retries/}).click();
    await page.getByRole("button",{name:"Prepare action"}).click();
    await page.getByRole("group",{name:"Provider",exact:true}).locator(`input[value="${provider}"]`).check();
    await page.getByRole("button",{name:"Request approval"}).click();
    await expect(page.getByRole("dialog").getByText(provider,{exact:true})).toBeVisible();
    await page.getByRole("button",{name:"Approve",exact:true}).click();
    await expect(page.getByText("fixture unit suite: passed")).toBeVisible({timeout:15_000});
    await page.getByText("Suggested code changes",{exact:true}).click();
    await expect(page.getByRole("dialog").getByText(/-const retrySeconds/)).toBeVisible();
    if(provider==="claude"){
      await page.getByRole("button",{name:"Propose GitHub comment"}).click();
      await expect(page.getByLabel("Issue or PR number")).toHaveValue("42");
      await expect(page.getByRole("textbox",{name:"Comment",exact:true})).toHaveValue(/Coding agent report/);
      await page.getByRole("button",{name:"Request approval"}).click();
      await page.getByRole("button",{name:"Approve",exact:true}).click();
      await expect(page.getByText("Demo action verified.")).toBeVisible({timeout:15_000});
    }
    await page.getByRole("button",{name:"Close",exact:true}).click();
  }
  await page.getByRole("button",{name:"Settings",exact:true}).click();
  await page.getByRole("link",{name:"Sources",exact:true}).click();
  await page.getByRole("button",{name:"Manage Sample data",exact:true}).click();
  await page.getByRole("button",{name:"Disconnect",exact:true}).click();
  await page.getByRole("button",{name:"Remove imported data"}).click();
  await expect(page.getByRole("button",{name:"Load demo workspace",exact:true})).toBeVisible();
});
