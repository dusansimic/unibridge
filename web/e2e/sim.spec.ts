// SPDX-License-Identifier: BSD-2-Clause
// Smoke flow against the real binary with the sim targets of config/dev.yaml and the fake
// controller. It approves plans and changes targets, so it needs UB_UI_SIM=1; see
// scripts/test-ui-real.sh.
import { expect, test, type Page } from "@playwright/test";
import { noHorizontalOverflow, openSignedIn, REAL } from "./helpers";

test.skip(!REAL || process.env.UB_UI_SIM !== "1", "needs the sim backend (mise run test:ui:real)");

// The tests share one server and change it, so they run in this order.
test.describe.configure({ mode: "default" });

const viewports = [
  { name: "phone", width: 390, height: 844 },
  { name: "desktop", width: 1280, height: 800 },
] as const;

for (const colorScheme of ["light", "dark"] as const) {
  for (const { name, ...viewport } of viewports) {
    test.describe(`${colorScheme}, ${name}`, () => {
      test.use({ colorScheme, viewport });

      test("units and unit detail show the sim switches", async ({ page }) => {
        await openSignedIn(page, "/units");
        await expect(page.locator("html")).toHaveClass(new RegExp(colorScheme));
        await expect(page.getByTestId("port-strip")).toHaveCount(2);
        await page.getByRole("link", { name: "lab-8", exact: true }).click();
        await expect(page).toHaveURL(/\/units\/lab-8%2F1$/);
        await expect(page.getByRole("heading", { name: "lab-8", level: 1 })).toBeVisible();
        await expect(page.getByTestId("ports-table").locator("tbody tr")).toHaveCount(8);
        await noHorizontalOverflow(page);
      });
    });
  }
}

test.describe("approval", () => {
  // An approval cannot be undone, so a second try would have no held plan.
  test.describe.configure({ retries: 0 });

  test("approve a held first push", async ({ page }) => {
    await openSignedIn(page, "/units");
    await page.getByRole("link", { name: "lab-8", exact: true }).click();
    const pvid = page.getByTestId("port-row-3").getByRole("cell").nth(5);
    await expect(pvid).toHaveText("1");

    await page.getByTestId("held-plan-alert").getByRole("link").click();
    await expect(page.getByTestId("gate-reasons")).toContainText("first-push");
    await page.getByRole("button", { name: "Approve" }).click();
    await page.getByRole("button", { name: "Approve and apply" }).click();
    await expect(page.getByText("Applied", { exact: true })).toBeVisible();
    const results = page.getByTestId("plan-diff-result");
    await expect(results.first()).toHaveText("OK");
    await expect(results.filter({ hasNotText: /^OK$/ })).toHaveCount(0);

    // The demo scenario moves port 3 to VLAN 10; the switch reports it on the next poll (5 s).
    await page.getByRole("link", { name: "lab-8/1" }).click();
    await expect(pvid).toHaveText("10", { timeout: 15_000 });
  });
});

test.describe("access point", () => {
  // An approval cannot be undone, so a second try would have no held plan.
  test.describe.configure({ retries: 0 });

  // The Wi-Fi password of the demo push, testdata/devctl/demo.ap.
  const password = "demo-wifi-password";

  test("approve the first push, then the WLANs appear", async ({ page }) => {
    const answers: string[] = [];
    const reads: Promise<void>[] = [];
    page.on("response", (res) => {
      // The event stream stays open, so it has no whole body.
      if (!res.url().includes("/unibridge.admin.v1.") || res.url().includes("WatchEvents")) return;
      // A request that the page leaves before the end has no body.
      reads.push(
        res.text().then(
          (body) => void answers.push(body),
          () => undefined,
        ),
      );
    });
    const noPassword = async () => expect(await page.content()).not.toContain(password);

    await openSignedIn(page, "/units");
    await expect(page.getByTestId("wireless-summary")).toBeVisible();
    await page.getByRole("link", { name: "lab-ap", exact: true }).click();
    await expect(page).toHaveURL(/\/units\/lab-ap%2F1$/);
    // Only the WLAN of somebody else is there before the approval.
    await expect(page.getByTestId("wlan-row")).toHaveCount(1);
    await expect(page.getByTestId("wlan-row")).toContainText("Not managed by unibridge");

    await page.getByTestId("held-plan-alert").getByRole("link").click();
    await expect(page.getByTestId("gate-reasons")).toContainText("first-push");
    await expect(page.getByTestId("open-wlan")).toBeVisible();
    await noPassword();
    await page.getByRole("button", { name: "Approve" }).click();
    await page.getByRole("button", { name: "Approve and apply" }).click();
    await expect(page.getByText("Applied", { exact: true })).toBeVisible();
    const results = page.getByTestId("plan-diff-result");
    await expect(results.first()).toHaveText("OK");
    await expect(results.filter({ hasNotText: /^OK$/ })).toHaveCount(0);
    await noPassword();

    await page.getByRole("link", { name: "lab-ap/1" }).click();
    const rows = page.getByTestId("wlan-row");
    await expect(rows.filter({ hasText: "Demo-Home" })).toContainText("WPA2", { timeout: 15_000 });
    await expect(rows.filter({ hasText: "Demo-IoT" })).toContainText("WPA3");
    await expect(rows.filter({ hasText: "Demo-Guest" })).toContainText("Open");
    await noPassword();
    await page.getByRole("tab", { name: "Clients" }).click();
    await expect(page.getByTestId("client-row").first()).toBeVisible({ timeout: 15_000 });
    await noHorizontalOverflow(page);
    await noPassword();

    await Promise.all(reads);
    expect(answers.filter((a) => a.includes("Demo-Home")).length).toBeGreaterThan(0);
    for (const answer of answers) expect(answer).not.toContain(password);
  });
});

test.describe("config", () => {
  // A second try would start from the state of the first one.
  test.describe.configure({ retries: 0 });

  const save = (page: Page) => page.getByTestId("save-bar").getByRole("button", { name: "Save" });

  test("edit a protected port of lab-8", async ({ page }) => {
    await openSignedIn(page, "/config/lab-8");
    const port = page.getByRole("button", { name: "Protect port 3", exact: true });
    const dialog = page.getByRole("dialog", { name: "Apply these changes to lab-8?" });
    await expect(port).toHaveAttribute("aria-pressed", "false");
    await port.click();
    await save(page).click();
    await expect(dialog).toContainText("Unit 1: protected ports 1 → 1, 3");
    await dialog.getByRole("button", { name: "Apply changes" }).click();
    await expect(page).toHaveURL(/\/config$/, { timeout: 90_000 });
    await expect(page.getByTestId("target-lab-8")).toContainText("protected ports 1, 3");

    await page.goto("/units/lab-8%2F1");
    await expect(page.getByTestId("port-3")).toHaveAttribute("aria-label", /protected/, {
      timeout: 15_000,
    });

    await page.goto("/events");
    const row = page.getByTestId("event-row").filter({ hasText: "config.updated" });
    await expect(row.first()).toContainText("target lab-8 changed by");

    // Back to the config of the file, with the warning of the lost protection.
    await page.goto("/config/lab-8");
    await port.click();
    await save(page).click();
    await expect(dialog.getByTestId("safety-warning")).toContainText(
      "port 3 is no longer protected",
    );
    await dialog.getByRole("button", { name: "Apply changes" }).click();
    await expect(page).toHaveURL(/\/config$/, { timeout: 90_000 });
  });

  test("add and delete a sim target", async ({ page }) => {
    await openSignedIn(page, "/config");
    await page.getByRole("link", { name: "Add target" }).click();
    await page.getByLabel("Name", { exact: true }).fill("e2e-sim");
    await page.getByLabel("Driver").selectOption("sim");
    await page.getByRole("button", { name: "Add option" }).click();
    await page.getByTestId("option-row").getByLabel("Name").fill("ports");
    await page.getByLabel("Value of ports").fill("5");
    await page.getByLabel("Model", { exact: true }).selectOption("USMINI");
    await save(page).click();
    await expect(page).toHaveURL(/\/config$/, { timeout: 90_000 });
    const card = page.getByTestId("target-e2e-sim");
    await expect(card).toContainText("USMINI");
    await expect(card.getByTestId("target-problem")).toHaveCount(0);

    await page.getByRole("button", { name: "Delete e2e-sim" }).click();
    await page.getByRole("dialog").getByRole("button", { name: "Delete", exact: true }).click();
    await expect(card).toHaveCount(0, { timeout: 90_000 });
    await page.goto("/units");
    await expect(page.getByTestId("port-strip")).toHaveCount(2);
  });

  test("save and remove the controller connection", async ({ page }) => {
    await openSignedIn(page, "/config/controller");
    // Nothing listens on this port, so the test of the connection fails.
    await page.getByLabel("Address", { exact: true }).fill("https://127.0.0.1:1");
    await page.getByLabel("API key: new value").fill("typed-api-key-1");
    await page.getByLabel("Fingerprint (SHA-256)").fill("AB:".repeat(31) + "AB");
    await page.getByRole("button", { name: "Test connection" }).click();
    await expect(page.getByTestId("test-result")).toContainText("Cannot connect to the console");
    await save(page).click();
    const card = page.getByTestId("controller-card");
    await expect(card).toContainText("Certificate pinned");
    await expect(card).toContainText("Stored");
    await expect(card.getByTestId("controller-problem")).toHaveCount(0);

    // The stored key stays with its address.
    await page.goto("/config/controller");
    await expect(page.getByText("A key is stored")).toBeVisible();
    await page.getByRole("button", { name: "Test connection" }).click();
    await expect(page.getByTestId("test-result")).toContainText("Cannot connect to the console");

    await page.goto("/config");
    await page.getByRole("button", { name: "Remove the Controller API" }).click();
    await page.getByRole("dialog").getByRole("button", { name: "Remove", exact: true }).click();
    await expect(card).toContainText("This is optional.");
    await page.goto("/events");
    const events = page.getByTestId("event-row");
    await expect(events.filter({ hasText: "controller.saved" })).toHaveCount(1);
    await expect(events.filter({ hasText: "controller.deleted" })).toHaveCount(1);
  });
});
