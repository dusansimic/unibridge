// SPDX-License-Identifier: BSD-2-Clause
// The copy of a switch config to UniFi with the mock API.
import { expect, test, type Page } from "@playwright/test";
import { noHorizontalOverflow, openSignedIn, REAL } from "./helpers";
import type { MockApi, MockOptions } from "./mock-api";
import { makeController } from "./mock-controller";

test.skip(REAL, "writes to the controller");

const SEED_PATH = `/units/${encodeURIComponent("lab-8/0")}/seed`;

/** Opens `path` with a saved controller connection. */
async function open(page: Page, path = SEED_PATH, opts: MockOptions = {}): Promise<MockApi> {
  const api = (await openSignedIn(page, "/units", opts))!;
  api.state.controller = makeController(Date.now());
  await page.goto(path);
  return api;
}

const calls = (api: MockApi, method: string) => api.calls.filter((c) => c.method === method);
const writeButton = (page: Page) => page.getByRole("button", { name: "Write to UniFi..." });
const dialog = (page: Page) => page.getByRole("dialog", { name: "Write to UniFi?" });
const confirm = (page: Page) =>
  dialog(page).getByRole("button", { name: "Write to UniFi", exact: true });
const vlan = (page: Page, id: number) => page.getByRole("checkbox", { name: `VLAN ${id}:` });
const writes = (page: Page) => page.getByTestId("seed-plan").getByTestId("seed-write");
const outcome = (page: Page) => page.getByTestId("seed-outcome");

test("review each write, then write to UniFi", async ({ page }) => {
  const api = await open(page, "/units");
  await page.goto(`/units/${encodeURIComponent("lab-8/0")}`);
  await page.getByTestId("seed-card").getByRole("link", { name: "Review the copy" }).click();
  await expect(page).toHaveURL(new RegExp(`${SEED_PATH}$`));
  await expect(
    page.getByRole("heading", { name: "Copy the switch config to UniFi", level: 1 }),
  ).toBeVisible();

  // Nothing is selected: only the ports that need no new network.
  await expect(vlan(page, 20)).not.toBeChecked();
  await expect(vlan(page, 99)).toBeDisabled();
  await expect(page.getByTestId("missing-vlans")).toContainText(
    '"Allow All" ports of all UniFi devices in the site carry it, too',
  );
  await expect(writes(page)).toHaveCount(2);
  await expect(writes(page).first()).toContainText("Port 2");
  await expect(writes(page).first()).toContainText("native_networkconf_id");
  // Each field shows the value before and after.
  await expect(writes(page).first()).toContainText(/from\s*Default\s*to\s*Servers/);
  await expect(page.getByTestId("skipped-ports")).toContainText("VLAN 20 has no network");
  await expect(page.getByTestId("skipped-ports")).toContainText("protected port");
  await expect(page.getByTestId("seed-notes")).toContainText("The mirror is not copied");

  await vlan(page, 20).check();
  await expect(writes(page)).toHaveCount(5);
  await expect(writes(page).first()).toContainText("New network for VLAN 20");

  await writeButton(page).click();
  await expect(dialog(page)).toContainText("1 new network and 4 ports");
  await expect(dialog(page).getByTestId("confirm-writes").locator("li")).toHaveCount(5);
  await expect(dialog(page)).toContainText("The first push stays held");
  await dialog(page).getByRole("button", { name: "Cancel" }).click();
  expect(calls(api, "ApplySeed")).toHaveLength(0);

  await writeButton(page).click();
  await confirm(page).click();
  await expect(outcome(page)).toContainText("Written to UniFi");
  await expect(outcome(page)).toContainText("5 done");
  await expect(outcome(page)).toContainText("UniFi sends a new push now");
  // Plan 41 has the config from before the copy.
  await expect(outcome(page)).toContainText("Waiting for the new plan");
  await expect(outcome(page).getByRole("link", { name: /Review held plan/ })).toHaveCount(0);
  for (const u of api.state.units) if (u["id"] === "lab-8/0") u["heldPlanId"] = "42";
  await expect(outcome(page).getByRole("link", { name: "Review held plan #42" })).toBeVisible({
    timeout: 15_000,
  });
  await expect(outcome(page)).toContainText("wait for the next plan");
  // A push without changes gives no plan, and the first push is done.
  for (const u of api.state.units)
    if (u["id"] === "lab-8/0") Object.assign(u, { heldPlanId: "0", firstPushDone: true });
  await expect(outcome(page)).toContainText("The first push is done", { timeout: 15_000 });
  await expect(outcome(page)).not.toContainText("Waiting for the new plan");
  await expect(outcome(page).getByRole("link")).toHaveCount(0);
  await expect(outcome(page).getByRole("heading", { level: 2 })).toBeFocused();
  await expect(dialog(page)).toHaveCount(0);
  expect(calls(api, "ApplySeed")).toHaveLength(1);
  expect(calls(api, "ApplySeed")[0]?.body).toEqual({
    unitId: "lab-8/0",
    createVlans: [20],
    digest: "digest-1-20",
  });
  await expect(page.getByTestId("seed-entry")).toContainText("Applied");
});

test("no write while the plan of a new selection loads", async ({ page }) => {
  const api = await open(page);
  await expect(writeButton(page)).toBeEnabled();
  api.delayMethod("PlanSeed", 1_500);
  await vlan(page, 20).check();
  await expect(writeButton(page)).toBeDisabled();
  await expect(page.getByTestId("seed-apply")).toContainText("Updating the plan");
  // A second change before the first answer: only the newest plan counts.
  await vlan(page, 30).check();
  await expect(writeButton(page)).toBeDisabled();
  await expect(writeButton(page)).toBeEnabled();
  await expect(writes(page)).toHaveCount(8);
  await writeButton(page).click();
  await confirm(page).click();
  await expect(outcome(page)).toBeVisible();
  expect(calls(api, "ApplySeed")[0]?.body).toMatchObject({
    createVlans: [20, 30],
    digest: "digest-1-20-30",
  });
});

test("a stale plan writes nothing", async ({ page }) => {
  const api = await open(page);
  await vlan(page, 20).check();
  await expect(writeButton(page)).toBeEnabled();
  await writeButton(page).click();
  api.state.seed.version++;
  await confirm(page).click();
  await expect(outcome(page)).toContainText("The plan was out of date");
  await expect(outcome(page)).toContainText("Nothing was written.");
  await expect(page.getByTestId("seed-history")).toContainText("None yet.");
  await outcome(page).getByRole("button", { name: "Make a new plan" }).click();
  await expect(vlan(page, 20)).not.toBeChecked();
  await expect(writeButton(page)).toBeEnabled();
  expect(calls(api, "ApplySeed")).toHaveLength(1);
});

for (const [mode, label, summary] of [
  ["partial", "Failed", "1 done, 1 failed, 1 not sent"],
  ["unknown", "Unknown", "1 done, 1 unknown, 1 not sent"],
] as const) {
  test(`a ${mode} result shows each write`, async ({ page }) => {
    const api = await open(page);
    api.state.seed.applyMode = mode;
    await vlan(page, 30).check();
    await expect(writes(page)).toHaveCount(4);
    await writeButton(page).click();
    await confirm(page).click();
    await expect(outcome(page)).toContainText("The copy failed");
    await expect(outcome(page)).toContainText(summary.split(", ")[0]!);
    const rows = outcome(page).getByTestId("seed-write");
    await expect(rows.nth(0)).toContainText("Done");
    await expect(rows.nth(1)).toContainText(label);
    await expect(rows.nth(2)).toContainText("Not sent");
    if (mode === "unknown") await expect(rows.nth(1)).toContainText("It can be written or not.");
    await expect(page.getByTestId("seed-entry")).toContainText("Failed");
  });
}

test("no answer: the writes can be done, and the history loads", async ({ page }) => {
  const api = await open(page);
  api.state.seed.applyMode = "lost";
  await expect(page.getByTestId("seed-history")).toContainText("None yet.");
  await writeButton(page).click();
  await confirm(page).click();
  await expect(outcome(page)).toContainText("No answer from unibridge");
  await expect(outcome(page)).toContainText("The writes can be done or not.");
  await expect(page.getByTestId("seed-entry")).toContainText("Applied");
  // Never sent again.
  await page.waitForTimeout(1_500);
  expect(calls(api, "ApplySeed")).toHaveLength(1);
});

test("the plan is not loaded again by itself", async ({ page }) => {
  const api = await open(page);
  await writeButton(page).click();
  // The polls of the page run meanwhile.
  await page.waitForTimeout(6_000);
  expect(calls(api, "PlanSeed")).toHaveLength(1);
});

test("a running copy of this switch blocks the button", async ({ page }) => {
  const api = await open(page);
  api.state.seed.seeds = [
    {
      id: "7",
      unitId: "lab-8/0",
      status: "SEED_STATUS_RUNNING",
      writes: [],
      createdBy: "other-admin",
      createdAt: new Date().toISOString(),
    },
  ];
  await page.reload();
  await expect(page.getByTestId("seed-entry")).toContainText("Running");
  await expect(writeButton(page)).toBeDisabled();
  await expect(page.getByTestId("seed-apply")).toContainText("A copy for this switch runs now");
});

test("a gate that does not hold the first push gives a warning", async ({ page }) => {
  const api = await open(page);
  api.state.seed.gateOff = true;
  await page.getByRole("button", { name: "New plan" }).click();
  await expect(page.getByTestId("seed-apply")).toContainText("without your approval");
  await writeButton(page).click();
  await expect(dialog(page).getByTestId("not-held")).toBeVisible();
  await expect(dialog(page)).not.toContainText("stays held");
  await confirm(page).click();
  await expect(outcome(page)).toContainText("The safety gate does not hold it");
});

test("the held plan page has the card", async ({ page }) => {
  await open(page, "/plans/41");
  await page.getByTestId("seed-card").getByRole("link", { name: "Review the copy" }).click();
  await expect(page).toHaveURL(new RegExp(`${SEED_PATH}$`));
});

test("without a connection the page says what to do", async ({ page }) => {
  const api = (await openSignedIn(page, SEED_PATH))!;
  await expect(page.getByText("No connection to the UniFi controller")).toBeVisible();
  await page.getByRole("link", { name: "Set up the Controller API" }).click();
  await expect(page).toHaveURL(/\/config\/controller$/);
  expect(calls(api, "PlanSeed")).toHaveLength(0);
});

test("after the first push there is no copy", async ({ page }) => {
  const api = await open(page, `/units/${encodeURIComponent("lab-5/0")}`);
  await expect(page.getByTestId("ports-table")).toBeVisible();
  await expect(page.getByTestId("seed-card")).toHaveCount(0);
  await page.goto(`/units/${encodeURIComponent("lab-5/0")}/seed`);
  await expect(page.getByText("The first push is done")).toBeVisible();
  expect(calls(api, "PlanSeed")).toHaveLength(0);
});

test("non-admins see no card and no page", async ({ page }) => {
  const api = await open(page, `/units/${encodeURIComponent("lab-8/0")}`, { isAdmin: false });
  await expect(page.getByTestId("ports-table")).toBeVisible();
  await expect(page.getByTestId("seed-card")).toHaveCount(0);
  await page.goto(SEED_PATH);
  await expect(page.getByText("Admins only")).toBeVisible();
  expect(api.calls.filter((c) => c.service === "SeedService")).toHaveLength(0);
});

for (const width of [390, 1440]) {
  test(`48 ports, no horizontal scroll at ${width} px`, async ({ page }) => {
    await page.setViewportSize({ width, height: 900 });
    const api = await open(page, "/units");
    api.state.seed.big = true;
    await page.goto(SEED_PATH);
    await vlan(page, 20).check();
    await expect(writes(page)).toHaveCount(48);
    await noHorizontalOverflow(page);
    await writeButton(page).click();
    await expect(confirm(page)).toBeInViewport();
    await noHorizontalOverflow(page);
    await confirm(page).click();
    await expect(outcome(page)).toContainText("48 done");
    await noHorizontalOverflow(page);
  });
}
