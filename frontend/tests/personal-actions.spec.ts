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
  await page.getByRole("link",{name:"Connections and data",exact:true}).click();
  await page.getByRole("button",{name:"Choose folders",exact:true}).click();
  await page.getByRole("checkbox",{name:"work",exact:true}).check();
  await page.getByRole("checkbox",{name:"Allow Continuum to edit these folders",exact:true}).check();
  await page.getByRole("button",{name:"Save folders",exact:true}).click();

  await page.getByRole("button",{name:"Activity",exact:true}).click();
  await page.getByRole("button",{name:"Activity tools",exact:true}).click();
  await page.getByRole("button",{name:"Plan a workflow",exact:true}).click();
  const actions=page.getByRole("dialog");
  await actions.getByLabel("Goal",{exact:true}).fill("Write my project review");
  await actions.getByRole("button",{name:"Add explicit step"}).click();
  await actions.getByLabel("File path",{exact:true}).fill("work/browser-review.md");
  await actions.getByLabel("Proposed contents",{exact:true}).fill("# Early review");
  await actions.getByRole("button",{name:"Prepare workflow",exact:true}).click();
  const review=page.getByRole("article",{name:"Action review"});
  await expect(review.getByRole("status")).toHaveText("Waiting for approval");
  await expect(review.getByText("+# Early review",{exact:false})).toBeVisible();
  await review.getByRole("button",{name:"Revise"}).click();
  await page.getByRole("textbox",{name:"Proposed contents",exact:true}).fill("# Approved project review");
  await page.getByRole("button",{name:"Prepare new version",exact:true}).click();
  await expect(review.getByText(/Version 2/)).toBeVisible();
  await expect(review.getByText("Changes since version 1")).toBeVisible();
  await review.getByRole("button",{name:"Approve version 2"}).click();
  await expect(review.getByRole("status")).toHaveText("Complete",{timeout:18_000});
  await page.getByRole("dialog",{name:"Action details"}).getByRole("button",{name:"Close",exact:true}).click();
  await page.getByRole("button",{name:"Plan a workflow",exact:true}).click();
  await actions.getByText("Read a local document",{exact:true}).click();
  await actions.getByLabel("Document path",{exact:true}).fill("work/browser-review.md");
  await actions.getByRole("button",{name:"Read document",exact:true}).click();
  await expect(actions.locator("form pre").getByText("# Approved project review",{exact:true})).toBeVisible();
});
