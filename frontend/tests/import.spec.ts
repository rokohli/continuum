import { test, expect } from "@playwright/test";
import { readFile } from "node:fs/promises";
import { resolve } from "node:path";

test.afterEach(async ({page,baseURL})=>{
  await page.request.delete("/api/me",{headers:{Origin:new URL(baseURL!).origin},data:{confirmation:"DELETE"}});
});

test("imports selected ChatGPT history and a Claude memory through Settings",async({page})=>{
  await page.goto("/");
  await page.getByLabel("Email address").fill("import-"+Date.now()+"@example.test");
  await page.getByLabel("Password").fill("A synthetic local passphrase");
  await page.getByRole("button",{name:"Create account",exact:true}).click();
  await page.getByRole("button",{name:"Settings",exact:true}).click();
  await page.getByText("Import conversations",{exact:true}).click();
  const form=page.getByRole("form",{name:"Preview an AI import"});
  await form.getByLabel("Export ZIP or JSON").setInputFiles({
    name:"conversations.json",mimeType:"application/json",
    buffer:await readFile(resolve(process.cwd(),"../backend/testdata/import/chatgpt.json")),
  });
  await form.getByRole("button",{name:"Preview import"}).click();
  await page.getByRole("checkbox",{name:"Excluded fixture"}).uncheck();
  await page.getByRole("button",{name:"Start import"}).click();
  await expect(page.locator(".import-detail [role=status]")).toContainText("Completed");
  await page.getByRole("button",{name:"Review extracted memories"}).click();
  await expect(page.locator(".import-detail").getByText("I prefer Go for backend tools.")).toBeVisible();
  await page.getByRole("button",{name:"Close details"}).click();

  await form.getByLabel("Provider").selectOption("claude");
  await form.getByLabel("Data").selectOption("text");
  await form.getByRole("textbox",{name:"Memory summary",exact:true}).fill("I prefer concise profiling reports.");
  await form.getByRole("button",{name:"Preview import"}).click();
  await page.getByRole("checkbox",{name:"Memory summary",exact:true}).waitFor();
  await page.getByRole("button",{name:"Start import"}).click();
  await expect(page.locator(".import-detail [role=status]")).toContainText("Completed");

  await page.getByRole("button",{name:"Memory",exact:true}).click();
  await page.getByLabel("Ask your memory").fill("Find the ChatGPT conversation about GPU optimization");
  await page.getByRole("button",{name:"Search",exact:true}).click();
  const citation=page.locator(".answer details").getByRole("link",{name:"Open source Atlas GPU optimization"}).first();
  await expect(citation).toHaveAttribute("href",/source=/);
  await page.goto((await citation.getAttribute("href"))!);
  await expect(page.getByRole("heading",{name:"Conversation turns"})).toBeVisible();
  await expect(page.getByText("Alternate branch")).toBeVisible();

  await page.getByRole("button",{name:"Activity",exact:true}).click();
  await page.getByText("More ways to work",{exact:true}).click();
  await page.getByRole("button",{name:"Manage Open Loops",exact:true}).click();
  await page.getByLabel("Status",{exact:true}).selectOption("historical_candidate");
  await page.getByRole("button",{name:/write the GPU profiling notes/}).click();
  await expect(page.getByRole("button",{name:"Prepare action"})).toBeDisabled();
  await page.getByRole("button",{name:"Promote to open task",exact:true}).click();
  await expect(page.getByRole("dialog").locator(".state-open")).toBeVisible();
  await page.getByRole("button",{name:"Close",exact:true}).click();
  await page.getByRole("button",{name:"Settings",exact:true}).click();
  await page.getByText("Import conversations",{exact:true}).click();
  await page.locator(".history li").filter({hasText:"Claude · memory.txt"}).getByRole("button",{name:"View import"}).click();
  await page.getByRole("button",{name:"Delete import",exact:true}).click();
  await page.getByRole("button",{name:"Confirm deletion"}).click();
  await expect(page.locator(".history li").filter({hasText:"Claude · memory.txt"})).toHaveCount(0);
});
