import { expect, test } from "@playwright/test";

test("opt in, review evidence, and dismiss a confirmed task suggestion", async ({page, baseURL}) => {
  await page.goto("/");
  await page.getByLabel("Email address").fill("briefing-" + Date.now() + "@example.test");
  await page.getByLabel("Password").fill("Synthetic briefing test passphrase");
  await page.getByRole("button", {name: "Create account", exact: true}).click();
  const briefing = page.getByRole("region", {name: "You might want to act"});
  await expect(page.getByText("Monitoring paused")).toBeVisible();
  const headers = {Origin: new URL(baseURL!).origin};
  try {
    const task = await page.request.post("/api/tasks", {
      headers, data: {title: "Review the fixture project", priority: 1},
    });
    expect(task.ok()).toBeTruthy();
    await page.getByRole("button", {name: "Monitoring settings"}).click();
    const controls = page.getByRole("region", {name: "Proactive monitoring"});
    await controls.getByLabel("Confirmed commitments", {exact: true}).check();
    await controls.getByText("Schedule and limits",{exact:true}).click();
    await controls.getByLabel("Quiet hours start").fill("");
    await controls.getByLabel("Quiet hours end").fill("");
    await controls.getByLabel("Show an in-app notification").check();
    await controls.getByRole("button", {name: "Apply schedule and limits"}).click();
    await expect(controls.getByRole("status")).toHaveText("Monitoring settings updated.");
    await controls.getByLabel("Enable proactive monitoring", {exact: true}).check();
    await expect(controls.getByLabel("Enable proactive monitoring", {exact: true})).toBeChecked();
    await page.getByRole("button", {name: "Home", exact: true}).click();
    await expect(briefing.getByText("Review the fixture project",{exact:true})).toBeVisible({timeout: 30000});
    await expect(page.getByText(/New briefing items/)).toBeVisible();
    await briefing.getByText("Review the fixture project",{exact:true}).click();
    await briefing.getByRole("button", {name: "View commitment"}).click();
    const taskDialog = page.getByRole("dialog");
    await expect(taskDialog.getByText("Review the fixture project", {exact: true})).toBeVisible();
    await taskDialog.getByRole("button", {name: "Close", exact: true}).click();
    await briefing.getByRole("button", {name: "Plan next action"}).click();
    await expect(page.getByRole("textbox", {name: "Goal", exact: true})).toHaveValue("Follow up on Review the fixture project");
    await page.getByRole("dialog").getByRole("button",{name:"Close",exact:true}).click();
    await briefing.getByRole("button", {name: "Mark useful"}).click();
    await expect(briefing.getByText("Marked useful", {exact: true})).toBeVisible();
    await briefing.getByRole("button", {name: "Don’t suggest again", exact: true}).click();
    await expect(briefing.getByText("No suggested actions right now.")).toBeVisible();
    await page.getByRole("button", {name: "Settings",exact:true}).click();
    await controls.getByLabel("Mode").selectOption("prepare");
    await expect(controls.getByRole("button",{name:"Pause preparation"})).toBeVisible();
    await controls.getByRole("button",{name:"Pause preparation"}).click();
    await expect(controls.getByLabel("Mode")).toHaveValue("observe");
    await controls.getByRole("button",{name:"Pause monitoring"}).click();
    await expect(controls.getByLabel("Enable proactive monitoring",{exact:true})).not.toBeChecked();
    await controls.getByText("Private feedback and processing metrics").click();
    await expect(controls.getByText("Suggestions accepted", {exact: true}).locator("..")).toContainText("1");
    await expect(controls.getByText("Suggestions dismissed", {exact: true}).locator("..")).toContainText("1");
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
  const controls = page.getByRole("region", {name: "Proactive monitoring"});
  const briefing = page.getByRole("region", {name: "You might want to act"});
  const title = "Verify the trial fixture";
  await expect(page.getByText("Monitoring paused")).toBeVisible();
  try {
    const task = await page.request.post("/api/tasks", {headers, data: {title, priority: 1}});
    expect(task.ok()).toBeTruthy();
    const {id} = await task.json();
    await page.getByRole("button", {name: "Monitoring settings"}).click();
    const personalization = controls.getByLabel("Use my ratings to rank routine Home suggestions");
    await expect(personalization).not.toBeChecked();
    await personalization.check();
    await expect(controls.getByRole("status")).toHaveText("Monitoring settings updated.");
    await page.reload();
    await expect(personalization).toBeChecked();
    await controls.getByLabel("Mode").selectOption("trial");
    await expect(personalization).toBeDisabled();
    await expect(controls.getByText("The trial uses its original order.", {exact:true})).toBeVisible();
    await controls.getByLabel("Confirmed commitments", {exact: true}).check();
    await controls.getByText("Schedule and limits", {exact: true}).click();
    await controls.getByLabel("Quiet hours start").fill("");
    await controls.getByLabel("Quiet hours end").fill("");
    await controls.getByRole("button", {name: "Apply schedule and limits"}).click();
    await expect(controls.getByRole("status")).toHaveText("Monitoring settings updated.");
    await controls.getByLabel("Enable proactive monitoring", {exact: true}).check();
    await expect(controls.getByLabel("Enable proactive monitoring", {exact: true})).toBeChecked();
    await page.getByRole("button", {name: "Home", exact: true}).click();
    await expect(briefing.getByText(title, {exact: true})).toBeVisible({timeout: 30000});
    await briefing.getByText(title, {exact: true}).click();
    await expect(briefing.getByRole("button", {name: "Plan next action"})).toHaveCount(0);
    await briefing.getByRole("button", {name: "Useful", exact: true}).click();
    await expect(briefing.getByText("Marked useful", {exact: true})).toBeVisible();
    await briefing.getByRole("button", {name: "Already resolved"}).click();
    await expect(briefing.getByText(title, {exact: true})).toHaveCount(0);
    const current = await page.request.get("/api/tasks/" + id);
    expect(current.ok()).toBeTruthy();
    expect((await current.json()).status).toBe("open");
    await page.getByRole("button", {name: "Settings", exact: true}).click();
    await controls.getByText("Observation ratings", {exact: true}).click();
    const rating = controls.getByRole("combobox", {name: new RegExp(title)});
    await expect(rating).toHaveValue("resolved");
    await rating.selectOption("clear");
    await expect(rating).toHaveCount(0);
    await controls.getByText("Preview observation ranking", {exact: true}).click();
    const comparison=controls.locator("details").filter({has:page.getByText("Preview observation ranking", {exact: true})});
    await expect(comparison.getByText(title,{exact:true})).toBeVisible();
    await expect(comparison.getByText(/Trial \d+ · With context \d+ · With ratings \d+/).first()).toBeVisible();
    await page.getByRole("button", {name: "Home", exact: true}).click();
    await expect(briefing.getByText(title, {exact: true})).toBeVisible();
  } finally {
    await page.request.delete("/api/me", {headers, data: {confirmation: "DELETE"}});
  }
});
