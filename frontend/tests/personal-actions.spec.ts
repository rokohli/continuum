import { test, expect } from "@playwright/test";

test("reviews an exact file workflow, applies it, and reads back the result", async ({page}) => {
  const email=process.env.CONTINUUM_PHASE4_BROWSER_EMAIL;
  const password=process.env.CONTINUUM_PHASE4_BROWSER_PASSWORD;
  test.skip(!email||!password,"Requires a disposable account and writable fixture mount");

  await page.goto("/");
  await page.getByRole("button",{name:"Already have an account? Sign in"}).click();
  await page.getByLabel("Email address").fill(email!);
  await page.getByLabel("Password").fill(password!);
  await page.getByRole("button",{name:"Sign in",exact:true}).click();
  await page.getByRole("button",{name:"Settings",exact:true}).click();
  await page.getByText("Connections and folder permissions",{exact:true}).click();
  await page.getByRole("button",{name:"Choose folders",exact:true}).click();
  await page.getByLabel("Approved folder paths").fill("work");
  await page.getByRole("button",{name:"Save approved folders"}).click();
  await page.getByRole("button",{name:"Manage folders",exact:true}).click();
  await page.getByText("File write permissions",{exact:true}).click();
  await page.getByLabel("Writable folders",{exact:true}).fill("work");
  await page.getByRole("button",{name:"Save write permissions"}).click();
  await expect(page.getByText(/Write permissions updated/)).toBeVisible();
  await page.getByRole("button",{name:"Close",exact:true}).click();

  await page.getByRole("button",{name:"Activity",exact:true}).click();
  await page.getByText("More ways to work",{exact:true}).click();
  await page.getByRole("button",{name:"Plan a workflow",exact:true}).click();
  const actions=page.getByRole("dialog");
  await actions.getByLabel("Goal",{exact:true}).fill("Write my project review");
  await actions.getByRole("button",{name:"Add explicit step"}).click();
  await actions.getByLabel("File path",{exact:true}).fill("work/browser-review.md");
  await actions.getByLabel("Proposed contents",{exact:true}).fill("# Early review");
  await actions.getByRole("button",{name:"Prepare workflow",exact:true}).click();
  let review=actions.getByRole("article",{name:"Workflow review"});
  await expect(review.getByText("Ready for review",{exact:true})).toBeVisible();
  await expect(review.getByText("+# Early review",{exact:false})).toBeVisible();
  await review.getByRole("button",{name:"Revise plan"}).click();
  await actions.getByRole("textbox",{name:"Proposed contents",exact:true}).fill("# Approved project review");
  await actions.getByRole("button",{name:"Prepare workflow",exact:true}).click();
  review=actions.getByRole("article",{name:"Workflow review"});
  await expect(review.getByText(/Plan 2/)).toBeVisible();
  await review.getByRole("button",{name:"Approve exact workflow"}).click();
  await expect(review.getByText("Completed",{exact:true})).toBeVisible({timeout:18_000});
  await actions.getByText("Read a local document",{exact:true}).click();
  await actions.getByLabel("Document path",{exact:true}).fill("work/browser-review.md");
  await actions.getByRole("button",{name:"Read document",exact:true}).click();
  await expect(actions.locator("form pre").getByText("# Approved project review",{exact:true})).toBeVisible();
});
