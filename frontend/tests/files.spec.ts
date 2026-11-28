import { test, expect } from "@playwright/test";

test("indexes approved files, cites PDF pages, and revokes access", async ({page}) => {
  const email=process.env.CONTINUUM_TEST_FILES_EMAIL;
  const password=process.env.CONTINUUM_TEST_FILES_PASSWORD;
  test.skip(!email||!password,"Requires a synthetic account with the read-only fixture mount");

  await page.goto("/");
  await page.getByRole("button",{name:"Already have an account? Sign in"}).click();
  await page.getByLabel("Email address").fill(email!);
  await page.getByLabel("Password").fill(password!);
  await page.getByRole("button",{name:"Sign in",exact:true}).click();
  await page.getByRole("button",{name:"Settings",exact:true}).click();
  await page.getByText("Connections and folder permissions",{exact:true}).click();
  await page.getByRole("button",{name:/^(Choose|Manage) folders$/}).click();
  await page.getByLabel("Approved folder paths").fill("approved");
  await page.getByRole("button",{name:"Save approved folders"}).click();
  await page.getByRole("button",{name:"Manage folders"}).click();
  await expect(page.getByRole("link",{name:"approved/architecture.pdf"})).toBeVisible({timeout:15000});
  await expect(page.getByRole("link",{name:"approved/notes.md"})).toBeVisible();
  await expect(page.getByRole("link",{name:/private\//})).toHaveCount(0);
  await page.getByRole("button",{name:"Close",exact:true}).click();

  await page.getByRole("button",{name:"Pause indexing"}).click();
  await expect(page.getByRole("button",{name:"Resume indexing"})).toBeVisible();
  await page.getByRole("button",{name:"Resume indexing"}).click();
  await page.getByRole("button",{name:"Reindex files"}).click();
  await page.getByRole("button",{name:"Memory",exact:true}).click();
  await page.getByLabel("Ask your memory").fill("sapphire calibration reference");
  await page.getByRole("button",{name:"Search",exact:true}).click();
  const citation=page.locator(".answer").getByRole("link",{name:"Open source approved/architecture.pdf"}).first();
  await expect(citation).toHaveAttribute("href",/source=/);
  await page.goto((await citation.getAttribute("href"))!);
  await expect(page.getByText("approved/architecture.pdf · Page 2")).toBeVisible();
  await expect(page.locator("p.preline").filter({hasText:"The spectrometer uses a sapphire calibration reference."})).toBeVisible();

  await page.getByRole("button",{name:"Settings",exact:true}).click();
  await page.getByText("Connections and folder permissions",{exact:true}).click();
  await page.getByRole("button",{name:"Revoke access"}).click();
  await page.getByRole("button",{name:"Remove imported data"}).click();
  await expect(page.getByRole("button",{name:"Choose folders"})).toBeVisible();
  await page.goto("/?view=memory");
  await page.getByLabel("Ask your memory").fill("sapphire calibration reference");
  await page.getByRole("button",{name:"Search",exact:true}).click();
  await expect(page.getByText("I couldn’t find matching evidence in your connected sources.")).toBeVisible();
});
