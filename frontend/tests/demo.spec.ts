import { test, expect } from "@playwright/test";

test.beforeEach(async ({page})=>{
  await page.goto("/");
  await page.getByLabel("Email address").fill("demo-"+Date.now()+"@example.test");
  await page.getByLabel("Password").fill("A synthetic local passphrase");
  await page.getByRole("button",{name:"Create account",exact:true}).click();
  await page.getByRole("button",{name:"Settings",exact:true}).click();
  await page.getByRole("link",{name:"Connections and data",exact:true}).click();
  await page.getByRole("button",{name:"Load demo workspace"}).click();
  await expect(page.getByText("Demo workspace",{exact:true})).toBeVisible();
});

test.afterEach(async ({page,baseURL})=>{
  await page.request.delete("/api/me",{headers:{Origin:new URL(baseURL!).origin},data:{confirmation:"DELETE"}});
});

test("Gmail recovery keeps the requested scope and explains initial sync", async ({page})=>{
  await page.route("**/api/connections", async route=>{
    const response=await route.fetch();
    await route.fulfill({response,json:[...await response.json(),{
      id:"fixture-gmail",provider:"gmail",account:"fixture@example.test",status:"connected",
      scopes:"https://www.googleapis.com/auth/gmail.readonly",error:"Provider authorization failed",config:{},
    }]});
  });
  await page.route("**/api/connections/gmail/start", route=>route.fulfill({status:409,json:{error:"Fixture stopped before provider authorization"}}));
  await page.getByRole("button",{name:"Settings",exact:true}).click();
  await page.getByRole("link",{name:"Connections and data",exact:true}).click();
  await page.getByRole("button",{name:"Manage Gmail",exact:true}).click();
  await expect(page.getByText("Waiting for the first successful sync")).toBeVisible();
  const reconnect=page.waitForRequest("**/api/connections/gmail/start");
  await page.getByRole("button",{name:"Reconnect Gmail",exact:true}).click();
  expect((await reconnect).postDataJSON()).toEqual({write:false});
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
  await related.getByRole("button",{name:/devon@example.test/}).click();
  await expect(related.getByRole("link",{name:"Architecture decision for Studio Relay"})).toHaveCount(1);
  await page.getByRole("searchbox",{name:"Ask your memory"}).fill("What did I decide about my project architecture?");
  await page.getByRole("button",{name:"Search",exact:true}).click();
  await expect(page.getByRole("heading",{name:"Answer",exact:true})).toBeVisible();
  await expect(page.locator(".answer").getByText(/Go modular monolith/).first()).toBeVisible();
  await page.getByLabel("Ask your memory").fill("What is the emergency pager PIN for Studio Relay?");
  await page.getByRole("button",{name:"Search",exact:true}).click();
  await expect(page.locator(".answer")).toContainText("couldn’t find evidence that answers this question");
  await expect(page.locator(".answer")).toContainText("studio/relay");
  await expect(page.getByRole("heading",{name:"Cited evidence"})).toHaveCount(0);
  await page.getByRole("button",{name:/^Retrieved sources/}).click();
  await expect(page.locator(".answer .source-evidence")).toBeVisible();
  await page.getByRole("button",{name:"Activity",exact:true}).click();
  await page.getByRole("button",{name:"Activity tools",exact:true}).click();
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
  await page.getByRole("button",{name:"Activity tools",exact:true}).click();
  await page.getByRole("button",{name:"Commitments",exact:true}).click();
  await page.getByRole("button",{name:/share the latest design handoff/i}).click();
  await page.getByRole("button",{name:"Prepare action"}).click();
  await page.getByRole("button",{name:"Request approval"}).click();
  await page.getByRole("button",{name:"Approve version 1"}).click();
  await expect(page.getByText("Verified the synthetic receipt locally")).toBeVisible({timeout:15_000});
  await page.getByRole("button",{name:"Close",exact:true}).click();
  await page.getByRole("button",{name:"Activity",exact:true}).click();
  await page.getByRole("button",{name:"Activity tools",exact:true}).click();
  await page.getByRole("button",{name:"Commitments",exact:true}).click();
  await expect(page.getByRole("button",{name:/share the latest design handoff/i})).toContainText("Waiting");
});

test("availability and interchangeable coding provider previews", async ({page})=>{
  await page.getByRole("button",{name:"Activity",exact:true}).click();
  await page.getByRole("button",{name:"Activity tools",exact:true}).click();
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
  await page.getByRole("button",{name:"Activity tools",exact:true}).click();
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
  await page.getByRole("link",{name:"Connections and data",exact:true}).click();
  await page.getByRole("button",{name:"Manage Sample data",exact:true}).click();
  await page.getByRole("button",{name:"Disconnect",exact:true}).click();
  await page.getByRole("button",{name:"Remove imported data"}).click();
  await expect(page.getByRole("button",{name:"Load demo workspace",exact:true})).toBeVisible();
});
