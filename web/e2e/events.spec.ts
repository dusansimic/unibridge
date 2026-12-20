// SPDX-License-Identifier: BSD-2-Clause
import { expect, test } from "@playwright/test";
import { noHorizontalOverflow, openSignedIn, REAL } from "./helpers";

test("events page merges history with the live stream", async ({ page }) => {
  await openSignedIn(page, "/events");
  await expect(page.getByRole("heading", { name: "Events", level: 1 })).toBeVisible();
  if (REAL) return;
  const rows = page.getByTestId("event-row");
  await expect(rows.first()).toContainText("Live: inform accepted by controller");
  await expect(rows).toHaveCount(13);
});

test("events can be filtered and paused", async ({ page }) => {
  test.skip(REAL, "uses mock data");
  await openSignedIn(page, "/events");
  const rows = page.getByTestId("event-row");
  await expect(rows.first()).toBeVisible();
  await page.getByLabel("Unit").selectOption("lab-5/0");
  for (const text of await rows.allTextContents()) expect(text).toContain("lab-5/0");
  await page.getByLabel("Kind").selectOption("plan.failed");
  await expect(rows).toHaveCount(1);
  await expect(rows.first()).toContainText("Plan 39 failed");

  await page.getByRole("button", { name: "Pause" }).click();
  await expect(page.getByTestId("live-status")).toHaveText("Paused");
  await page.getByRole("button", { name: "Resume" }).click();
  await expect(page.getByTestId("live-status")).not.toHaveText("Paused");
});

test("unhandled keys page", async ({ page }) => {
  test.skip(REAL, "uses mock data");
  await openSignedIn(page, "/unhandled");
  await expect(page.getByRole("cell", { name: "mgmt_network_guest.*" })).toBeVisible();
  await expect(page.getByRole("cell", { name: "14" })).toBeVisible();
});

test("events page fits a phone", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await openSignedIn(page, "/events");
  await expect(page.getByTestId("events-table")).toBeVisible();
  await noHorizontalOverflow(page);
});
