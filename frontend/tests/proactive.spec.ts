import { expect, test } from "@playwright/test";

const settings = (page:import("@playwright/test").Page) => page.getByRole("navigation",{name:"Settings sections"});

test("opt in, review evidence, and dismiss a confirmed task suggestion", async ({page, baseURL}) => {
  await page.goto("/");
  await page.getByLabel("Email address").fill("briefing-" + Date.now() + "@example.test");
  await page.getByLabel("Password").fill("Synthetic briefing test passphrase");
  await page.getByRole("button", {name: "Create account", exact: true}).click();
  const briefing = page.getByRole("region", {name: "You might want to act"});
  await expect(page.getByLabel("Ask Continuum")).toBeVisible();
  const headers = {Origin: new URL(baseURL!).origin};
  try {
    const task = await page.request.post("/api/tasks", {
      headers, data: {title: "Review the fixture project", priority: 1},
    });
    expect(task.ok()).toBeTruthy();
    await page.getByRole("button", {name: "Settings",exact:true}).click();
    await settings(page).getByRole("link",{name:"Assistance"}).click();
    const controls = page.getByRole("region", {name: "Proactive assistance"});
    const power=controls.getByRole("switch",{name:"Proactive assistance"});
    const personalization=controls.getByLabel("Use my ratings to rank routine Home suggestions");
    await expect(personalization).not.toBeChecked();
    await personalization.check();
    await expect(personalization).toBeChecked();
    await personalization.uncheck();
    await expect(personalization).not.toBeChecked();
    await expect(power).toBeDisabled();
    await controls.getByRole("link",{name:"Manage sources"}).click();
    await page.getByRole("checkbox",{name:"Allow proactive assistance for confirmed commitments"}).check();
    await expect(page.getByText("Source permission updated.")).toBeVisible();
    await settings(page).getByRole("link",{name:"Advanced"}).click();
    const advanced=page.getByRole("region",{name:"Advanced monitoring"});
    await advanced.getByLabel("Quiet hours start").fill("");
    await advanced.getByLabel("Quiet hours end").fill("");
    await advanced.getByLabel("Show an in-app notification").check();
    await advanced.getByRole("button", {name: "Apply schedule and limits"}).click();
    await expect(advanced.getByRole("status")).toHaveText("Monitoring settings updated.");
    await settings(page).getByRole("link",{name:"Assistance",exact:true}).click();
    await power.check();
    await expect(controls.getByRole("status")).toHaveText("Assistance settings updated.");
    await page.getByRole("button", {name: "Home", exact: true}).click();
    await expect(briefing.getByText("Review the fixture project",{exact:true})).toBeVisible({timeout: 30000});
    await expect(page.getByText(/New briefing items/)).toBeVisible();
    await expect(briefing.getByRole("button",{name:"Prepare",exact:true})).toBeVisible();
    await expect(briefing.getByRole("button",{name:"Not now",exact:true})).toBeVisible();
    await page.getByRole("button",{name:/Full briefing/}).click();
    await briefing.getByRole("button",{name:/Review the fixture project/}).click();
    const details=page.getByRole("complementary",{name:"Finding details"});
    await details.getByRole("button", {name: "View commitment"}).click();
    const taskDialog = page.getByRole("dialog");
    await expect(taskDialog.getByText("Review the fixture project", {exact: true})).toBeVisible();
    await taskDialog.getByRole("button", {name: "Close", exact: true}).click();
    await details.getByRole("button", {name: "Plan next action"}).click();
    await expect(page.getByRole("textbox", {name: "Goal", exact: true})).toHaveValue("Follow up on Review the fixture project");
    await page.getByRole("dialog").getByRole("button",{name:"Close",exact:true}).click();
    await details.getByRole("button", {name: "Useful",exact:true}).click();
    await expect(details.getByText("Marked useful", {exact: true})).toBeVisible();
    await details.getByText("More feedback",{exact:true}).click();
    await details.getByRole("button", {name: "Don’t suggest again", exact: true}).click();
    await expect(briefing.getByText("Review the fixture project",{exact:true})).toHaveCount(0);
    await page.getByRole("button", {name: "Settings",exact:true}).click();
    await settings(page).getByRole("link",{name:"Assistance"}).click();
    await controls.getByRole("radio",{name:"Surface updates and prepare actions for my review"}).check();
    await expect(controls.getByRole("status")).toHaveText("Assistance settings updated.");
    await controls.getByRole("radio",{name:"Surface important updates"}).check();
    await expect(controls.getByRole("status")).toHaveText("Assistance settings updated.");
    await power.uncheck();
    await expect(controls.getByRole("status")).toHaveText("Assistance settings updated.");
    await expect(power).not.toBeChecked();
    await expect(controls.locator("details,select")).toHaveCount(0);
    await settings(page).getByRole("link",{name:"Advanced"}).click();
    await advanced.getByText("Private feedback and processing metrics").click();
    await expect(advanced.getByText("Suggestions accepted", {exact: true}).locator("..")).toContainText("1");
    await expect(advanced.getByText("Suggestions dismissed", {exact: true}).locator("..")).toContainText("1");
  } finally {
    await page.request.delete("/api/me", {headers, data: {confirmation: "DELETE"}});
  }
});

test("the observation trial records feedback without completing the commitment", async ({page, baseURL}) => {
  await page.goto("/");
  await page.getByLabel("Email address").fill("observation-" + Date.now() + "@example.test");
  await page.getByLabel("Password").fill("Synthetic observation test passphrase");
  await page.getByRole("button", {name: "Create account", exact: true}).click();
  const headers = {Origin: new URL(baseURL!).origin};
  const controls = page.getByRole("region", {name: "Proactive assistance"});
  const advanced=page.getByRole("region",{name:"Advanced monitoring"});
  const briefing = page.getByRole("region", {name: "You might want to act"});
  const title = "Verify the trial fixture";
  await expect(page.getByLabel("Ask Continuum")).toBeVisible();
  try {
    const task = await page.request.post("/api/tasks", {headers, data: {title, priority: 1}});
    expect(task.ok()).toBeTruthy();
    const {id} = await task.json();
    await page.getByRole("button", {name: "Settings",exact:true}).click();
    await settings(page).getByRole("link",{name:"Sources"}).click();
    await page.getByRole("checkbox",{name:"Allow proactive assistance for confirmed commitments"}).check();
    await expect(page.getByText("Source permission updated.")).toBeVisible();
    await settings(page).getByRole("link",{name:"Advanced"}).click();
    await advanced.getByRole("checkbox",{name:"Run the observation trial"}).check();
    await expect(advanced.getByRole("status")).toHaveText("Monitoring settings updated.");
    await advanced.getByLabel("Quiet hours start").fill("");
    await advanced.getByLabel("Quiet hours end").fill("");
    await advanced.getByRole("button", {name: "Apply schedule and limits"}).click();
    await expect(advanced.getByRole("status")).toHaveText("Monitoring settings updated.");
    await settings(page).getByRole("link",{name:"Assistance",exact:true}).click();
    await controls.getByRole("switch",{name:"Proactive assistance"}).check();
    await expect(controls.getByRole("status")).toHaveText("Assistance settings updated.");
    await page.getByRole("button", {name: "Home", exact: true}).click();
    await expect(briefing.getByText(title, {exact: true})).toBeVisible({timeout: 30000});
    await briefing.getByRole("button",{name:"Not now",exact:true}).click();
    await expect(briefing.getByText(title,{exact:true})).toHaveCount(0);
    await page.getByRole("button",{name:/Full briefing/}).click();
    await briefing.getByRole("button",{name:new RegExp(title)}).click();
    const details=page.getByRole("complementary",{name:"Finding details"});
    await expect(details.getByRole("button", {name: "Plan next action"})).toHaveCount(0);
    const ratingRequest = page.waitForRequest(request =>
      request.method() === "POST" && new URL(request.url()).pathname.startsWith("/api/proactive/suggestions/"));
    await details.getByRole("button", {name: "Useful", exact: true}).click();
    expect((await ratingRequest).postDataJSON()).toMatchObject({decision: "useful", revision: expect.stringMatching(/^[a-f0-9]{64}$/)});
    await expect(details.getByText("Marked useful", {exact: true})).toBeVisible();
    await details.getByText("More feedback",{exact:true}).click();
    await details.getByRole("button", {name: "Already resolved"}).click();
    await expect(briefing.getByText(title, {exact: true})).toHaveCount(0);
    const current = await page.request.get("/api/tasks/" + id);
    expect(current.ok()).toBeTruthy();
    expect((await current.json()).status).toBe("open");
    await page.getByRole("button", {name: "Settings", exact: true}).click();
    await settings(page).getByRole("link",{name:"Advanced"}).click();
    await advanced.getByText("Observation ratings", {exact: true}).click();
    const rating = advanced.getByRole("group", {name:title,exact:true});
    await expect(rating.getByRole("radio",{name:"Already resolved"})).toBeChecked();
    const historyRequest = page.waitForRequest(request =>
      request.method() === "POST" && new URL(request.url()).pathname.startsWith("/api/proactive/suggestions/"));
    await rating.getByRole("radio",{name:"Clear rating"}).click();
    expect((await historyRequest).postDataJSON()).toMatchObject({decision: "clear", ratingRevision: expect.stringMatching(/^[a-f0-9]{64}$/)});
    await expect(rating).toHaveCount(0);
    await advanced.getByText("Preview observation ranking", {exact: true}).click();
    const comparison=advanced.locator(".text-disclosure").filter({has:page.getByRole("button",{name:"Preview observation ranking",exact:true})});
    await expect(comparison.getByText(title,{exact:true})).toBeVisible();
    await expect(comparison.getByText(/Trial \d+ · With context \d+ · With ratings \d+/).first()).toBeVisible();
    await page.getByRole("button", {name: "Home", exact: true}).click();
    await expect(briefing.getByText(title, {exact: true})).toBeVisible();
  } finally {
    await page.request.delete("/api/me", {headers, data: {confirmation: "DELETE"}});
  }
});
