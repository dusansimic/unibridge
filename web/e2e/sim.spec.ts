// SPDX-License-Identifier: BSD-2-Clause
// Smoke flow against the real binary with the sim targets of config/dev.yaml and the fake
// controller. It approves plans, so it needs UB_UI_SIM=1; see scripts/test-ui-real.sh.
import { expect, test } from "@playwright/test";
import { noHorizontalOverflow, openSignedIn, REAL } from "./helpers";

test.skip(!REAL || process.env.UB_UI_SIM !== "1", "needs the sim backend (mise run test:ui:real)");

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
