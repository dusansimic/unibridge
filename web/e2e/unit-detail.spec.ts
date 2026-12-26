// SPDX-License-Identifier: BSD-2-Clause
import { expect, test } from "@playwright/test";
import { noHorizontalOverflow, openSignedIn, REAL } from "./helpers";
import { installMockApi } from "./mock-api";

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

test("an access point has radios and WLANs, no front panel and no ports", async ({ page }) => {
  await openSignedIn(page, "/units/lab-ap%2F1");
  await expect(page.getByRole("heading", { name: "lab-ap", level: 1 })).toBeVisible();
  await expect(page.getByText("Front panel")).toHaveCount(0);
  await expect(page.getByTestId("port-strip")).toHaveCount(0);
  await expect(page.getByRole("tab", { name: "Ports" })).toHaveCount(0);
  await expect(page.getByRole("tab", { name: "VLANs" })).toHaveCount(0);
  await expect(page.getByRole("tab", { name: "WLANs" })).toHaveAttribute("aria-selected", "true");

  await expect(page.getByTestId("radio-1")).toContainText("2.4 GHz");
  await expect(page.getByTestId("radio-1")).toContainText("6 (auto)");
  await expect(page.getByTestId("radio-2")).not.toContainText("(auto) MHz");

  const rows = page.getByTestId("wlan-row");
  await expect(rows).toHaveCount(4);
  const home = rows.filter({ hasText: "Demo-Home" });
  await expect(home.getByTestId("wlan-radio")).toHaveText(["2.4 GHzUp", "5 GHzUp"]);
  await expect(home).toContainText("WPA2");
  await expect(rows.filter({ hasText: "Demo Visitors" })).toContainText("Open");
  await expect(rows.filter({ hasText: "Demo-Work" })).toContainText("20");
  const foreign = rows.filter({ hasText: "printer-setup" });
  await expect(foreign).toContainText("Not managed by unibridge");
  await expect(foreign.locator("[data-security]")).toHaveCount(0);
  await expect(page.locator('input[type="password"]')).toHaveCount(0);

  await page.getByRole("tab", { name: "Clients" }).click();
  await expect(page).toHaveURL(/tab=clients/);
  await expect(page.getByTestId("client-row")).toHaveCount(4);
  await page.getByRole("tab", { name: "Capabilities" }).click();
  await expect(page.getByTestId("capabilities")).toContainText("max_wlans_per_radio");
  await expect(page.locator('[data-capability="vlan_ids"]')).toContainText("untagged, 20");
  await page.getByRole("tab", { name: "Raw" }).click();
  await expect(page.getByTestId("raw")).toContainText('"kind": "wireless"');
  await expect(page.getByTestId("raw")).toContainText('"country": "US"');
});

test("an access point that was not read yet has no counts", async ({ page }) => {
  const api = await installMockApi(page, { loggedIn: true });
  delete api.state.units.find((u) => u["id"] === "lab-ap/1")!["wireless"];
  await page.goto("/units/lab-ap%2F1");
  await expect(page.getByText("No WLAN data yet")).toBeVisible();
  await page.getByRole("tab", { name: "Clients" }).click();
  await expect(page.getByText("No client data yet")).toBeVisible();
  await page.getByRole("tab", { name: "Raw" }).click();
  await expect(page.getByTestId("raw")).toContainText('"clients": null');
});

test("a tab of the other kind falls back to the default tab", async ({ page }) => {
  await openSignedIn(page, "/units/lab-ap%2F1?tab=vlans");
  await expect(page.getByRole("tab", { name: "WLANs" })).toHaveAttribute("aria-selected", "true");
  await expect(page.getByTestId("wlan-table")).toBeVisible();
  await page.goto("/units/lab-8%2F0?tab=clients");
  await expect(page.getByRole("tab", { name: "Ports" })).toHaveAttribute("aria-selected", "true");
});

test("200 clients and long network names fit a phone", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const api = await installMockApi(page, { loggedIn: true });
  const ap = api.state.units.find((u) => u["id"] === "lab-ap/1")!;
  const wifi = ap["wireless"] as {
    clients: Record<string, unknown>[];
    wlans: Record<string, unknown>[];
  };
  const first = wifi.clients[0]!;
  wifi.clients = Array.from({ length: 200 }, (_, i) => ({
    ...first,
    mac: `02:00:00:00:${String(Math.floor(i / 100)).padStart(2, "0")}:${String(i % 100).padStart(2, "0")}`,
  }));
  wifi.wlans.push(
    { radio: 1, ssid: "W".repeat(200), up: true },
    { radio: 1, ssid: "   spaced   name   ", up: false },
    { radio: 1, ssid: "", up: true },
    {
      radio: 1,
      ssid: "<img src=x onerror=alert(1)> \u05e9\u05dc\u05d5\u05dd \ud83d\udcf6",
      up: true,
    },
  );
  await page.goto("/units/lab-ap%2F1");
  await expect(page.getByTestId("wlan-row")).toHaveCount(8);
  await expect(page.getByText("(empty name)")).toBeVisible();
  await expect(page.locator('img[src="x"]')).toHaveCount(0);
  await noHorizontalOverflow(page);
  await page.getByRole("tab", { name: "Clients" }).click();
  await expect(page.getByTestId("client-row")).toHaveCount(200);
  await noHorizontalOverflow(page);
});
