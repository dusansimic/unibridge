// SPDX-License-Identifier: BSD-2-Clause
import { expect, test } from "@playwright/test";
import { noHorizontalOverflow, openSignedIn, REAL } from "./helpers";

test("plans page defaults to held plans and filters", async ({ page }) => {
  await openSignedIn(page, "/plans");
  await expect(page.getByRole("heading", { name: "Plans", level: 1 })).toBeVisible();
  if (REAL) return;
  const rows = page.getByTestId("plans-table").locator("tbody tr");
  await expect(rows).toHaveCount(1);
  await expect(rows.first()).toContainText("#41");
  await expect(rows.first()).toContainText("first-push");
  await expect(rows.first()).toContainText("6");
  await page.getByRole("tab", { name: "All" }).click();
  await expect(rows).toHaveCount(4);
  await page.getByRole("tab", { name: "Failed" }).click();
  await expect(rows).toHaveCount(1);
  await expect(rows.first()).toContainText("#39");
  await page.getByRole("tab", { name: "Superseded" }).click();
  await expect(rows.first()).toContainText("#38");
  // Known reasons have plain text; an unknown one is a neutral chip with the raw id.
  await expect(rows.first().getByText("vlan-mode")).toHaveAttribute("data-known", "true");
  await expect(rows.first().getByText("future-rule")).toHaveAttribute("data-known", "false");
});

test("approve a held plan", async ({ page }) => {
  test.skip(REAL, "would change real device state");
  const api = await openSignedIn(page, "/plans/41");
  await expect(page.getByRole("heading", { name: "Plan #41" })).toBeVisible();
  await expect(page.getByTestId("plan-diff-row")).toHaveCount(6);
  await expect(page.getByTestId("gate-reasons")).toContainText(
    "First config from the controller after adoption",
  );
  await expect(page.getByTestId("commit-errors")).toContainText("mgmt_network_guest");
  await expect(page.getByTestId("approve-callout")).toContainText("What happens if you approve");
  await page.getByRole("button", { name: "Approve" }).click();
  const dialog = page.getByRole("dialog", { name: /Approve plan #41/ });
  await expect(dialog).toContainText("6 changes");
  await expect(dialog).toContainText("First config from the controller after adoption");
  await expect(dialog).toContainText("more ports than the auto-apply limit");
  await dialog.getByRole("button", { name: "Cancel" }).click();
  await expect(dialog).toBeHidden();
  expect(api!.calls.filter((c) => c.method === "ApprovePlan")).toHaveLength(0);

  await page.getByRole("button", { name: "Approve" }).click();
  await page.getByRole("button", { name: "Approve and apply" }).click();
  await expect(page.getByText(/Plan #41 approved/)).toBeVisible();
  const call = api!.calls.find((c) => c.method === "ApprovePlan");
  expect(call?.body).toMatchObject({ id: "41" });
  // The page refreshes: status flips and the button goes away.
  await expect(page.getByText("Applied", { exact: true })).toBeVisible();
  await expect(page.getByRole("button", { name: "Approve" })).toHaveCount(0);
  await expect(page.getByTestId("plan-diff-result").first()).toHaveText("OK");
});

test("only held plans show Approve; failed plans show results", async ({ page }) => {
  test.skip(REAL, "uses mock data");
  await openSignedIn(page, "/plans/39");
  await expect(page.getByRole("button", { name: "Approve" })).toHaveCount(0);
  await expect(page.getByText("1 of 2 changes failed to apply")).toBeVisible();
  await expect(page.getByText("port 2 is protected")).toBeVisible();
});

test("a failed approve keeps the dialog open and reports the error", async ({ page }) => {
  test.skip(REAL, "uses the mock API");
  const api = await openSignedIn(page, "/plans/41");
  api!.failMethod("ApprovePlan", 500);
  await page.getByRole("button", { name: "Approve" }).click();
  await page.getByRole("button", { name: "Approve and apply" }).click();
  await expect(page.getByText(/Could not approve plan #41/)).toBeVisible();
  await expect(page.getByRole("dialog")).toBeVisible();
});

test("plan detail fits a phone", async ({ page }) => {
  test.skip(REAL, "uses mock data");
  await page.setViewportSize({ width: 390, height: 844 });
  await openSignedIn(page, "/plans/41");
  await expect(page.getByTestId("plan-diff-row").first()).toBeVisible();
  await noHorizontalOverflow(page);
});
