import {expect,test} from "@playwright/test";

test("the project workspace hands grounded work to Home and exposes settings by purpose",async ({page,baseURL})=>{
  await page.goto("/");
  await page.getByLabel("Email address").fill("workspace-"+Date.now()+"@example.test");
  await page.getByLabel("Password").fill("Synthetic workspace redesign password");
  await page.getByRole("button",{name:"Create account",exact:true}).click();
  await expect(page.getByLabel("Ask Continuum")).toBeVisible();
  const headers={Origin:new URL(baseURL!).origin};
  try {
    expect((await page.request.post("/api/demo",{headers,data:{}})).ok()).toBeTruthy();
    await page.reload();
    const projects=page.getByRole("navigation",{name:"Projects",exact:true});
    const projectButton=projects.getByRole("button").first();
    await expect(projectButton).toBeVisible();
    const projectName=await projectButton.innerText();
    await projectButton.click();
    const project=page.getByRole("region",{name:"Project memory"});
    const views=project.getByRole("group",{name:"Project views"});
    await expect(views.getByRole("button",{name:"Overview"})).toHaveAttribute("aria-pressed","true");
    await expect(project.getByRole("heading",{name:projectName,exact:true})).toBeVisible();
    await expect(project.getByRole("region",{name:"Current decisions"})).toBeVisible();
    await views.getByRole("button",{name:"Work and agents"}).click();
    await expect(project.getByRole("heading",{name:"Backlog"})).toBeVisible();
    await expect(project.getByRole("heading",{name:"Agent contributions"})).toBeVisible();
    await views.getByRole("button",{name:"Files and repos"}).click();
    await expect(project.getByRole("heading",{name:"Linked sources"})).toBeVisible();
    await views.getByRole("button",{name:"Overview"}).click();
    await project.getByRole("button",{name:/Ask about/}).click();
    await expect(page.getByLabel("Ask Continuum")).toHaveValue("What should I know about "+projectName+"?");
    const projectId=new URL(page.url()).searchParams.get("project");
    expect(projectId).toBeTruthy();
    await page.route("**/api/assistant/turn",async route=>{
      expect(route.request().postDataJSON().recentEntity).toBe(projectId);
      await route.fulfill({json:{answer:"Fixture project context",status:"supported"}});
    });
    await page.getByRole("button",{name:"Ask",exact:true}).click();
    await expect(page.getByText("Fixture project context", {exact:true})).toBeVisible();

    await page.getByRole("button",{name:"Agents",exact:true}).click();
    await page.getByRole("button",{name:"Automations",exact:true}).click();
    await expect(page.getByRole("heading",{name:"Background assistance"})).toBeVisible();
    await page.getByRole("button",{name:"History",exact:true}).click();
    await expect(page.getByRole("region",{name:"Run history"})).toBeVisible();
    await page.getByRole("button",{name:"Settings",exact:true}).click();
    const settings=page.getByRole("navigation",{name:"Settings sections"});
    await expect(page.getByRole("heading",{name:"General",exact:true})).toBeVisible();
    await settings.getByRole("link",{name:"Sources",exact:true}).click();
    await expect(page.getByRole("heading",{name:"Sources",exact:true})).toBeVisible();
    await settings.getByRole("link",{name:"Local files",exact:true}).click();
    await expect(page.getByRole("heading",{name:"Local files",exact:true})).toBeVisible();
    await settings.getByRole("link",{name:"AI and models",exact:true}).click();
    await expect(page.getByRole("heading",{name:"Usage today"})).toBeVisible();
    await settings.getByRole("link",{name:"Get started",exact:true}).click();
    await expect(page.getByRole("region",{name:"Workspace setup"})).toBeVisible();

    await page.route("**/api/proactive/briefing",route=>route.fulfill({json:{
      enabled:true,suggestions:[{id:"source-finding",title:"Review the project notes",provider:"files",reason:"file_note",
        classification:"likely",source:"example-evidence",project:projectName}],
    }}));
    await page.goto("/?view=prepare");
    await page.getByRole("button",{name:/Review the project notes/}).click();
    const finding=page.getByRole("complementary",{name:"Finding details"});
    await expect(finding.getByRole("link",{name:"Inspect source"})).toHaveAttribute("href",/source=example-evidence$/);
    await expect(finding.getByRole("button",{name:"Plan next action"})).toBeVisible();
  } finally {
    await page.request.delete("/api/me",{headers,data:{confirmation:"DELETE"}});
  }
});

test("Memory conflict review shows both sources and confirms the chosen alternative",async ({page})=>{
  const first={id:"first",statement:"Use Postgres",title:"Planning notes",source:"fixture-one"};
  const second={id:"second",statement:"Use MySQL",title:"Decision notes",source:"fixture-two"};
  let reviewed=false;
  await page.route("**/api/**",async route=>{
    const url=new URL(route.request().url());
    if(url.pathname==="/api/me")return route.fulfill({json:{id:"fixture-owner",email:"review@example.test"}});
    if(url.pathname==="/api/memory"&&url.searchParams.get("view")==="review")return route.fulfill({json:reviewed?[]:[{
      ...first,category:"semantic",fact_type:"decision",fact_topic:"database",fact_project:"Atlas",resolution:"needs_review",
      created_at:"2026-12-09T12:00:00Z",provenance:"observed_statement",
    }]});
    if(url.pathname==="/api/memory/first/resolution")return route.fulfill({json:[first,second]});
    if(url.pathname==="/api/memory/second/resolution"){
      expect(route.request().method()).toBe("POST");
      expect(route.request().postDataJSON()).toEqual({supersede:["first"]});
      reviewed=true;
      return route.fulfill({json:true});
    }
    return route.fulfill({json:url.pathname==="/api/overview"?{hasSources:true}:[]});
  });
  await page.goto("/?view=memory");
  await page.getByRole("button",{name:"Review",exact:true}).click();
  await page.getByRole("button",{name:/Conflict.*database/}).click();
  const inspector=page.getByRole("region",{name:"Selected memory"});
  await expect(inspector.getByRole("link",{name:"Planning notes"})).toBeVisible();
  await expect(inspector.getByRole("link",{name:"Decision notes"})).toBeVisible();
  await inspector.getByRole("radio",{name:"Use MySQL"}).check();
  await inspector.getByRole("button",{name:"Confirm current decision"}).click();
  await expect(page.getByText("No decision conflicts need review.")).toBeVisible();
  expect(reviewed).toBeTruthy();
});
