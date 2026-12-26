// SPDX-License-Identifier: BSD-2-Clause
import { expect, test } from "@playwright/test";
import { noHorizontalOverflow, openSignedIn, REAL } from "./helpers";
import { installMockApi } from "./mock-api";

test("units page lists units with port strips", async ({ page }) => {
  await openSignedIn(page, "/units");
  await expect(page).toHaveTitle(/Units/);
  await expect(page.getByRole("heading", { name: "Units", level: 1 })).toBeVisible();
  const strips = page.getByTestId("port-strip");
  await expect(strips.first()).toBeVisible();
  if (REAL) return;
  await expect(strips).toHaveCount(2);
  await expect(page.getByRole("link", { name: "lab-8" })).toBeVisible();
  await expect(page.getByRole("link", { name: "lab-5" })).toBeVisible();
  await expect(strips.first().getByTestId("port-1")).toBeVisible();
  await expect(strips.first().locator("[data-testid^=port-]")).toHaveCount(8);
  await expect(strips.nth(1).locator("[data-testid^=port-]")).toHaveCount(5);
  await expect(page.getByTestId("units-summary")).toBeVisible();
  await expect(page.getByTestId("stat-online")).toContainText("Units online");
  await expect(page.getByTestId("stat-held")).toContainText("2");
  // The access point has no ports: only the 8 and 5 ports of the switches count.
  await expect(page.getByTestId("stat-ports")).toContainText("/ 13");
  await expect(page.getByTestId("stat-unhealthy")).toContainText("Unhealthy");
});

test("a held plan badge links to the plan", async ({ page }) => {
  test.skip(REAL, "uses mock data");
  await openSignedIn(page, "/units");
  await page.getByRole("link", { name: /Plan 41 is waiting for approval/ }).click();
  await expect(page).toHaveURL(/\/plans\/41$/);
  await expect(page.getByRole("heading", { name: "Plan #41" })).toBeVisible();
});

test("a failing API shows an error and retry recovers", async ({ page }) => {
  test.skip(REAL, "uses the mock API");
  const api = await installMockApi(page, { loggedIn: true });
  api.failMethod("ListUnits", 503);
  await page.goto("/units");
  const alert = page.getByTestId("error-alert");
  await expect(alert).toContainText("Could not load data");
  api.failMethod("ListUnits", null);
  await alert.getByRole("button", { name: "Retry" }).click();
  await expect(page.getByTestId("unit-grid")).toBeVisible();
});

test("an access point card shows radios, WLANs and clients, not ports", async ({ page }) => {
  test.skip(REAL, "uses mock data");
  await openSignedIn(page, "/units");
  const summary = page.getByTestId("wireless-summary");
  await expect(summary).toHaveCount(1);
  const radios = summary.getByRole("listitem");
  await expect(radios).toHaveCount(2);
  await expect(radios.first()).toContainText("2.4 GHz");
  await expect(radios.first()).toContainText("Channel 6");
  await expect(radios.first()).toContainText("Up");
  await expect(summary).toContainText("3 WLANs \u00b7 1 not managed \u00b7 4 clients");
  await page.getByRole("link", { name: "lab-ap" }).click();
  await expect(page).toHaveURL(/\/units\/lab-ap%2F1$/);
});

test("with only access points there are no ports to count", async ({ page }) => {
  test.skip(REAL, "uses the mock API");
  const api = await installMockApi(page, { loggedIn: true });
  api.state.units = api.state.units.filter((u) => u["kind"] === "UNIT_KIND_ACCESS_POINT");
  await page.goto("/units");
  await expect(page.getByTestId("stat-ports")).toContainText("No switches");
});

test("clicking a unit opens its detail page", async ({ page }) => {
  test.skip(REAL, "uses mock data");
  await openSignedIn(page, "/units");
  await page.getByRole("link", { name: "lab-8" }).click();
  await expect(page).toHaveURL(/\/units\/lab-8%2F0$/);
  await expect(page.getByRole("heading", { name: "lab-8", level: 1 })).toBeVisible();
});

for (const width of [390, 1280]) {
  test(`units page has no horizontal overflow at ${width}px`, async ({ page }) => {
    await page.setViewportSize({ width, height: 800 });
    await openSignedIn(page, "/units");
    await expect(page.getByTestId("port-strip").first()).toBeVisible();
    await noHorizontalOverflow(page);
  });
}
