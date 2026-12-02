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
