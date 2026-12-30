import { expect, test } from "@playwright/test";

test("everyday screens show results and source content without internal records", async ({page}) => {
  const id="fixture-action";
  const hash="fixture-approval-hash";
  let state:"approval"|"uncertain"|"verified"="approval";
  let outcomeChecks=0;
  await page.route("**/api/**",async route=>{
    const path=new URL(route.request().url()).pathname;
    switch(path) {
      case "/api/me": return route.fulfill({json:{id:"fixture-account",email:"reviewer@example.test"}});
      case "/api/overview": return route.fulfill({json:{approval:state==="approval"?1:0,hasSources:true}});
      case "/api/settings": return route.fulfill({json:{inference:"off"}});
      case "/api/proactive/briefing": return route.fulfill({json:{enabled:false,suggestions:[]}});
      case "/api/proactive/settings": return route.fulfill({json:{enabled:false,sources:[],mode:"observe"}});
      case "/api/runs": return route.fulfill({json:[{id,tool:"email.draft",state,
        execute_until:"2035-01-01T00:00:00Z",payload:{subject:"Atlas draft"}}]});
      case "/api/runs/"+id: return route.fulfill({json:{
        id,tool:"email.draft",state,account:"reviewer@example.test",
        execute_until:"2035-01-01T00:00:00Z",payload_hash:hash,provider_ref:"fixture-receipt-id",can_reconcile:state==="uncertain",
        events:state==="approval"?[]:[{id:1,stage:"queued",data:{actor:"user"}}],
        payload:{subject:"Atlas draft",to:"teammate@example.test",body:"The review is ready.",thread:"fixture-gmail-thread"},
        outcome:state==="verified"?{verification:"Gmail confirmed the saved draft",url:"https://mail.google.com/mail/#drafts",
          contentHash:"fixture-content-hash",usage:{inputTokens:123}}:undefined,
      }});
      case "/api/runs/"+id+"/approve":
        expect(route.request().postDataJSON()).toEqual({hash});
        state="uncertain";
        return route.fulfill({json:true});
      case "/api/runs/"+id+"/reconcile":
        expect(route.request().postDataJSON()).toEqual({hash});
        outcomeChecks++;
        state="verified";
        return route.fulfill({json:true});
      case "/api/connections/files/folders": return route.fulfill({status:403,json:{error:"File root not configured"}});
      case "/api/import-conversations/fixture-conversation": return route.fulfill({json:{
        title:"Atlas conversation",provider:"chatgpt",messages:[
          {id:"fixture-message",body:"The Atlas review is on Monday.",
            metadata:{Role:"assistant",Created:"2026-11-30T13:00:00Z",Node:"fixture-node",Parent:"fixture-parent"}},
        ],
      }});
      default: return route.fulfill({json:[]});
    }
  });

  await page.goto("/");
  await page.getByRole("button",{name:"Review Atlas draft"}).click();
  const review=page.getByRole("article",{name:"Action review"});
  await expect(review.getByText("teammate@example.test")).toBeVisible();
  await expect(review.getByText("The review is ready.")).toBeVisible();
  await expect(review.getByRole("link",{name:"original conversation"})).toHaveAttribute("href",/fixture-gmail-thread$/);
  await review.getByRole("button",{name:"Approve",exact:true}).click();
  await expect(review.getByRole("status")).toHaveText("Awaiting check");
  await review.getByRole("button",{name:"Check outcome",exact:true}).click();
  await expect(review.getByRole("status")).toHaveText("Verified");
  await expect(review.getByText("Approved by you")).toBeVisible();
  expect(outcomeChecks).toBe(1);
  await expect(review.getByRole("link",{name:"Open result"})).toBeVisible();
  await expect(review.getByText(/fixture-(approval-hash|receipt-id|content-hash)|inputTokens|Technical details/)).toHaveCount(0);

  await page.getByRole("dialog",{name:"Action details"}).getByRole("button",{name:"Close",exact:true}).click();
  await page.getByRole("button",{name:"Settings",exact:true}).click();
  await page.getByRole("link",{name:"Sources"}).click();
  await page.getByRole("button",{name:"Choose folders"}).click();
  const folders=page.getByRole("dialog",{name:"Local folders"});
  await expect(folders.getByRole("link",{name:"folder setup guide"})).toBeVisible();
  await expect(folders.getByText(/CONTINUUM_FILES_OWNER|fixture-account/)).toHaveCount(0);

  await page.goto("/?view=memory&conversation=fixture-conversation");
  await expect(page.getByRole("heading",{name:"Atlas conversation"})).toBeVisible();
  await expect(page.getByText("The Atlas review is on Monday.")).toBeVisible();
  await expect(page.getByText(/fixture-(node|parent)|Message details/)).toHaveCount(0);
});

test("Command menu, accurate OAuth scope wording, and disclosed Local account ID", async ({ page }) => {
  const consoleErrors: string[] = [];
  page.on("console", (msg) => {
    if (msg.type() === "error") consoleErrors.push(msg.text());
  });
  await page.route("**/api/**", async (route) => {
    const path = new URL(route.request().url()).pathname;
    switch (path) {
      case "/api/me":
        return route.fulfill({ json: { id: "fixture-account-uuid", email: "reviewer@example.test" } });
      case "/api/overview":
        return route.fulfill({ json: { approval: 0, hasSources: true } });
      case "/api/settings":
        return route.fulfill({ json: { inference: "off", approvalPolicy: "ask" } });
      case "/api/proactive/briefing":
        return route.fulfill({ json: { enabled: false, suggestions: [] } });
      case "/api/proactive/settings":
        return route.fulfill({ json: { enabled: false, sources: [], mode: "observe" } });
      case "/api/connections/files/folders":
        return route.fulfill({ status: 403, json: { error: "File root not configured" } });
      case "/api/diagnostics":
        return route.fulfill({ json: { jobs: [] } });
      case "/api/connections":
        return route.fulfill({
          json: [
            {
              id: "gmail-1",
              provider: "gmail",
              account: "reviewer@example.test",
              scopes: "https://www.googleapis.com/auth/gmail.readonly https://www.googleapis.com/auth/gmail.compose https://www.googleapis.com/auth/gmail.send",
              status: "connected",
              error: "",
              config: {},
            },
            {
              id: "cal-1",
              provider: "calendar",
              account: "reviewer@example.test",
              scopes: "https://www.googleapis.com/auth/calendar.readonly https://www.googleapis.com/auth/calendar.events",
              status: "connected",
              error: "",
              config: {},
            },
          ],
        });
      default:
        return route.fulfill({ json: [] });
    }
  });

  await page.goto("/");
  await page.getByRole("button", { name: /Search or jump to/ }).first().click();
  const cmd = page.getByRole("combobox", { name: "Search commands and projects" });
  await cmd.fill("threads");
  await expect(page.getByRole("option", { name: /Ask Continuum: “threads”/ })).toBeVisible();
  await expect(page.getByRole("option", { name: "Threads", exact: true })).toBeVisible();
  await cmd.fill("Local files");
  await page.getByRole("option", { name: "Local files", exact: true }).click();
  await expect(page.getByRole("heading", { name: "Local files", exact: true })).toBeVisible();

  await page.getByRole("button", { name: "Choose folders", exact: true }).click();
  const folders = page.getByRole("dialog", { name: "Local folders" });
  await expect(folders.getByText("fixture-account-uuid")).toHaveCount(0);
  await folders.getByRole("button", { name: /Container mount setup/ }).click();
  await expect(folders.getByText("fixture-account-uuid")).toBeVisible();
  await expect(folders.getByRole("button", { name: "Copy ID", exact: true })).toBeVisible();
  await folders.getByRole("button", { name: "Close", exact: true }).click();

  await page.getByRole("link", { name: "Sources", exact: true }).click();
  await page.getByRole("button", { name: "Manage Gmail", exact: true }).click();
  const gmail = page.getByRole("region", { name: "Gmail details" });
  await expect(gmail.getByText("Can read emails, save drafts, and send emails")).toBeVisible();
  await expect(gmail.getByRole("link", { name: "Approval mode" })).toHaveAttribute("href", "#models-privacy");

  await page.getByRole("button", { name: "Manage Google Calendar", exact: true }).click();
  const calendar = page.getByRole("region", { name: "Google Calendar details" });
  await expect(calendar.getByText("Can read, create, update, and delete events")).toBeVisible();

  expect(consoleErrors.filter((err) => /duplicate key|same key/i.test(err))).toEqual([]);
});
