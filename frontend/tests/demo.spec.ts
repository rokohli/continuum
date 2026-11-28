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

test("local account, source evidence, and simulated agent approvals", async ({page})=>{
  await page.getByRole("button",{name:"Memory",exact:true}).click();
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
  await page.getByText("More ways to work",{exact:true}).click();
  await page.getByRole("button",{name:"Manage Open Loops",exact:true}).click();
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
  await page.getByText("More ways to work",{exact:true}).click();
  await page.getByRole("button",{name:"Manage Open Loops",exact:true}).click();
  await page.getByRole("button",{name:/share the latest design handoff/i}).click();
  await page.getByRole("button",{name:"Prepare action"}).click();
  await page.getByRole("button",{name:"Request approval"}).click();
  await page.getByRole("button",{name:"Approve action"}).click();
  await expect(page.getByText("Verified the synthetic receipt locally")).toBeVisible({timeout:15_000});
  await page.getByRole("button",{name:"Close",exact:true}).click();
  await page.getByRole("button",{name:"Activity",exact:true}).click();
  await page.getByText("More ways to work",{exact:true}).click();
  await page.getByRole("button",{name:"Manage Open Loops",exact:true}).click();
  await expect(page.getByRole("button",{name:/share the latest design handoff/i})).toContainText("Waiting");
});

test("availability and interchangeable coding provider previews", async ({page})=>{
  await page.getByRole("button",{name:"Activity",exact:true}).click();
  await page.getByText("More ways to work",{exact:true}).click();
  await page.getByRole("button",{name:"Manage Open Loops",exact:true}).click();
  await page.getByRole("button",{name:/Schedule: Plan a Studio Relay discussion/}).click();
  await page.getByRole("button",{name:"Prepare action"}).click();
  await expect(page.getByLabel("Time zone")).toHaveValue("America/Los_Angeles");
  await expect(page.getByLabel("Attendee emails, separated by commas")).toHaveValue("devon@example.test");
  await page.getByRole("button",{name:"Request approval"}).click();
  await page.getByRole("button",{name:"Approve action"}).click();
  await expect(page.getByText("Verified the synthetic receipt locally")).toBeVisible({timeout:15_000});
  await page.getByRole("button",{name:"Close",exact:true}).click();
  for(const provider of ["codex","claude"]){
    await page.getByRole("button",{name:"Activity",exact:true}).click();
  await page.getByText("More ways to work",{exact:true}).click();
  await page.getByRole("button",{name:"Manage Open Loops",exact:true}).click();
    await page.getByRole("button",{name:/Fix delayed webhook retries/}).click();
    await page.getByRole("button",{name:"Prepare action"}).click();
    await page.getByRole("combobox",{name:"Provider",exact:true}).selectOption(provider);
    await page.getByRole("button",{name:"Request approval"}).click();
    await expect(page.getByRole("dialog").getByText(provider,{exact:true})).toBeVisible();
    await page.getByRole("button",{name:"Approve action"}).click();
    await expect(page.getByText("fixture unit suite: passed")).toBeVisible({timeout:15_000});
    await expect(page.getByRole("dialog").getByText(/-const retrySeconds/)).toBeVisible();
    if(provider==="claude"){
      await page.getByRole("button",{name:"Propose GitHub comment"}).click();
      await expect(page.getByLabel("Issue or PR number")).toHaveValue("42");
      await expect(page.getByRole("textbox",{name:"Comment",exact:true})).toHaveValue(/Coding agent report/);
      await page.getByRole("button",{name:"Request approval"}).click();
      await page.getByRole("button",{name:"Approve action"}).click();
      await expect(page.getByText("Verified the synthetic receipt locally")).toBeVisible({timeout:15_000});
    }
    await page.getByRole("button",{name:"Close",exact:true}).click();
  }
  await page.getByRole("button",{name:"Settings",exact:true}).click();
  await page.getByText("Connections and folder permissions",{exact:true}).click();
  await page.getByRole("button",{name:"Disconnect",exact:true}).click();
  await page.getByRole("button",{name:"Remove imported data"}).click();
  await expect(page.getByRole("button",{name:"Load demo",exact:true})).toBeVisible();
});
