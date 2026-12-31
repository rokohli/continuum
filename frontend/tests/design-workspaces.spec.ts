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
    await views.getByRole("button",{name:"Work",exact:true}).click();
    await expect(project.getByRole("heading",{name:/Open commitments/})).toBeVisible();
    await expect(project.getByRole("heading",{name:"Agent contributions"})).toBeVisible();
    await views.getByRole("button",{name:"Files",exact:true}).click();
    await expect(project.getByRole("heading",{name:"Linked sources"})).toBeVisible();
    await views.getByRole("button",{name:"Overview"}).click();
    const workspaceProject=new URL(page.url()).searchParams.get("project");
    const linked=await page.request.post("/api/assistant/threads",{headers,data:{title:"Known project conversation",project:workspaceProject}});
    expect(linked.status()).toBe(201);
    await page.reload();
    await views.getByRole("button",{name:"Work",exact:true}).click();
    await expect(page.getByRole("region",{name:"Project threads"}).getByRole("link",{name:"Known project conversation"})).toBeVisible();
    await views.getByRole("button",{name:"Overview"}).click();
    const question="What sources support the current project decision?";
    await project.getByRole("textbox",{name:"Ask about "+projectName}).fill(question);
    await project.getByRole("button",{name:"Continue in Threads"}).click();
    await expect(page.getByLabel("Ask Continuum")).toHaveValue(question);
    const projectId=new URL(page.url()).searchParams.get("project");
    expect(projectId).toBeTruthy();
    await page.route("**/api/assistant/turn",async route=>{
      expect(route.request().postDataJSON()).toMatchObject({thread:"new",project:projectId,message:question});
      await route.fulfill({json:{answer:"Fixture project context",status:"supported"}});
    });
    await page.getByRole("button",{name:"Ask",exact:true}).click();
    await expect(page.getByText("Fixture project context", {exact:true})).toBeVisible();

    await page.keyboard.press("Control+k");
    const command=page.getByRole("dialog",{name:"Search or jump to"});
    const search=command.getByRole("combobox");
    await expect(search).toBeFocused();
    await search.fill("Atlas delivery");
    await expect(command.getByRole("option",{name:/Ask Continuum/})).toHaveAttribute("aria-selected","true");
    await search.press("ArrowDown");
    await expect(command.getByRole("option",{name:/Search Memory for/})).toHaveAttribute("aria-selected","true");
    await search.press("Enter");
    await expect(page.getByRole("searchbox",{name:"Ask your memory"})).toHaveValue("Atlas delivery");
    await page.keyboard.press("Control+k");
    await expect(command).toBeVisible();
    await search.press("Escape");
    await expect(command).toHaveCount(0);

    await page.getByRole("button",{name:"Agents",exact:true}).click();
    await expect(page.getByRole("group",{name:"Prepare work"}).getByRole("button",{name:"Plan a workflow"})).toBeVisible();
    await expect(page.locator("#main-content").locator("details, select")).toHaveCount(0);
    await page.getByRole("textbox",{name:"Hand off a task"}).fill("Plan the next project check");
    await page.getByRole("button",{name:"Continue"}).click();
    await expect(page.getByLabel("Ask Continuum")).toHaveValue("Plan the next project check");
    await page.getByRole("button",{name:"Agents",exact:true}).click();
    await page.getByRole("button",{name:"Automations",exact:true}).click();
    await expect(page.getByRole("heading",{name:"Background assistance"})).toBeVisible();
    await page.getByRole("button",{name:"History",exact:true}).click();
    await expect(page.getByRole("region",{name:"Run history"})).toBeVisible();
    await page.getByRole("button",{name:"Settings",exact:true}).click();
    const settings=page.getByRole("navigation",{name:"Settings sections"});
    await expect(page.getByRole("heading",{name:"General",exact:true})).toBeVisible();
    const theme=page.getByRole("group",{name:"Theme"});
    await theme.getByRole("radio",{name:"Dark",exact:true}).check();
    await expect(page.locator("html")).toHaveAttribute("data-appearance","dark");
    await theme.getByRole("radio",{name:"Follow device"}).check();
    await expect(page.locator("#main-content").locator("details, select")).toHaveCount(0);
    await settings.getByRole("link",{name:"Sources",exact:true}).click();
    await expect(page.getByRole("heading",{name:"Sources",exact:true})).toBeVisible();
    await expect(settings.getByRole("link",{name:"Local files",exact:true})).toHaveCount(0);
    await expect(page.getByRole("heading",{name:"Local files",exact:true})).toBeVisible();
    await settings.getByRole("link",{name:"AI and models",exact:true}).click();
    await expect(page.getByRole("heading",{name:"Usage today"})).toBeVisible();
    await expect(page.getByRole("group",{name:"Inference"}).getByRole("radio",{name:"Local Ollama"})).toBeVisible();
    await expect(page.locator("#main-content").locator("details, select")).toHaveCount(0);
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

test("Project Memory surfaces ready work, blockers, current decisions, and original evidence",async ({page})=>{
  const project="33333333-3333-4333-8333-333333333333";
  const source="44444444-4444-4444-8444-444444444444";
  const firstSection="55555555-5555-4555-8555-555555555555";
  const secondSection="66666666-6666-4666-8666-666666666666";
  const backlog="planning/Backlog.md";
  const original="https://github.com/example/atlas/issues/42";
  const evidence={id:source,title:"Cutover review",body:"Approved the Friday cutover after reviewing rollback.",url:original,
    kind:"issue",occurred_at:"2026-12-18T12:00:00Z",metadata:{},projects:["Atlas"]};
  const ready={id:"ready",title:"Prepare rollback notes",status:"open",due_at:"2026-12-20T12:00:00Z"};
  const blocked={id:"blocked",title:"Publish the release",status:"open",has_prerequisite:true};
  const decision={source,memory:"current",title:evidence.title,body:evidence.body,url:original,kind:"issue",statement:"Use the Friday cutover. Verify rollback first.",resolution:"current",fact_type:"decision"};
  const current=[decision,...Array.from({length:4},(_,i)=>({...decision,memory:"decision-"+i,statement:"Current decision "+i}))];
  const proposal={...decision,memory:"proposal",statement:"Consider a Monday cutover",resolution:"proposal"};
  const taskPage1=[ready,blocked,...Array.from({length:23},(_,i)=>({id:"task-"+i,title:"Commitment "+i,status:"open"}))];

  await page.route("**/api/**",async route=>{
    const url=new URL(route.request().url());
    if(url.pathname==="/api/me")return route.fulfill({json:{id:"fixture-owner",email:"project@example.test"}});
    if(url.pathname==="/api/projects")return route.fulfill({json:[{id:project,name:"Atlas",evidence_count:1}]});
    if(url.pathname==="/api/projects/"+project){
      const filter=url.searchParams.get("view");
      const entryQuery=url.searchParams.get("entry_query")??"";
      const matchingDecisions=(filter==="current-decisions"?current:filter==="decisions"?[proposal,...current]:[])
        .filter(event=>event.statement.toLowerCase().includes(entryQuery.toLowerCase()));
      const events=filter==="sources"?[{source:firstSection,title:backlog,body:"",url:"",kind:"local_file",sections:[
        {source:firstSection,section:1,excerpt:"Initial cutover work"},
        {source:secondSection,section:2,excerpt:"Verify the fallback window"},
      ]}]:matchingDecisions;
      return route.fulfill({json:{name:"Atlas",events,
        known_status:"Status: Staging cutover ready",status_source:source,
        objectives:[{source:secondSection,statement:"Ship verified artifact handoffs"}],
        open_task_count:26,
        tasks:url.searchParams.get("task_offset")==="25"?[{id:"older",title:"Older open commitment",status:"waiting"}]:taskPage1,
        next_tasks:[ready],blocked_tasks:[blocked],blockers:[{memory:"risk",source,title:evidence.title,statement:"Blocker: Vendor approval"}],
        open_pulls:[{source,title:"Cutover pull request"}],
        reported_follow_ups:[{source,title:"Cutover handoff",follow_up:"Check rollback coverage",agent:"codex",agent_state:"agent_reported"}]}});
    }
    if(url.pathname==="/api/sources/"+source)return route.fulfill({json:evidence});
    if(url.pathname==="/api/sources/"+secondSection)return route.fulfill({json:{
      ...evidence,id:secondSection,title:backlog,body:"Verify the fallback window before release.",kind:"local_file",url:"",
      metadata:{FilePath:backlog,FileSection:2},
    }});
    if(url.pathname==="/api/tasks/ready")return route.fulfill({json:{...ready,kind:"general",origin:"manual",evidence:[evidence],dependencies:[],history:[]}});
    return route.fulfill({json:url.pathname==="/api/overview"?{hasSources:true}:url.pathname==="/api/proactive/briefing"?{suggestions:[]}:url.pathname==="/api/settings"?{}:[]});
  });
  await page.goto("/?view=memory&panel=overview&project="+project);
  const memory=page.getByRole("region",{name:"Project memory"});
  const statusCard=memory.getByRole("region",{name:"Project status"});
  const statusLink=statusCard.getByRole("link",{name:"Staging cutover ready",exact:true});
  await expect(statusLink).toHaveAttribute("href","/?view=memory&source="+source);
  await statusLink.click();
  const statusReader=page.getByRole("dialog",{name:"Source evidence"});
  await expect(statusReader.getByText(evidence.body)).toBeVisible();
  await statusReader.getByRole("button",{name:"Close",exact:true}).click();
  await expect(statusLink).toBeFocused();
  await expect(memory.getByRole("region",{name:"Blockers"}).getByRole("link",{name:/Vendor approval/})).toHaveAttribute("href","/?view=memory&source="+source);
  await expect(memory.getByRole("region",{name:"Blockers"}).getByRole("button",{name:/Publish the release.*Prerequisite pending/})).toBeVisible();
  const next=memory.getByRole("region",{name:"Next tasks"});
  await expect(next.getByRole("button",{name:/Publish the release/})).toHaveCount(0);
  await next.getByRole("button",{name:/Prepare rollback notes/}).click();
  const task=page.getByRole("dialog",{name:"Prepare rollback notes"});
  const taskEvidence=task.getByRole("link",{name:evidence.title,exact:true});
  await expect(taskEvidence).toHaveAttribute("href","/?view=memory&source="+source);
  await taskEvidence.click();
  const taskReader=page.getByRole("dialog",{name:"Source evidence"});
  await expect(taskReader.getByRole("link",{name:"Open original",exact:true})).toHaveAttribute("href",original);
  await taskReader.getByRole("button",{name:"Close",exact:true}).click();
  await expect(taskEvidence).toBeFocused();
  await task.getByRole("button",{name:"Close"}).click();
  await expect(memory.getByRole("region",{name:"Open pull requests"})).toHaveCount(0);
  await next.getByRole("button",{name:"View open commitments"}).click();
  await expect(memory.getByRole("region",{name:"Open pull requests"}).getByRole("link",{name:/Cutover pull request/})).toBeVisible();
  await expect(memory.getByRole("region",{name:"Agent follow-ups"}).getByRole("link",{name:/Check rollback coverage/})).toBeVisible();
  const goals=memory.getByRole("region",{name:"Goals"});
  await expect(goals.getByText("Ship verified artifact handoffs")).toBeVisible();
  const goalLink=goals.getByRole("link",{name:"View evidence",exact:true});
  await expect(goalLink).toHaveAttribute("href","/?view=memory&source="+secondSection);
  await goalLink.click();
  const goalReader=page.getByRole("dialog",{name:"Source evidence"});
  await expect(goalReader.getByText("Verify the fallback window before release.",{exact:true})).toBeVisible();
  await goalReader.getByRole("button",{name:"Close",exact:true}).click();
  await expect(goalLink).toBeFocused();
  await memory.getByRole("button",{name:"Next",exact:true}).click();
  await expect(memory.getByRole("button",{name:/Older open commitment/})).toBeVisible();
  await memory.getByRole("button",{name:"Overview",exact:true}).click();

  const decisions=memory.getByRole("region",{name:"Current decisions"});
  await expect(decisions.getByText(proposal.statement)).toHaveCount(0);
  await expect(decisions.getByRole("link")).toHaveCount(2);
  await expect(decisions.getByRole("link",{name:"Use the Friday cutover. …",exact:true})).toBeVisible();
  await page.setViewportSize({width:390,height:844});
  await decisions.getByRole("button",{name:"View current decisions"}).click();
  await expect(memory.getByRole("button",{name:/Current decision 3/})).toBeVisible();
  await memory.getByLabel("Timeline entries").selectOption("decisions");
  await expect(memory.getByRole("button",{name:new RegExp(proposal.statement)})).toBeVisible();
  await memory.getByLabel("Timeline entries").selectOption("current-decisions");
  await memory.getByRole("searchbox",{name:"Filter timeline"}).fill("Friday cutover");
  await memory.getByRole("button",{name:"Filter",exact:true}).click();
  await expect(memory.getByRole("button",{name:new RegExp(proposal.statement)})).toHaveCount(0);
  await expect(memory.getByRole("button",{name:/Current decision 3/})).toHaveCount(0);
  await memory.getByRole("button",{name:new RegExp(decision.statement)}).click();
  await memory.getByRole("link",{name:"View evidence",exact:true}).click();
  const reader=page.getByRole("dialog",{name:"Source evidence"});
  await expect(reader.getByText(evidence.body)).toBeVisible();
  await expect(reader.getByRole("link",{name:"Open original",exact:true})).toHaveAttribute("href",original);
  await page.keyboard.press("Escape");
  await expect(reader).toHaveCount(0);
  await expect(memory.getByRole("searchbox",{name:"Filter timeline"})).toHaveValue("Friday cutover");
  await expect(memory.getByRole("link",{name:"View evidence",exact:true})).toBeFocused();
  await memory.getByRole("button",{name:"Clear filter",exact:true}).click();
  await memory.getByLabel("Timeline entries").selectOption("sources");
  const file=memory.getByRole("button",{name:/Backlog\.md.*2 sections/});
  await expect(file).toHaveCount(1);
  await file.click();
  const section=memory.getByRole("region",{name:"File sections"}).getByRole("link",{name:/Section 2.*Verify the fallback window/});
  await expect(section).toHaveAttribute("href","/?view=memory&source="+secondSection);
  await section.click();
  await expect(reader.getByText(backlog+" · Section 2",{exact:true})).toBeVisible();
  await expect(reader.getByText("Verify the fallback window before release.",{exact:true})).toBeVisible();
  await reader.getByRole("button",{name:"Close",exact:true}).click();
  await expect(section).toBeFocused();
});

test("Memory conflict review shows both sources and confirms the chosen alternative",async ({page})=>{
  const first={id:"first",statement:"Use Postgres",title:"Planning notes",source:"fixture-one"};
  const second={id:"second",statement:"Use MySQL",title:"Decision notes",source:"fixture-two"};
  const duplicate={id:"third",statement:"Use MySQL",title:"Architecture notes",source:"fixture-three"};
  let reviewed=false;
  await page.route("**/api/**",async route=>{
    const url=new URL(route.request().url());
    if(url.pathname==="/api/me")return route.fulfill({json:{id:"fixture-owner",email:"review@example.test"}});
    if(url.pathname==="/api/memory"&&url.searchParams.get("view")==="review")return route.fulfill({json:reviewed?[]:[{
      ...first,category:"semantic",fact_type:"decision",fact_topic:"database",fact_project:"Atlas",resolution:"needs_review",
      created_at:"2026-12-09T12:00:00Z",provenance:"observed_statement",
    }]});
    if(url.pathname==="/api/memory/first/resolution")return route.fulfill({json:[first,second,duplicate]});
    if(url.pathname==="/api/sources/fixture-two")return route.fulfill({json:{occurred_at:"2026-12-10T12:00:00Z"}});
    if(url.pathname==="/api/memory/second/resolution"){
      if(route.request().method()==="GET")return route.fulfill({json:[first,second]});
      expect(route.request().method()).toBe("POST");
      expect(route.request().postDataJSON()).toEqual({supersede:["first"]});
      reviewed=true;
      return route.fulfill({json:true});
    }
    return route.fulfill({json:url.pathname==="/api/overview"?{hasSources:true}:[]});
  });
  await page.goto("/?view=memory");
  await page.getByRole("button",{name:"Review · 1",exact:true}).click();
  const inspector=page.getByRole("article").filter({has:page.getByRole("heading",{name:"database"})});
  await expect(inspector.getByRole("link",{name:"Planning notes"})).toBeVisible();
  await expect(inspector.getByRole("link",{name:"Decision notes"})).toBeVisible();
  await expect(inspector.getByText(/Dec 10, 2026/)).toBeVisible();
  await inspector.getByRole("radio",{name:"Use MySQL"}).first().check();
  await inspector.getByRole("button",{name:"Confirm current decision"}).click();
  await expect(page.getByText("No decision conflicts need review.")).toBeVisible();
  expect(reviewed).toBeTruthy();
});

test("Memory search clears stale answer after correction and shows updated fact on search",async ({page})=>{
  let corrected=false;
  const before={id:"mem-1",statement:"Use MySQL for storage.",source:"src-1",source_title:"Storage note",category:"semantic",created_at:"2026-12-09T12:00:00Z",provenance:"user",confidence:1};
  const after={...before,id:"mem-2",statement:"Use PostgreSQL 17 for storage."};
  await page.route("**/api/**",async route=>{
    const url=new URL(route.request().url());
    if(url.pathname==="/api/me")return route.fulfill({json:{id:"fixture-owner",email:"refresh@example.test"}});
    if(url.pathname==="/api/memory"&&url.searchParams.get("view")==="review")return route.fulfill({json:[]});
    if(url.pathname==="/api/memory")return route.fulfill({json:[corrected?after:before]});
    if(url.pathname==="/api/memory/mem-1"&&route.request().method()==="PATCH"){
      corrected=true;
      return route.fulfill({json:after});
    }
    if(url.pathname==="/api/memory/search"&&route.request().method()==="POST"){
      return route.fulfill({json:{
        answer:corrected?"We use PostgreSQL 17 for storage. [1]":"We use MySQL for storage. [1]",
        citations:[{id:"src-1",title:"Storage note",body:corrected?"Use PostgreSQL 17 for storage.":"Use MySQL for storage.",occurred_at:"2026-12-09T12:00:00Z",evidence:[{text:corrected?"Use PostgreSQL 17 for storage.":"Use MySQL for storage.",category:"direct"}]}],
        results:[],status:"supported",warning:"",context:{projects:[]},
      }});
    }
    return route.fulfill({json:url.pathname==="/api/overview"?{hasSources:true}:[]});
  });
  await page.goto("/?view=memory");
  const box=page.getByRole("searchbox",{name:"Ask your memory"});
  await box.fill("What storage engine do we use?");
  await page.getByRole("button",{name:"Search",exact:true}).click();
  await expect(page.getByText("We use MySQL for storage. [1]")).toBeVisible();
  await page.getByRole("button",{name:/Use MySQL for storage\./}).click();
  const inspector=page.getByRole("region",{name:"Selected memory"});
  await inspector.getByRole("button",{name:"Correct"}).click();
  await inspector.getByRole("textbox").fill("Use PostgreSQL 17 for storage.");
  await inspector.getByRole("button",{name:"Save memory"}).click();
  await expect(page.locator(".answer")).toHaveCount(0);
  await box.fill("What storage engine do we use?");
  await page.getByRole("button",{name:"Search",exact:true}).click();
  await expect(page.getByText("We use PostgreSQL 17 for storage. [1]")).toBeVisible();
});


test("standalone run inspector shows recorded events and file targets",async ({page})=>{
  await page.route("**/api/**",route=>{
    const path=new URL(route.request().url()).pathname;
    if(path==="/api/me")return route.fulfill({json:{id:"fixture-owner",email:"run@example.test"}});
    if(path==="/api/runs/file-run")return route.fulfill({json:{
      id:"file-run",tool:"file.edit",state:"failed",created_at:"2026-12-09T12:00:00Z",can_reconcile:true,
      payload:{file:{path:"notes.md",diff:"-old\n+new"}},payload_hash:"fixture-hash",outcome:{error:"File changed"},
      events:[{id:1,stage:"failed",created_at:"2026-12-09T12:01:00Z",data:{reason:"File changed"}}],
    }});
    if(path==="/api/runs/file-run/reconcile"){
      expect(route.request().postDataJSON()).toEqual({hash:"fixture-hash"});
      return route.fulfill({json:true});
    }
    return route.fulfill({json:path==="/api/overview"?{hasSources:true}:[]});
  });
  await page.goto("/?view=agent&action=file-run&kind=run");
  const review=page.getByRole("article",{name:"Action review"});
  await expect(review.locator("details, select")).toHaveCount(0);
  await expect(review.getByRole("region",{name:"Run recovery"})).toContainText("File changed");
  await expect(review.getByRole("button",{name:"Check outcome"})).toBeVisible();
  await review.getByRole("button",{name:"Log",exact:true}).click();
  await expect(review.getByRole("region",{name:"Run log"})).toContainText("Failed · Edit document");
  await expect(review.getByRole("button",{name:"Check outcome"})).toBeVisible();
  await review.getByRole("button",{name:"Files",exact:true}).click();
  await expect(review.getByRole("region",{name:"Run files"})).toContainText("notes.md");
  await expect(review.getByRole("region",{name:"Run files"})).toContainText("+new");
  await expect(review.getByRole("button",{name:"Check outcome"})).toBeVisible();
  const check=page.waitForRequest("**/api/runs/file-run/reconcile");
  await review.getByRole("button",{name:"Check outcome"}).click();
  await check;
});

test("draft thread reply actions remain active after promoting to a saved thread",async ({page})=>{
  const firstThread="11111111-1111-4111-8111-111111111111";
  const secondThread="22222222-2222-4222-8222-222222222222";
  const createdRun="33333333-3333-4333-8333-333333333333";
  let threads:{id:string;title:string;turn_count:number}[]=[];
  await page.route("**/api/**",async route=>{
    const url=new URL(route.request().url());
    const method=route.request().method();
    if(url.pathname==="/api/me")return route.fulfill({json:{id:"fixture-owner",email:"draft@example.test"}});
    if(url.pathname==="/api/assistant/threads")return route.fulfill({json:threads});
    if(url.pathname==="/api/assistant/turns")return route.fulfill({json:[]});
    if(url.pathname==="/api/assistant/turn"&&method==="POST"){
      const {message}=route.request().postDataJSON();
      if(message.includes("task")){
        const thread={id:firstThread,title:"Create task draft",turn_count:1};
        threads=[thread];
        return route.fulfill({json:{answer:"Create the task?",taskTitle:"Follow up on draft",turnId:1,thread}});
      }
      const thread={id:secondThread,title:"Prepare work draft",turn_count:1};
      threads=[thread,...threads];
      return route.fulfill({json:{answer:"Ready to prepare this work.",work:{title:"Atlas parser",task:"task-1"},turnId:2,thread}});
    }
    if(url.pathname==="/api/tasks"&&method==="POST")return route.fulfill({json:{id:"task-99"}});
    if(url.pathname==="/api/tasks/task-99")return route.fulfill({json:{
      id:"task-99",title:"Follow up on draft",status:"open",kind:"task",origin:"manual",
      evidence:[],workflows:[],dependencies:[],review_evidence:[],related:[],history:[],
    }});
    if(url.pathname==="/api/runs"&&method==="POST")return route.fulfill({json:{id:createdRun}});
    if(url.pathname==="/api/runs/"+createdRun)return route.fulfill({json:{
      id:createdRun,tool:"task.update",state:"approval",created_at:"2026-12-14T00:00:00Z",
      payload_hash:"fixture-run-hash",payload:{status:"in_progress",body:"Start working on Atlas parser."},
    }});
    return route.fulfill({json:url.pathname==="/api/overview"?{hasSources:true}:url.pathname==="/api/proactive/briefing"?{suggestions:[]}:url.pathname==="/api/settings"?{}:[]});
  });

  await page.goto("/");
  const input=page.getByLabel("Ask Continuum");
  await input.fill("Remind me about a task");
  await page.getByRole("button",{name:"Ask",exact:true}).click();
  await expect(page).toHaveURL(new RegExp("thread="+firstThread));
  await page.getByRole("button",{name:"Create task",exact:true}).click();
  await expect(page.getByRole("button",{name:"Create task",exact:true})).toHaveCount(0);
  await expect(page.getByText("I created the task.",{exact:true})).toBeVisible();
  await expect(page.getByRole("dialog",{name:"Follow up on draft"})).toBeVisible();
  await page.keyboard.press("Escape");

  await page.getByRole("button",{name:"New thread",exact:true}).click();
  await input.fill("Prepare Atlas parser work");
  await page.getByRole("button",{name:"Ask",exact:true}).click();
  await expect(page).toHaveURL(new RegExp("thread="+secondThread));
  await page.getByRole("button",{name:"Prepare this work",exact:true}).click();
  await expect(page.getByRole("article",{name:"Action review"})).toBeVisible();
  await expect(page.getByText("Start working on Atlas parser.")).toBeVisible();
});

test("Home Retry preserves requestId after a dropped submission response",async ({page})=>{
  const threadId="11111111-1111-4111-8111-111111111111";
  const requestIds:string[]=[];
  let attempts=0;
  await page.route("**/api/**",async route=>{
    const url=new URL(route.request().url());
    if(url.pathname==="/api/me")return route.fulfill({json:{id:"fixture-owner",email:"retry@example.test"}});
    if(url.pathname==="/api/assistant/threads")return route.fulfill({json:[]});
    if(url.pathname==="/api/assistant/turns")return route.fulfill({json:[]});
    if(url.pathname==="/api/assistant/turn"&&route.request().method()==="POST"){
      const body=route.request().postDataJSON() as {requestId?:string};
      if(body.requestId)requestIds.push(body.requestId);
      attempts++;
      if(attempts===1)return route.fulfill({status:503,json:{error:"Temporary connection error"}});
      return route.fulfill({json:{answer:"Recovered answer",turnId:1,thread:{id:threadId,title:"Retry test",turn_count:1}}});
    }
    return route.fulfill({json:url.pathname==="/api/overview"?{hasSources:true}:url.pathname==="/api/proactive/briefing"?{suggestions:[]}:url.pathname==="/api/settings"?{}:[]});
  });
  await page.goto("/");
  const input=page.getByLabel("Ask Continuum");
  await expect(input).toBeVisible();
  await input.fill("Check status");
  await page.getByRole("button",{name:"Ask",exact:true}).click();
  await expect(page.getByText(/Temporary connection error/)).toBeVisible();
  await page.getByRole("button",{name:"Retry",exact:true}).click();
  await expect(page.getByText("Recovered answer",{exact:true})).toBeVisible();
  expect(requestIds.length).toBe(2);
  expect(requestIds[0]).toBe(requestIds[1]);
});

test("Home can check an uncertain Calendar outcome after cancelling remaining steps",async ({page})=>{
  const id="11111111-1111-4111-8111-111111111111";
  const endpoint="/api/workflows/"+id;
  const approved={hash:"approved-plan",version:1};
  let checked=false;
  await page.route("**/api/**",async route=>{
    const {pathname}=new URL(route.request().url());
    if(pathname==="/api/me")return route.fulfill({json:{id:"fixture-owner",email:"recovery@example.test"}});
    if(pathname==="/api/assistant/turns")return route.fulfill({json:[]});
    if(pathname==="/api/assistant/turn")return route.fulfill({json:{turnId:1,workflow:id}});
    if(pathname===endpoint+"/reconcile"){
      expect(route.request().method()).toBe("POST");
      expect(route.request().postDataJSON()).toEqual({...approved,step:2});
      checked=true;
      return route.fulfill({json:true});
    }
    if(pathname===endpoint)return route.fulfill({json:{
      id,goal:"Prepare the project review",version:approved.version,plan_hash:approved.hash,
      state:checked?"cancelled":"waiting",cancelled_at:"2026-12-19T12:00:00Z",evidence:{},
      steps:[
        {id:"saved-file",tool:"file.create",state:"verified",workflow_step:1,payload:{file:{path:"work/review.md"}}},
        {id:"review-event",tool:"calendar.create",state:checked?"verified":"uncertain",workflow_step:2,
          workflow_retries:0,can_check_after_cancel:true,payload:{title:"Review Atlas",calendar:"primary"}},
        {id:"skipped-file",tool:"file.create",state:"cancelled",workflow_step:3,payload:{file:{path:"work/follow-up.md"}}},
      ],
    }});
    return route.fulfill({json:pathname==="/api/overview"?{hasSources:true}:pathname==="/api/proactive/briefing"?{suggestions:[]}:pathname==="/api/settings"?{}:[]});
  });
  await page.goto("/");
  await page.getByLabel("Ask Continuum").fill("Prepare the project review");
  await page.getByRole("button",{name:"Ask",exact:true}).click();
  const review=page.getByRole("article",{name:"Action review"});
  await expect(review.getByRole("status")).toHaveText("Awaiting check");
  await expect(review.getByText("1 of 3 changes verified.",{exact:false})).toBeVisible();
  await expect(review.getByRole("button",{name:"Cancel remaining steps"})).toHaveCount(0);
  await expect(review.getByRole("button",{name:"Retry failed step"})).toHaveCount(0);
  await review.getByRole("button",{name:"Check calendar outcome"}).click();
  await expect(review.getByRole("status")).toHaveText("Cancelled");
  expect(checked).toBe(true);
});

test("reloading a revised thread renders the replacement workflow version and status",async ({page})=>{
  const threadId="22222222-2222-4222-8222-222222222222";
  const v1="33333333-3333-4333-8333-333333333333";
  const v2="44444444-4444-4444-8444-444444444444";
  const targetCal="classroom104807362314647421435@group.calendar.google.com";
  let revised=false;
  const errors:string[]=[];
  page.on("pageerror",e=>errors.push(e.message));
  page.on("console",m=>{if(m.type()==="error")errors.push(m.text());});
  await page.route("**/api/**",async route=>{
    const {pathname}=new URL(route.request().url());
    if(pathname==="/api/me")return route.fulfill({json:{id:"fixture-owner",email:"reload@example.test"}});
    if(pathname==="/api/assistant/threads")return route.fulfill({json:[{id:threadId,title:"Calendar edit thread",updated_at:"2026-12-28T22:45:00Z",turn_count:1}]});
    if(pathname==="/api/assistant/turns")return route.fulfill({json:[{
      id:9,question:"Create Continuum P0-03 Live Manual",
      reply:{answer:"I prepared this for your review.",workflow:revised?v2:v1},
    }]});
    if(pathname===`/api/workflows/${v1}`)return route.fulfill({json:{
      id:v1,goal:"Create Continuum P0-03 Live Manual",version:1,plan_hash:"hash-v1",state:"cancelled",evidence:{},
      steps:[{id:"step-v1",tool:"calendar.create",state:"cancelled",workflow_step:1,
        payload:{title:"Continuum P0-03 Live Manual",calendar:"primary",start:"2030-06-15T16:00:00Z",end:"2030-06-15T16:30:00Z",timezone:"UTC"}}],
    }});
    if(pathname===`/api/workflows/${v2}`)return route.fulfill({json:{
      id:v2,goal:"Create Continuum P0-03 Live Manual",version:2,replaces:v1,plan_hash:"hash-v2",state:"completed",
      approved_hash:"hash-v2",evidence:{},
      steps:[{id:"step-v2",tool:"calendar.create",state:"verified",workflow_step:1,
        payload:{title:"Continuum P0-03 Live Manual",calendar:targetCal,start:"2030-06-15T16:00:00Z",end:"2030-06-15T16:30:00Z",timezone:"UTC"},
        outcome:{verification:"Event exists in the selected calendar"}}],
    }});
    return route.fulfill({json:pathname==="/api/overview"?{hasSources:true}:pathname==="/api/proactive/briefing"?{suggestions:[]}:pathname==="/api/settings"?{approvalPolicy:"ask"}:[]});
  });

  await page.goto(`/?view=threads&thread=${threadId}`);
  const before=page.getByRole("article",{name:"Action review"});
  await expect(before.getByRole("status")).toHaveText("Cancelled");
  await expect(before).toContainText("Primary calendar");

  revised=true;
  await page.reload();
  const after=page.getByRole("article",{name:"Action review"});
  await expect(after.getByRole("status")).toHaveText("Complete");
  await expect(after).toContainText("Version 2");
  await expect(after).toContainText(targetCal);
  await expect(after).not.toContainText("Primary calendar");
  expect(errors).toEqual([]);
});

test("Knowledge capture distinguishes provenance, promotes thread turns, and confirms forget",async ({page})=>{
  const threadId="22222222-2222-4222-8222-222222222222";
  const projectId="33333333-3333-4333-8333-333333333333";
  const thread={id:threadId,title:"Capture thread",project:projectId,turn_count:1};
  let memories=[
    {id:"mem-inferred",statement:"May prefer Friday syncs",category:"preference",provenance:"inference",confidence:0.65,created_at:"2026-12-10T12:00:00Z"},
    {id:"mem-claim",statement:"Assistant suggested MongoDB",category:"semantic",provenance:"assistant_claim",confidence:0.5,created_at:"2026-12-10T13:00:00Z"},
  ];
  let forgotten=false;
  let promotedPayload:Record<string,unknown>|undefined;
  await page.route("**/api/**",async route=>{
    const url=new URL(route.request().url());
    const method=route.request().method();
    if(url.pathname==="/api/me")return route.fulfill({json:{id:"fixture-owner",email:"capture@example.test"}});
    if(url.pathname==="/api/projects")return route.fulfill({json:[{id:projectId,name:"Atlas",evidence_count:1}]});
    if(url.pathname==="/api/memory"&&url.searchParams.get("view")==="review")return route.fulfill({json:[]});
    if(url.pathname==="/api/memory"&&method==="GET")return route.fulfill({json:memories});
    if(url.pathname==="/api/memory"&&method==="POST"){
      const body=route.request().postDataJSON() as {statement:string;title?:string;kind?:string;project?:string};
      const created={id:"mem-note-1",source:"src-note-1",source_title:body.title||"Saved note",url:"/?view=memory&source=src-note-1",statement:body.statement,category:"semantic",provenance:"user",confidence:1,fact_project:"atlas",created_at:"2026-12-18T12:00:00Z"};
      memories=[created,...memories];
      return route.fulfill({json:created});
    }
    if(url.pathname==="/api/memory/mem-note-1"&&method==="DELETE"){
      forgotten=true;
      memories=memories.filter(item=>item.id!=="mem-note-1");
      return route.fulfill({json:1});
    }
    if(url.pathname==="/api/assistant/threads")return route.fulfill({json:[thread]});
    if(url.pathname==="/api/assistant/turns")return route.fulfill({json:[]});
    if(url.pathname==="/api/assistant/turn"&&method==="POST"){
      const body=route.request().postDataJSON() as {message:string};
      if(body.message.toLowerCase().includes("forget")){
        return route.fulfill({json:{
          answer:"Forget this saved memory: “Atlas freeze starts Dec 20.”?",
          question:true,
          forget:{id:"mem-note-1",source:"src-note-1",statement:"Atlas freeze starts Dec 20."},
          turnId:42,thread,
        }});
      }
      return route.fulfill({json:{answer:"Noted that topic in this chat.",turnId:41,thread}});
    }
    if(url.pathname==="/api/assistant/turns/41/promote"&&method==="POST"){
      promotedPayload=route.request().postDataJSON() as Record<string,unknown>;
      return route.fulfill({json:{id:"mem-turn-1",source:"src-turn-1",url:"/?view=memory&source=src-turn-1"}});
    }
    return route.fulfill({json:url.pathname==="/api/overview"?{hasSources:true}:url.pathname==="/api/proactive/briefing"?{suggestions:[]}:url.pathname==="/api/settings"?{}:[]});
  });

  await page.goto("/?view=memory");
  await expect(page.getByText(/Inferred/)).toBeVisible();
  await expect(page.getByText(/Assistant note \(unconfirmed\)/)).toBeVisible();
  await page.getByRole("button",{name:"Add note",exact:true}).click();
  await page.getByLabel("Title (optional)").fill("Release freeze");
  await page.getByLabel("Project (optional)").selectOption(projectId);
  await page.getByLabel("Statement",{exact:true}).fill("Atlas freeze starts Dec 20.");
  await page.getByRole("button",{name:"Save memory",exact:true}).click();
  await expect(page.getByRole("region",{name:"Selected memory"})).toContainText("Added by you · Release freeze · atlas");

  await page.goto("/?view=threads&thread="+threadId);
  const input=page.getByLabel("Ask Continuum");
  await input.fill("Atlas beta ships Friday.");
  await page.getByRole("button",{name:"Ask",exact:true}).click();
  await expect(page.getByText("Noted that topic in this chat.",{exact:true})).toBeVisible();
  await page.getByRole("button",{name:"Save to memory",exact:true}).click();
  const promoteForm=page.getByRole("form",{name:"Save turn to memory"});
  await expect(promoteForm.getByLabel("Include assistant reply as unconfirmed note")).not.toBeChecked();
  await expect(promoteForm.getByRole("combobox",{name:"Project",exact:true})).toHaveValue(projectId);
  await promoteForm.getByRole("combobox",{name:"Project",exact:true}).selectOption({label:"Personal / All"});
  await promoteForm.getByRole("button",{name:"Save to Memory",exact:true}).click();
  await expect(page.getByRole("link",{name:"Saved to Memory"})).toBeVisible();
  expect(promotedPayload).toMatchObject({statement:"Atlas beta ships Friday.",kind:"note",project:"",includeAssistant:false});

  await input.fill("Forget my note about Atlas freeze");
  await page.getByRole("button",{name:"Ask",exact:true}).click();
  await expect(page.getByRole("button",{name:"Forget memory",exact:true})).toBeVisible();
  await page.getByRole("button",{name:"Forget memory",exact:true}).click();
  await expect(page.getByText("Forgot: “Atlas freeze starts Dec 20.”.",{exact:true})).toBeVisible();
  expect(forgotten).toBeTruthy();
});

test("Settings System health distinguishes warnings from errors and downloads redacted diagnostic bundle",async ({page})=>{
  let bundleHits=0;
  await page.route("**/api/**",route=>{
    const url=new URL(route.request().url());
    if(url.pathname==="/api/me")return route.fulfill({json:{id:"owner-diag",email:"owner@example.test"}});
    if(url.pathname==="/api/settings")return route.fulfill({json:{timezone:"America/Los_Angeles",inference:"ollama",model:"",embeddingModel:"",retentionDays:365,syncMinutes:20,dailyCents:100,codingProvider:"codex",codingMinutes:10,approvalPolicy:"ask"}});
    if(url.pathname==="/api/connections")return route.fulfill({json:[{id:"c1",provider:"github",account:"rokohli",scopes:"repo",status:"connected",error:"reconnect required",needs_reconnect:true,config:{}}]});
    if(url.pathname==="/api/diagnostics"){
      return route.fulfill({json:{
        status:"error",
        revision:"rev123",
        schema:"031.sql",
        models:{requests:4,tokens:1200,reservedCents:0,failures:1,averageLatencyMs:420},
        jobs:[{kind:"sync",attempts:2,active:false,error:"oauth [REDACTED_TOKEN]",provider:"github",created_at:"2026-12-23T01:00:00Z"}],
        subsystems:[
          {id:"migrations",name:"Migrations",status:"ok",summary:"Schema 031.sql (31/31 applied)"},
          {id:"sync",name:"Sync age",status:"error",summary:"1 connected source(s) blocked or require reconnect"},
          {id:"queues",name:"Queues",status:"error",summary:"1 failed jobs require attention"},
          {id:"runner",name:"Runner registry",status:"warning",summary:"Runner heartbeat stale (240s ago)"},
          {id:"models",name:"Model readiness",status:"warning",summary:"1 failures in 4 requests today",detail:"4 reqs · 1200 tokens · 420 ms avg"},
          {id:"storage",name:"Storage",status:"ok",summary:"DB 12.4 MiB · 40 active sources"},
          {id:"backup",name:"Last verified backup",status:"warning",summary:"Last verified backup is 18 days old"},
        ],
      }});
    }
    if(url.pathname==="/api/diagnostics/bundle"){
      bundleHits++;
      return route.fulfill({json:{
        generated_at:"2026-12-24T04:00:00Z",
        status:"error",
        redactions:["credentials","oauth_tokens","bearer_tokens"],
        audit:[{id:1,event:"Rotated token [REDACTED_TOKEN]",created_at:"2026-12-23T01:00:00Z"}],
      }});
    }
    if(url.pathname==="/api/audit")return route.fulfill({json:[{id:1,event:"Signed in",created_at:"2026-12-23T01:00:00Z"}]});
    if(url.pathname==="/api/proactive/settings")return route.fulfill({json:{enabled:false,sources:[],confidence:70,cadenceMinutes:60,prepare:false,personalize:false}});
    return route.fulfill({json:url.pathname==="/api/overview"?{hasSources:true}:url.pathname==="/api/proactive/briefing"?{suggestions:[]}:[]});
  });

  await page.goto("/?view=settings#models-privacy");
  const health=page.getByRole("region",{name:"System health"});
  await expect(health).toBeVisible();
  await expect(health.locator(".state-error").first()).toContainText("Error");
  const subsystemList=health.getByRole("list",{name:"Subsystem health"});
  await expect(subsystemList).toContainText("Migrations");
  await expect(subsystemList).toContainText("1 connected source(s) blocked or require reconnect");
  await expect(subsystemList).toContainText("Runner heartbeat stale (240s ago)");
  await expect(subsystemList.locator(".state-ok")).toHaveCount(2);
  await expect(subsystemList.locator(".state-warning")).toHaveCount(3);
  await expect(subsystemList.locator(".state-error")).toHaveCount(2);

  await page.getByRole("link",{name:"Advanced",exact:true}).click();
  await page.getByRole("button",{name:"Diagnostics and audit log",exact:true}).click();
  await expect(page.getByRole("list",{name:"Subsystem diagnostics"})).toContainText("Last verified backup is 18 days old");
  const [download]=await Promise.all([
    page.waitForEvent("download"),
    page.getByRole("button",{name:"Download diagnostic bundle",exact:true}).click(),
  ]);
  expect(download.suggestedFilename()).toMatch(/^continuum-diagnostics-.*\.json$/);
  expect(bundleHits).toBe(1);
});

test("Settings AI and models surfaces discovered models, embedding identity, dimension isolation, and reindex progress",async ({page})=>{
  let currentSettings={
    timezone:"America/Los_Angeles",
    inference:"ollama",
    model:"qwen3:4b",
    embeddingModel:"all-minilm",
    retentionDays:365,
    syncMinutes:20,
    dailyCents:100,
    codingProvider:"codex",
    codingMinutes:10,
    approvalPolicy:"ask",
  };
  let indexedSources=12;
  let embedStatus="rebuilding";
  let reindexRequests=0;

  await page.route("**/api/**",async route=>{
    const url=new URL(route.request().url());
    if(url.pathname==="/api/me")return route.fulfill({json:{id:"owner-models",email:"models@example.test"}});
    if(url.pathname==="/api/settings"&&route.request().method()==="PATCH"){
      const body=route.request().postDataJSON() as Record<string,unknown>;
      currentSettings={
        ...currentSettings,
        model:typeof body.model==="string"?body.model:currentSettings.model,
        embeddingModel:typeof body.embeddingModel==="string"?body.embeddingModel:currentSettings.embeddingModel,
      };
      if(body.reindex===true){
        reindexRequests++;
        indexedSources=24;
        embedStatus="ready";
      }
      return route.fulfill({json:currentSettings});
    }
    if(url.pathname==="/api/settings"){
      if(url.searchParams.get("lifecycle")==="1"){
        return route.fulfill({json:{
          ...currentSettings,
          lifecycle:{
            ollamaReachable:true,
            ollamaEndpoint:"http://127.0.0.1:11434",
            memoryBudgetBytes:3758096384,
            recommendedModel:"qwen3:4b",
            chatModels:[
              {name:"qwen3:4b",sizeBytes:2497293931,fitsMemoryBudget:true,recommended:true},
              {name:"qwen2.5:3b",sizeBytes:1929912432,fitsMemoryBudget:true},
            ],
            embeddingModels:[
              {name:"all-minilm:latest",sizeBytes:45960996,embeddingLength:384,fitsMemoryBudget:true},
              {name:"nomic-embed-text:latest",sizeBytes:274302450,embeddingLength:768,fitsMemoryBudget:true},
            ],
            selectedModel:{configured:currentSettings.model,effective:currentSettings.model||"qwen3:4b",status:"ready",message:"Ready."},
            embedding:{
              configured:currentSettings.embeddingModel,
              identity:"ollama:all-minilm:latest@1b226e2802dbb772b5fc32a58f103ca1804ef7501331012de126ab22f67475ef",
              status:embedStatus,
              dimension:384,
              totalSources:24,
              indexedSources,
              pendingSources:24-indexedSources,
              mismatchedSources:0,
              percent:Math.round((indexedSources*100)/24),
              activeJobs:embedStatus==="rebuilding"?1:0,
              failedJobs:0,
              storedGroups:[
                {model:"ollama:all-minilm:latest@1b226e2802dbb772b5fc32a58f103ca1804ef7501331012de126ab22f67475ef",dimensions:384,count:indexedSources},
                {model:"demo-hash-v1",dimensions:128,count:10},
              ],
              message:embedStatus==="rebuilding"?"Rebuilding embeddings (12/24 sources indexed). Keyword retrieval remains active.":"Ready (384-dim vectors, 24/24 sources indexed).",
            },
          },
        }});
      }
      return route.fulfill({json:currentSettings});
    }
    if(url.pathname==="/api/diagnostics"){
      return route.fulfill({json:{models:{requests:2,tokens:800,reservedCents:0,failures:0,averageLatencyMs:310}}});
    }
    return route.fulfill({json:url.pathname==="/api/overview"?{hasSources:true}:url.pathname==="/api/proactive/briefing"?{suggestions:[]}:[]});
  });

  await page.goto("/?view=settings#models");
  await expect(page.getByRole("heading",{name:"Local models & embeddings"})).toBeVisible();
  await expect(page.locator("#main-content").locator("details, select")).toHaveCount(0);
  await expect(page.getByRole("button",{name:/qwen3:4b.*Recommended/})).toBeVisible();
  await expect(page.getByRole("button",{name:/nomic-embed-text:latest.*768d/})).toBeVisible();
  await expect(page.getByText("ollama:all-minilm:latest@1b226e2802dbb772b5fc32a58f103ca1804ef7501331012de126ab22f67475ef").first()).toBeVisible();
  await expect(page.getByText("384 dims")).toBeVisible();
  await expect(page.getByLabel("Embedding index · 12 / 24 (50%)")).toBeVisible();
  await expect(page.getByRole("list",{name:"Stored vector indexes"})).toContainText("128d · 10 sources");

  await page.getByRole("button",{name:/qwen2\.5:3b/}).click();
  await expect(page.getByLabel("Reasoning model")).toHaveValue("qwen2.5:3b");

  await page.getByRole("button",{name:"Rebuild embeddings",exact:true}).click();
  await expect.poll(()=>reindexRequests).toBe(1);
  await expect(page.getByLabel("Embedding index · 24 / 24 (100%)")).toBeVisible();
});

test("Settings Computer-use safety gate supports emergency stop, clear, and host revocation",async ({page})=>{
  let policy={
    browserEnabled:false,desktopEnabled:false,allowWrites:false,allowDownloads:false,allowUploads:false,
    isolatedProfile:true,credentialMode:"owner_takeover_only",allowedOrigins:[],allowedApps:[],maxDownloadBytes:1048576,
    emergencyStop:false,stopReason:"",policyVersion:1,pairedHosts:1,runtimeAvailable:false,
  };
  const putBodies:{clearEmergencyStop?:boolean;maxDownloadBytes?:number}[]=[];
  let hosts=[
    {id:"11111111-1111-4111-8111-111111111111",label:"MacBook Pro",profileId:"continuum-work",status:"paired",browserAllowed:true,desktopAllowed:false},
  ];
  await page.route("**/api/**",async route=>{
    const url=new URL(route.request().url());
    const method=route.request().method();
    if(url.pathname==="/api/me")return route.fulfill({json:{id:"owner-cu",email:"owner@example.test"}});
    if(url.pathname==="/api/settings")return route.fulfill({json:{timezone:"America/Los_Angeles",inference:"ollama",model:"",embeddingModel:"",retentionDays:365,syncMinutes:20,dailyCents:100,codingProvider:"codex",codingMinutes:10,approvalPolicy:"full"}});
    if(url.pathname==="/api/computer-use/policy"){
      if(method==="PUT"){
        const body=route.request().postDataJSON() as {clearEmergencyStop?:boolean;maxDownloadBytes?:number};
        putBodies.push(body);
        policy={
          ...policy,
          maxDownloadBytes:body.maxDownloadBytes??5242880,
          emergencyStop:body.clearEmergencyStop?false:policy.emergencyStop,
          stopReason:body.clearEmergencyStop?"":policy.stopReason,
          policyVersion:policy.policyVersion+1,
        };
      }
      return route.fulfill({json:policy});
    }
    if(url.pathname==="/api/computer-use/stop"&&method==="POST"){
      policy={...policy,emergencyStop:true,stopReason:"Owner engaged emergency stop from Settings",policyVersion:policy.policyVersion+1};
      return route.fulfill({json:policy});
    }
    if(url.pathname==="/api/computer-use/hosts"){
      return route.fulfill({json:hosts});
    }
    if(url.pathname==="/api/computer-use/hosts/11111111-1111-4111-8111-111111111111"&&method==="DELETE"){
      hosts=hosts.map(h=>({...h,status:"revoked"}));
      policy={...policy,pairedHosts:0,policyVersion:policy.policyVersion+1};
      return route.fulfill({json:hosts[0]});
    }
    if(url.pathname==="/api/diagnostics")return route.fulfill({json:{status:"ok",subsystems:[],models:{requests:0,tokens:0,reservedCents:0,failures:0,averageLatencyMs:0},jobs:[]}});
    if(url.pathname==="/api/proactive/settings")return route.fulfill({json:{enabled:false,sources:[],confidence:70,cadenceMinutes:60,prepare:false,personalize:false}});
    return route.fulfill({json:url.pathname==="/api/overview"?{hasSources:true}:url.pathname==="/api/proactive/briefing"?{suggestions:[]}:[]});
  });

  await page.goto("/?view=settings#models-privacy");
  const gate=page.getByRole("region",{name:"Computer-use safety gate"});
  await expect(gate).toBeVisible();
  await expect(gate).toContainText("Gated & disabled");
  await expect(gate).toContainText("Isolated profile · Owner takeover only");
  await expect(gate.getByRole("list",{name:"Paired computer-use hosts"})).toContainText("MacBook Pro");

  await gate.getByRole("button",{name:"Engage emergency stop",exact:true}).click();
  await expect(gate).toContainText("Emergency stop active");

  await gate.getByRole("button",{name:"Revoke host",exact:true}).click();
  await expect(gate.getByRole("list",{name:"Paired computer-use hosts"})).toHaveCount(0);

  await gate.getByRole("button",{name:"Clear emergency stop",exact:true}).click();
  await expect(gate).toContainText("Gated & disabled");
  expect(putBodies.at(-1)?.maxDownloadBytes).toBe(1048576);
  expect(policy.maxDownloadBytes).toBe(1048576);
});

test("scoped React Query invalidation avoids unrelated refetches when saving memory",async ({page})=>{
  const requestedPaths:string[]=[];
  const saved:{id:string;source:string;category:string;statement:string;provenance:string;confidence:number;created_at:string;title:string;provider:string}[]=[];

  await page.route("**/api/**",async route=>{
    const url=new URL(route.request().url());
    const method=route.request().method();
    requestedPaths.push(`${method} ${url.pathname}`);
    if(url.pathname==="/api/me")return route.fulfill({json:{id:"owner-qk",email:"owner@example.test"}});
    if(url.pathname==="/api/overview")return route.fulfill({json:{hasSources:true,counts:{sources:0,memories:saved.length,open_tasks:0}}});
    if(url.pathname==="/api/memory"&&method==="GET")return route.fulfill({json:saved});
    if(url.pathname==="/api/memory"&&method==="POST"){
      const body=route.request().postDataJSON() as {statement:string;kind?:string};
      const entry={
        id:"mem-"+(saved.length+1),
        source:"src-"+(saved.length+1),
        category:body.kind==="decision"?"semantic":"preference",
        statement:body.statement,
        provenance:"user",
        confidence:1,
        created_at:"2026-12-26T00:00:00Z",
        title:"Preference",
        provider:"continuum",
      };
      saved.unshift(entry);
      return route.fulfill({status:201,json:entry});
    }
    if(url.pathname==="/api/proactive/briefing")return route.fulfill({json:{enabled:false,suggestions:[]}});
    return route.fulfill({json:[]});
  });

  await page.goto("/?view=memory");
  await expect(page.getByRole("button",{name:"Add preference",exact:true})).toBeVisible();

  requestedPaths.length=0;
  await page.getByRole("button",{name:"Add preference",exact:true}).click();
  await page.getByLabel("Statement",{exact:true}).fill("Keep query invalidation strictly scoped.");
  await page.getByRole("button",{name:"Save memory",exact:true}).click();
  await expect(page.getByText("Memory saved",{exact:true})).toBeVisible();
  await expect(page.getByRole("heading",{name:"Keep query invalidation strictly scoped.",exact:true})).toBeVisible();

  expect(requestedPaths).toContain("POST /api/memory");
  expect(requestedPaths).toContain("GET /api/memory");
  expect(requestedPaths).not.toContain("GET /api/me");
  expect(requestedPaths).not.toContain("GET /api/connections");
  expect(requestedPaths).not.toContain("GET /api/assistant/threads");
});

test("correcting a source project refreshes the mounted related-entities graph",async ({page})=>{
  const projectId="11111111-2222-4444-8888-aaaaaaaaaaaa";
  const sourceId="22222222-3333-4444-8888-bbbbbbbbbbbb";
  let sourceProjects=["Alpha"];
  let related=[{id:"ent-maya",name:"Maya Lin",kind:"person",relationship:"confirmed",source:sourceId,source_title:"Design Sync"}];

  await page.route("**/api/**",async route=>{
    const url=new URL(route.request().url());
    const method=route.request().method();
    if(url.pathname==="/api/me")return route.fulfill({json:{id:"owner-graph",email:"owner@example.test"}});
    if(url.pathname==="/api/overview")return route.fulfill({json:{hasSources:true,counts:{sources:1,memories:1,open_tasks:0}}});
    if(url.pathname==="/api/projects")return route.fulfill({json:[{id:projectId,name:"Alpha"}]});
    if(url.pathname===`/api/projects/${projectId}`){
      return route.fulfill({json:{
        id:projectId,name:"Alpha",tasks:[],open_task_count:0,decisions:[],blockers:[],blocked_tasks:[],
        next_tasks:[],backlog_items:[],objectives:[],open_pulls:[],reported_follow_ups:[],
        events:sourceProjects.includes("Alpha")?[{
          id:"ev-1",source:sourceId,title:"Design Sync",statement:"Agreed to update the schema",
          occurred_at:"2026-12-26T00:00:00Z",kind:"user_note",
        }]:[],
        related:[],
      }});
    }
    if(url.pathname===`/api/entities/${projectId}/related`)return route.fulfill({json:{related,has_more:false}});
    if(url.pathname===`/api/sources/${sourceId}`){
      return route.fulfill({json:{
        id:sourceId,title:"Design Sync",kind:"user_note",body:"Notes from sync.",
        occurred_at:"2026-12-26T00:00:00Z",projects:sourceProjects,metadata:{},
      }});
    }
    if(url.pathname===`/api/sources/${sourceId}/project`&&method==="PATCH"){
      sourceProjects=["Beta"];
      related=[];
      return route.fulfill({json:{ok:true}});
    }
    if(url.pathname==="/api/proactive/briefing")return route.fulfill({json:{enabled:false,suggestions:[]}});
    return route.fulfill({json:[]});
  });

  await page.goto(`/?view=memory&project=${projectId}`);
  const timeline=page.getByRole("region",{name:"Project memory"});
  await timeline.getByText("Explore project graph",{exact:true}).click();
  const graph=timeline.getByRole("group",{name:"Project entities that share evidence"});
  await expect(graph.getByRole("button",{name:"Explore Maya Lin",exact:true})).toBeVisible();

  await timeline.getByRole("button",{name:/Agreed to update the schema/}).click();
  await timeline.getByRole("link",{name:"View evidence",exact:true}).click();
  const dialog=page.getByRole("dialog",{name:"Source evidence"});
  await dialog.getByLabel("Related project",{exact:true}).fill("Beta");
  await dialog.getByRole("button",{name:"Save project",exact:true}).click();
  await dialog.getByRole("button",{name:"Close",exact:true}).click();

  await expect(graph.getByRole("button",{name:"Explore Maya Lin",exact:true})).toHaveCount(0);
  await expect(graph.getByText("No related entities match these filters.")).toBeVisible();
});
