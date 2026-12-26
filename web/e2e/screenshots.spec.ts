// SPDX-License-Identifier: BSD-2-Clause
// Captures documentation screenshots. Skipped unless UB_SHOTS_DIR is set. Uses the mock API, or a
// real backend when UB_UI_BASE_URL and UB_UI_REAL=1 are set.
import { mkdirSync } from "node:fs";
import path from "node:path";
import { expect, test, type Page } from "@playwright/test";
import { openSignedIn, REAL } from "./helpers";
import { installMockApi } from "./mock-api";
import { makeController } from "./mock-controller";

const dir = process.env.UB_SHOTS_DIR;
test.skip(!dir, "set UB_SHOTS_DIR to capture screenshots");

const schemes = ["light", "dark"] as const;
// Real backends use other ids than the mock API; override them when needed.
const unitPath = encodeURIComponent(process.env.UB_SHOTS_UNIT ?? "lab-8/0");
const planId = process.env.UB_SHOTS_PLAN ?? "41";
const target = process.env.UB_SHOTS_TARGET ?? "lab-8";
const prefix = process.env.UB_SHOTS_PREFIX ?? "stage3";

async function shot(page: Page, name: string, fullPage = false) {
  mkdirSync(dir!, { recursive: true });
  // Let skeletons, animations and relative times settle.
  await page.waitForTimeout(400);
  await page.screenshot({ path: path.join(dir!, `${name}.png`), fullPage });
}

for (const scheme of schemes) {
  test.describe(scheme, () => {
    test.use({ colorScheme: scheme, viewport: { width: 1280, height: 800 } });

    test("login", async ({ page }) => {
      if (!REAL) await installMockApi(page, { loggedIn: false });
      await page.goto("/login");
      await expect(page.getByRole("button", { name: "Sign in" })).toBeVisible();
      await shot(page, `${prefix}-login-${scheme}`);
    });

    test("units", async ({ page }) => {
      await openSignedIn(page, "/units");
      await expect(page.getByTestId("port-strip").first()).toBeVisible();
      await shot(page, `${prefix}-units-${scheme}`);
    });

    test("unit detail", async ({ page }) => {
      await openSignedIn(page, `/units/${unitPath}`);
      await expect(page.getByTestId("ports-table")).toBeVisible();
      await shot(page, `${prefix}-unit-detail-ports-${scheme}`);
      await page.getByTestId("port-3").hover();
      await expect(page.getByTestId("port-tip")).toBeVisible();
      await shot(page, `${prefix}-unit-detail-tooltip-${scheme}`);
      await page.mouse.move(0, 0);
      await page.getByRole("tab", { name: "VLANs" }).click();
      await expect(page.getByTestId("vlan-matrix")).toBeVisible();
      await shot(page, `${prefix}-unit-detail-vlans-${scheme}`);
    });

    test("access point", async ({ page }) => {
      test.skip(REAL, "uses mock data");
      await accessPointShots(page, scheme);
    });

    test("plans", async ({ page }) => {
      await openSignedIn(page, "/plans");
      await expect(page.getByRole("heading", { name: "Plans", level: 1 })).toBeVisible();
      await page.getByRole("tab", { name: "All" }).click();
      await shot(page, `${prefix}-plans-${scheme}`);
    });

    test("plan detail", async ({ page }) => {
      await openSignedIn(page, `/plans/${planId}`);
      await expect(page.getByTestId("plan-diff-row").first()).toBeVisible();
      await shot(page, `${prefix}-plan-detail-${scheme}`);
      if (scheme === "dark") {
        await page.getByRole("button", { name: "Approve" }).click();
        await expect(page.getByRole("dialog")).toBeVisible();
        await shot(page, `${prefix}-plan-detail-approve-dialog-dark`);
      }
    });

    test("events", async ({ page }) => {
      await openSignedIn(page, "/events");
      await expect(page.getByTestId("event-row").first()).toBeVisible();
      await shot(page, `${prefix}-events-${scheme}`);
    });

    test("users", async ({ page }) => {
      await openSignedIn(page, "/users");
      await expect(page.getByTestId("sessions-table")).toBeVisible();
      await shot(page, `${prefix}-users-${scheme}`);
    });

    test("config", async ({ page }) => {
      await configShots(page, scheme);
    });

    test("controller", async ({ page }) => {
      await controllerShots(page, scheme);
    });
  });
}

/** The units page, the access point with its WLANs and clients, and its held plan. */
async function accessPointShots(page: Page, suffix: string) {
  await openSignedIn(page, "/units");
  await expect(page.getByTestId("wireless-summary")).toBeVisible();
  await shot(page, `${prefix}-ap-units-${suffix}`);
  await page.goto("/units/lab-ap%2F1");
  await expect(page.getByTestId("wlan-table")).toBeVisible();
  await shot(page, `${prefix}-ap-wlans-${suffix}`);
  await page.getByRole("tab", { name: "Clients" }).click();
  await expect(page.getByTestId("client-table")).toBeVisible();
  await shot(page, `${prefix}-ap-clients-${suffix}`);
  await page.goto("/plans/42");
  await expect(page.getByTestId("plan-diff-row").first()).toBeVisible();
  await shot(page, `${prefix}-ap-plan-${suffix}`);
}

/** The config list, the form and the confirm dialog. Nothing is saved. */
async function configShots(page: Page, suffix: string) {
  await openSignedIn(page, "/config");
  await expect(page.getByTestId(`target-${target}`)).toBeVisible();
  await shot(page, `${prefix}-config-${suffix}`);
  await page.getByRole("link", { name: `Edit ${target}` }).click();
  await expect(page.getByTestId("unit-block").first()).toBeVisible();
  await shot(page, `${prefix}-config-form-${suffix}`);
  await page.getByRole("button", { name: "Protect port 2", exact: true }).first().click();
  await page.getByTestId("save-bar").getByRole("button", { name: "Save" }).click();
  await expect(page.getByRole("dialog")).toBeVisible();
  await shot(page, `${prefix}-config-confirm-${suffix}`);
}

/** The card and the page of the controller connection. Nothing is saved. */
async function controllerShots(page: Page, suffix: string) {
  test.skip(REAL, "needs a console");
  const api = (await openSignedIn(page, "/units"))!;
  const card = page.getByTestId("controller-card");
  const show = async (name: string) => {
    await card.scrollIntoViewIfNeeded();
    await shot(page, `${prefix}-${name}-${suffix}`);
  };
  await page.goto("/config");
  await expect(card).toContainText("optional");
  await show("controller-off");
  api.state.controller = makeController(Date.now());
  await page.goto("/config");
  await expect(card).toContainText("Certificate pinned");
  await show("controller-card");
  await page.goto("/config/controller");
  await page.getByRole("button", { name: "Get certificate" }).click();
  await expect(page.getByTestId("certificate")).toBeVisible();
  await page.getByRole("button", { name: "Test connection" }).click();
  await expect(page.getByTestId("test-result")).toBeVisible();
  await shot(page, `${prefix}-controller-form-${suffix}`);
}

test.describe("phone", () => {
  test.use({ colorScheme: "dark", viewport: { width: 390, height: 844 } });

  test("access point", async ({ page }) => {
    test.skip(REAL, "uses mock data");
    await accessPointShots(page, "phone-dark");
  });

  test("units", async ({ page }) => {
    await openSignedIn(page, "/units");
    await expect(page.getByTestId("port-strip").first()).toBeVisible();
    await shot(page, `${prefix}-units-phone-dark`);
  });

  test("config", async ({ page }) => {
    await configShots(page, "phone-dark");
  });

  test("controller", async ({ page }) => {
    await controllerShots(page, "phone-dark");
  });

  test("plan detail", async ({ page }) => {
    await openSignedIn(page, `/plans/${planId}`);
    await expect(page.getByTestId("plan-diff-row").first()).toBeVisible();
    await shot(page, `${prefix}-plan-detail-phone-dark`);
  });
});

test.describe("phone light", () => {
  test.use({ colorScheme: "light", viewport: { width: 390, height: 844 } });

  test("access point", async ({ page }) => {
    test.skip(REAL, "uses mock data");
    await accessPointShots(page, "phone-light");
  });

  test("config", async ({ page }) => {
    await configShots(page, "phone-light");
  });

  test("controller", async ({ page }) => {
    await controllerShots(page, "phone-light");
  });
});

for (const scheme of schemes) {
  for (const width of [390, 1440]) {
    test.describe(`copy to UniFi ${width} ${scheme}`, () => {
      test.use({ colorScheme: scheme, viewport: { width, height: 900 } });
      test("card, plan, dialog and result", async ({ page }) => {
        await seedShots(page, `${width}-${scheme}`);
      });
    });
  }
}

/** The card, the plan, the confirm dialog, a failed result and a long plan. Mock API only. */
async function seedShots(page: Page, suffix: string) {
  test.skip(REAL, "writes to the controller");
  const api = (await openSignedIn(page, "/units"))!;
  const unit = `/units/${encodeURIComponent("lab-8/0")}`;
  await page.goto(`${unit}/seed`);
  await expect(page.getByText("No connection to the UniFi controller")).toBeVisible();
  await shot(page, `${prefix}-copy-off-${suffix}`);
  api.state.controller = makeController(Date.now());
  await page.goto(unit);
  await expect(page.getByTestId("seed-card")).toBeVisible();
  await shot(page, `${prefix}-copy-card-${suffix}`);
  await page.goto("/plans/41");
  await expect(page.getByTestId("seed-card")).toBeVisible();
  await shot(page, `${prefix}-copy-held-plan-${suffix}`);
  await page.goto(`${unit}/seed`);
  await page.getByRole("checkbox", { name: "VLAN 20:" }).check();
  const write = page.getByRole("button", { name: "Write to UniFi..." });
  await expect(write).toBeEnabled();
  await shot(page, `${prefix}-copy-plan-${suffix}`, true);
  await write.click();
  await expect(page.getByRole("dialog")).toBeVisible();
  await shot(page, `${prefix}-copy-dialog-${suffix}`);
  api.state.seed.applyMode = "unknown";
  await page.getByRole("button", { name: "Write to UniFi", exact: true }).click();
  await expect(page.getByTestId("seed-outcome")).toBeVisible();
  await page.getByTestId("seed-history").getByText("Show").click();
  await shot(page, `${prefix}-copy-result-${suffix}`, true);
  api.state.seed.applyMode = "lost";
  api.state.seed.big = true;
  await page.getByRole("button", { name: "Make a new plan" }).click();
  await page.getByRole("checkbox", { name: "VLAN 20:" }).check();
  await expect(write).toBeEnabled();
  await shot(page, `${prefix}-copy-48ports-${suffix}`, true);
  await write.click();
  await page.getByRole("button", { name: "Write to UniFi", exact: true }).click();
  await expect(page.getByTestId("seed-outcome")).toContainText("No answer");
  await shot(page, `${prefix}-copy-lost-${suffix}`);
}
