import { test, expect } from "@playwright/test";
import { randomBytes } from "node:crypto";
const lab = process.env.NF_LAB === "1";
test.use({
  channel: lab ? "chrome" : undefined,
  baseURL: lab ? "http://127.0.0.1:18081" : "http://127.0.0.1:8081",
});
test("private gateway lifecycle", async ({ page }) => {
  test.setTimeout(75000);
  expect(process.env.NF_DISPOSABLE).toBe("yes");
  const errors = [];
  page.on("pageerror", (e) => errors.push(e.name));
  page.on("response", (r) => {
    if (r.status() >= 400 && ![401].includes(r.status()))
      errors.push(r.status() + new URL(r.url()).pathname);
  });
  page.on("dialog", (d) => d.accept());
  const id = "ui" + randomBytes(4).toString("hex");
  const button = (name) => page.getByRole("button", { name, exact: true });
  const link = (name) => page.getByRole("link", { name, exact: true }).click();
  const fill = (name, value) =>
    page.getByLabel(name, { exact: true }).fill(value);
  const row = page.locator("tbody tr").filter({ hasText: id });
  async function save() {
    await button("Save changes").click();
    await expect(page.getByRole("dialog")).toHaveCount(0);
  }
  await page.goto("/");
  await fill("Username", "admin");
  await fill("Password", process.env.LAB_PASS);
  await button("Sign in").click();
  await expect(page.getByText("Sampled requests")).toBeVisible();
  await expect(page.getByText("Live", { exact: true })).toBeVisible();
  const viewer = {
    name: "v" + id,
    password: randomBytes(24).toString("hex"),
    role: "viewer",
  };
  const added = await page.request.post("/api/v1/users", {
    headers: { "X-Nexusflow": "1" },
    data: viewer,
  });
  expect(added.ok()).toBeTruthy();
  const docs = await page.request.get("/api/v1/docs/");
  expect(docs.status()).toBe(200);
  const initial = await page.request.get("/api/v1/config");
  const rev = JSON.parse(initial.headers().etag);
  await link("Services");
  await button("Add services").click();
  await fill("Identifier", id);
  await save();
  await row.getByText("Instances").click();
  await button("Add instance").click();
  await fill("Identifier", id);
  if (lab) await fill("Approved origin", "http://127.0.0.1:19001");
  await save();
  await expect(row).toBeVisible();
  await link("Routes");
  await button("Add routes").click();
  await fill("Identifier", id);
  await fill("Service ID", id);
  await fill("Path", "/" + id);
  await save();
  await row.getByText("Edit").click();
  await fill("Priority", "3");
  await save();
  await row.getByText("Disable").click();
  await expect(row.getByText("Enable")).toBeVisible();
  await row.getByText("Enable").click();
  await expect(row.getByText("Disable")).toBeVisible();
  await link("API keys");
  await button("Add api keys").click();
  await fill("Name", id);
  await save();
  await expect(page.locator("code")).toHaveCount(1);
  const request = async (status) => {
    const value = await page.locator("code").textContent();
    const res = await page.request.get(
      "http://127.0.0.1:" + (lab ? "18080" : "8080") + "/" + id,
      { headers: { "X-API-Key": value } },
    );
    expect(res.status()).toEqual(status);
  };
  await request(200);
  await button("Dismiss").click();
  await row.getByText("Rotate").click();
  await expect(page.locator("code")).toHaveCount(1);
  await request(200);
  await row.getByText("Revoke").click();
  await expect(row.getByText("Revoke")).toHaveCount(0);
  await page.reload();
  await expect(page.locator("code")).toHaveCount(0);
  await link("Settings");
  const target = page.locator("tbody tr").filter({
    has: page.getByRole("cell", { name: String(rev), exact: true }),
  });
  const done = page.waitForResponse((r) => r.url().endsWith("/rollback"));
  await target.getByText("Roll back").click();
  expect((await done).ok()).toBeTruthy();
  await page.goBack();
  await expect(
    page.getByRole("heading", { name: "API keys" }).first(),
  ).toBeVisible();
  await page.setViewportSize({ width: 375, height: 800 });
  await button("Navigation").click();
  await link("Routes");
  await expect(row).toHaveCount(0);
  expect(
    await page.locator("body").evaluate((el) => el.scrollWidth <= 375),
  ).toBeTruthy();
  await button("Navigation").click();
  await button("Sign out").click();
  await expect(button("Sign in")).toBeVisible();
  await fill("Username", viewer.name);
  await fill("Password", viewer.password);
  await button("Sign in").click();
  await expect(
    page.getByRole("heading", { name: "Routes" }).first(),
  ).toBeVisible();
  await expect(button("Add routes")).toHaveCount(0);
  await button("Navigation").click();
  await expect(page.getByRole("link", { name: "API keys" })).toHaveCount(0);
  await button("Sign out").click();
  expect(errors).toEqual([]);
});
