import { test, expect } from "@playwright/test";
import { readFile } from "node:fs/promises";
import { resolve } from "node:path";

test.afterEach(async ({page,baseURL})=>{
  await page.request.delete("/api/me",{headers:{Origin:new URL(baseURL!).origin},data:{confirmation:"DELETE"}});
});

test("imports selected ChatGPT history and a Claude memory through Settings",async({page,playwright,baseURL})=>{
  await page.goto("/");
  await page.getByLabel("Email address").fill("import-"+Date.now()+"@example.test");
  await page.getByLabel("Password").fill("A synthetic local passphrase");
  await page.getByRole("button",{name:"Create account",exact:true}).click();
  await page.getByRole("button",{name:"Settings",exact:true}).click();
  await page.getByRole("link",{name:"Sources",exact:true}).click();
  await page.getByRole("button",{name:"Import data",exact:true}).click();
  const form=page.getByRole("form",{name:"Preview an AI import"});
  const conversations=JSON.parse(await readFile(resolve(process.cwd(),"../backend/testdata/import/chatgpt.json"),"utf8"));
  conversations.push({id:"atlas-alternative",title:"Atlas database alternative",current_node:"decision",mapping:{
    decision:{parent:null,message:{id:"decision",author:{role:"user"},content:{content_type:"text",parts:[
      "Project: org/atlas\nWe decided to use PostgreSQL for the database.",
    ]}}},
  }});
  await form.getByLabel("Conversation export file").setInputFiles({
    name:"conversations.json",mimeType:"application/json",
    buffer:Buffer.from(JSON.stringify(conversations)),
  });
  await form.getByRole("button",{name:"Preview import"}).click();
  await page.getByRole("checkbox",{name:"Excluded fixture"}).uncheck();
  await page.getByRole("button",{name:"Start import"}).click();
  await expect(page.locator(".import-detail [role=status]")).toContainText("Completed");
  await page.getByRole("button",{name:"Review extracted memories"}).click();
  await expect(page.locator(".import-detail").getByText("I prefer Go for backend tools.")).toBeVisible();
  await page.getByRole("button",{name:"Close details"}).click();

  await page.getByRole("button",{name:"Import data",exact:true}).click();
  await form.getByRole("group",{name:"Source app"}).getByRole("radio",{name:"Claude",exact:true}).check();
  await form.getByRole("group",{name:"Data",exact:true}).getByRole("radio",{name:"Paste a memory summary"}).check();
  await form.getByRole("textbox",{name:"Memory summary",exact:true}).fill("I prefer concise profiling reports.");
  await form.getByRole("button",{name:"Preview import"}).click();
  await page.getByRole("checkbox",{name:"Memory summary",exact:true}).waitFor();
  await page.getByRole("button",{name:"Start import"}).click();
  await expect(page.locator(".import-detail [role=status]")).toContainText("Completed");

  await page.getByRole("button",{name:"Memory",exact:true}).click();
  const projectResponse=await page.request.get("/api/projects");
  expect(projectResponse.ok()).toBeTruthy();
  const atlas=(await projectResponse.json() as {id:string;name:string}[]).find(project=>project.name.toLowerCase()==="org/atlas")!;
  await page.goto("/?view=memory&project="+atlas.id+"#project-memory");
  const timeline=page.getByRole("region",{name:"Project memory"});
  await expect(timeline.getByRole("heading",{name:atlas.name,exact:true})).toBeVisible();
  await timeline.getByLabel("Timeline entries").selectOption("decisions");
  const decision=timeline.getByRole("listitem").filter({has:page.getByRole("button",{name:/We decided to use MySQL/})});
  await decision.getByRole("button",{name:/We decided to use MySQL/}).click();
  await decision.getByRole("button",{name:"Review conflicting decisions"}).click();
  await decision.getByRole("button",{name:"Confirm current decision"}).click();
  await expect(decision.getByRole("button",{name:"Restore conflicting decisions"})).toBeVisible();
  await decision.getByRole("button",{name:"Restore conflicting decisions"}).click();
  await decision.getByRole("button",{name:"Restore conflict",exact:true}).click();
  await expect(decision.getByRole("button",{name:"Review conflicting decisions"})).toBeVisible();
  await page.screenshot({path:test.info().outputPath("project-decisions.png")});
  await timeline.getByText("Export project memory",{exact:true}).click();
  const downloaded=page.waitForEvent("download");
  await timeline.getByRole("link",{name:"Download JSON",exact:true}).click();
  const data=JSON.parse(await readFile(await (await downloaded).path(),"utf8"));
  expect(data.project.id).toBe(atlas.id);
  expect(data.memories.some((memory:{statement:string})=>memory.statement.includes("use MySQL"))).toBeTruthy();
  await page.goto("/?view=settings#connections");
  await page.getByRole("button",{name:"Manage coding agents",exact:true}).click();
  await expect(page.getByRole("heading",{name:"Connect coding agents",exact:true})).toBeVisible();
  await page.getByText("Manual & project-scoped tokens",{exact:true}).click();
  await page.getByRole("group",{name:"Limit access to a project",exact:true}).locator(`input[value="${atlas.id}"]`).check();
  const scope=page.getByRole("region",{name:"Project-only access"});
  await scope.getByRole("button",{name:"Issue Codex token"}).click();
  await expect(scope.getByText(/^Expires /)).toBeVisible();
  const token=await scope.getByLabel("Codex token").inputValue();
  const agent=await playwright.request.newContext({baseURL,extraHTTPHeaders:{Authorization:"Bearer "+token}});
  try {
    const contribution=await agent.post("/api/agent-memory",{data:{
      session:"fixture-codex-session",title:"GPU profiling handoff",summary:"The timing fixture is ready.",
      artifacts:["benchmarks/gpu.json"],tests:["Fixture timing check passed."],remaining:"Review the changed baseline.",
    }});
    expect(contribution.status()).toBe(201);
    const persisted=await contribution.json() as {id:string};
    const read=await agent.get("/api/agent-memory",{headers:{"X-Continuum-Agent-Session":"fixture-codex-reader"}});
    expect(read.ok()).toBeTruthy();
    expect(await read.text()).toContain("GPU profiling handoff");
    await page.goto("/?view=memory&project="+atlas.id+"#project-memory");
    await expect(timeline.getByText(/Agent report from Codex/)).toBeVisible();
    await timeline.getByRole("button",{name:/GPU profiling handoff/}).click();
    await expect(timeline.getByText("The timing fixture is ready.")).toBeVisible();
    await expect(timeline.getByText("benchmarks/gpu.json",{exact:true})).toBeVisible();
    await expect(timeline.getByText("Fixture timing check passed.",{exact:true})).toBeVisible();
    await page.goto("/?view=settings#advanced");
    await page.getByText("Coding agent retrieval log",{exact:true}).click();
    await expect(page.getByText("Project-only read",{exact:true})).toBeVisible();
    await page.getByRole("button",{name:"Inspect",exact:true}).click();
    await expect(page.getByText(/Session fixture-codex-reader/)).toContainText(persisted.id);
    await page.goto("/?view=settings#connections");
    await page.getByRole("button",{name:"Manage coding agents",exact:true}).click();
    await page.getByText("Manual & project-scoped tokens",{exact:true}).click();
    await page.getByRole("group",{name:"Limit access to a project",exact:true}).locator(`input[value="${atlas.id}"]`).check();
    await page.getByText("Agent contribution details",{exact:true}).click();
    await expect(page.getByText("fixture-codex-session",{exact:true})).toBeVisible();
    await scope.getByRole("button",{name:"Revoke Codex token"}).click();
    await expect(scope.getByText("Access is off.")).toBeVisible();
    expect((await agent.get("/api/agent-memory")).status()).toBe(401);
  } finally {
    await agent.dispose();
  }
  await page.getByRole("button",{name:"Memory",exact:true}).click();
  await page.getByLabel("Ask your memory").fill("Find the ChatGPT conversation about GPU optimization");
  await page.getByRole("button",{name:"Search",exact:true}).click();
  const citation=page.locator(".answer").getByRole("link",{name:"Open source Atlas GPU optimization"}).first();
  await expect(citation).toHaveAttribute("href",/source=/);
  await page.goto((await citation.getAttribute("href"))!);
  await expect(page.getByRole("heading",{name:"Messages"})).toBeVisible();
  await expect(page.getByText("Alternate reply")).toBeVisible();

  await page.getByRole("button",{name:"Home",exact:true}).click();
  const question="What did I decide about the database for org/atlas?";
  await page.route("**/api/assistant/turn",async route=>{
    const {message,recentEntity}=route.request().postDataJSON();
    const res=await page.request.post("/api/memory/search",{
      headers:{Origin:new URL(baseURL!).origin},
      data:{question:message,assistant:true,recentEntity},
    });
    await route.fulfill({response:res});
  });
  await page.getByLabel("Ask Continuum").fill(question);
  await page.getByLabel("Ask Continuum").press("Enter");
  await page.getByRole("link",{name:atlas.name,exact:true}).click();
  await expect(timeline.getByRole("heading",{name:atlas.name,exact:true})).toBeVisible();
  await page.goBack();
  await expect(page.getByRole("region",{name:"Conversation"}).locator(".assistant-question")).toContainText(question);
  await page.unroute("**/api/assistant/turn");

  await page.getByRole("button",{name:"Agents",exact:true}).click();
  await page.getByRole("button",{name:"Commitments",exact:true}).click();
  await page.getByRole("button",{name:"Filter tasks",exact:true}).click();
  await page.getByLabel("Status",{exact:true}).selectOption("historical_candidate");
  await page.getByRole("button",{name:/write the GPU profiling notes/}).click();
  await expect(page.getByRole("button",{name:"Prepare action"})).toBeDisabled();
  await page.getByRole("button",{name:"Promote to open task",exact:true}).click();
  await expect(page.getByRole("dialog").locator(".state-open")).toBeVisible();
  await page.getByRole("button",{name:"Close",exact:true}).click();
  await page.getByRole("button",{name:"Settings",exact:true}).click();
  await page.getByRole("link",{name:"Sources",exact:true}).click();
  await page.locator(".history li").filter({hasText:"Claude · memory.txt"}).getByRole("button",{name:"View import"}).click();
  await page.getByRole("button",{name:"Delete import",exact:true}).click();
  await page.getByRole("button",{name:"Confirm deletion"}).click();
  await expect(page.locator(".history li").filter({hasText:"Claude · memory.txt"})).toHaveCount(0);
});
