// SPDX-License-Identifier: BSD-2-Clause
import { expect, test } from "@playwright/test";
import { noHorizontalOverflow, openSignedIn, REAL } from "./helpers";

test.skip(REAL, "uses mock data");

test("unit detail header and ports tab", async ({ page }) => {
  await openSignedIn(page, "/units/lab-8%2F0");
  await expect(page.getByRole("heading", { name: "lab-8", level: 1 })).toBeVisible();
  await expect(page).toHaveTitle(/lab-8/);
  await expect(page.getByText("UniFi Switch 8")).toBeVisible();
  await expect(page.getByText("02:3a:5e:01:c4:9d")).toBeVisible();
  await expect(page.getByText("023A5E01C49D")).toBeVisible();
  await expect(page.getByRole("link", { name: /Controller/ })).toHaveAttribute(
    "href",
    "http://192.0.2.10:8080/inform",
  );
  // uplink and protected markers on the strip
  await expect(page.getByTestId("port-1")).toHaveAccessibleName(/uplink, protected/);
  // ports table
  const rows = page.getByTestId("ports-table").locator("tbody tr");
  await expect(rows).toHaveCount(8);
  await expect(page.getByTestId("port-row-3")).toContainText("100 Mbps");
  await expect(page.getByTestId("rx-bytes-2")).not.toHaveText("\u2014");
});

test("tabs switch between vlans, capabilities and raw", async ({ page }) => {
  await openSignedIn(page, "/units/lab-8%2F0");
  await page.getByRole("tab", { name: "VLANs" }).click();
  await expect(page).toHaveURL(/tab=vlans/);
  await expect(page.getByTestId("vlan-matrix")).toBeVisible();
  await expect(page.getByTestId("cell-2-10")).toHaveAttribute("data-membership", "U");
  await expect(page.getByTestId("cell-1-20")).toHaveAttribute("data-membership", "T");
  await page.getByRole("tab", { name: "Capabilities" }).click();
  await expect(page.getByTestId("capabilities")).toContainText("byte_counters");
  await expect(page.locator('[data-capability="lacp"]')).toHaveAttribute("data-on", "false");
  await expect(page.locator('[data-capability="vlan_8021q"]')).toHaveAttribute("data-on", "true");
  await page.getByRole("tab", { name: "Raw" }).click();
  await expect(page.getByTestId("raw")).toContainText('"id": "lab-8/0"');
});

test("byte counters show a dash when the capability is off", async ({ page }) => {
  await openSignedIn(page, "/units/lab-5%2F0");
  await expect(page.getByTestId("rx-bytes-2")).toHaveText("\u2014");
  await expect(page.getByTestId("tx-bytes-2")).toHaveText("\u2014");
  await expect(page.getByText("collect: dial tcp 192.0.2.12:80")).toBeVisible();
});

test("an unknown unit shows not found", async ({ page }) => {
  await openSignedIn(page, "/units/nope%2F0");
  await expect(page.getByText("Unit not found")).toBeVisible();
});

test("wide tables scroll inside their container on a phone", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await openSignedIn(page, "/units/lab-8%2F0");
  await expect(page.getByTestId("ports-table")).toBeVisible();
  await noHorizontalOverflow(page);
});

test("port strip tooltip shows speed, duplex, PVID and VLANs", async ({ page }) => {
  test.skip(REAL, "uses mock data");
  await openSignedIn(page, "/units/lab-8%2F0");
  await page.getByTestId("port-1").hover();
  const tip = page.getByTestId("port-tip");
  await expect(tip).toContainText("Port 1");
  await expect(tip).toContainText("uplink");
  await expect(tip).toContainText("PVID");
  await expect(tip).toContainText("Duplex");
});
