// SPDX-License-Identifier: BSD-2-Clause
// The config pages with the mock API.
import { expect, test, type Page } from "@playwright/test";
import { noHorizontalOverflow, openSignedIn, REAL } from "./helpers";
import type { MockApi } from "./mock-api";

test.skip(REAL, "changes targets; the sim tests cover the real backend");

const open = async (page: Page, path: string, opts = {}) => (await openSignedIn(page, path, opts))!;

const calls = (api: MockApi, method: string) => api.calls.filter((c) => c.method === method);
const saveBar = (page: Page) => page.getByTestId("save-bar");
const save = (page: Page) => saveBar(page).getByRole("button", { name: "Save" });
const toolbar = (page: Page) => page.getByRole("toolbar", { name: "Protected ports of unit 1" });
const port = (page: Page, n: number) =>
  toolbar(page).getByRole("button", { name: `Protect port ${n}`, exact: true });

test("the list shows the targets, their units and problems", async ({ page }) => {
  await open(page, "/config");
  await expect(page.getByRole("heading", { name: "Configuration", level: 1 })).toBeVisible();
  const lab8 = page.getByTestId("target-lab-8");
  await expect(lab8).toContainText("tplink-ess");
  await expect(lab8).toContainText("192.0.2.12");
  await expect(lab8).toContainText("Uplink 1 · protected ports 1, 3 · gate on, max 2 ports");
  await expect(lab8).toContainText("Changed by admin, 5 minutes ago");
  await expect(page.getByTestId("target-rack").getByTestId("target-problem")).toContainText(
    "environment variable RACK_USER is not set",
  );
  await expect(page.getByTestId("file-banner")).toHaveCount(0);
  await expect(page.getByRole("link", { name: "Configuration", exact: true })).toBeVisible();
});

test("banners for a targets block in the file", async ({ page }) => {
  const api = await open(page, "/units");
  api.state.config.fileTargets = "FILE_TARGETS_IGNORED";
  await page.goto("/config");
  await expect(page.getByTestId("file-banner")).toContainText("does not use it any more");
  api.state.config.fileTargets = "FILE_TARGETS_IGNORED_CHANGED";
  await page.reload();
  await expect(page.getByTestId("file-banner")).toContainText("changed after the import");
});

test("empty state", async ({ page }) => {
  const api = await open(page, "/units");
  api.state.config.targets = [];
  await page.goto("/config");
  await expect(page.getByText("No targets")).toBeVisible();
  await page.getByRole("link", { name: "Add target" }).click();
  await expect(page).toHaveURL(/\/config\/new$/);
});

test("create a target", async ({ page }) => {
  const api = await open(page, "/config");
  await page.getByRole("link", { name: "Add target" }).click();
  await expect(save(page)).toBeDisabled();

  const name = page.getByLabel("Name", { exact: true });
  await name.fill("Bad Name");
  await save(page).click();
  await expect(page.getByText("Use a-z, 0-9, _ and -.").first()).toBeVisible();
  await expect(name).toBeFocused();
  await expect(page.getByText("Select a driver").last()).toBeVisible();
  expect(calls(api, "CreateTarget")).toHaveLength(0);

  await name.fill("new-switch");
  await page.getByLabel("Driver").selectOption("tplink-ess");
  await expect(page.getByText("TP-Link Easy Smart switches")).toBeVisible();
  await page.getByLabel("Address", { exact: true }).fill("192.0.2.30");
  await page.getByLabel("Username", { exact: true }).fill("admin");
  await page.getByLabel("Password", { exact: true }).selectOption("stored");
  const password = page.getByLabel("Password: new value");
  await expect(password).toHaveAttribute("type", "password");
  await expect(password).toHaveAttribute("autocomplete", "new-password");
  await password.fill("switch-secret-1");

  await page.getByRole("button", { name: "Add option" }).click();
  const option = page.getByTestId("option-row");
  await option.getByLabel("Name").fill("api_token");
  // The name looks secret.
  await expect(option.getByRole("switch", { name: "Secret" })).toBeChecked();
  await option.getByLabel("Value of api_token: new value").fill("token-secret-2");

  await page.getByLabel("Search the models for unit 1").fill("mini");
  await page.getByLabel("Model", { exact: true }).selectOption("USMINI");
  await expect(toolbar(page).getByRole("button")).toHaveCount(5);
  await port(page, 4).click();

  await save(page).click();
  await expect(page).toHaveURL(/\/config$/);
  await expect(page.getByText("Target new-switch created.")).toBeVisible();
  await expect(page.getByTestId("target-new-switch")).toContainText("protected ports 1, 4");
  expect(calls(api, "CreateTarget")[0]?.body).toMatchObject({
    spec: {
      name: "new-switch",
      driver: "tplink-ess",
      address: "192.0.2.30",
      username: "admin",
      password: { value: "switch-secret-1" },
      secretOptions: { api_token: { value: "token-secret-2" } },
      units: [{ index: 1, model: "USMINI", ports: { uplink: 1, protected: [1, 4] } }],
    },
  });
  // No secret stays in the page or in the storage of the browser.
  const stored = await page.evaluate(() => JSON.stringify([localStorage, sessionStorage]));
  expect(stored).not.toContain("secret-");
  expect(page.url()).not.toContain("secret-");
});

test("a unit with an access point model has no ports settings", async ({ page }) => {
  const api = await open(page, "/config/new");
  await page.getByLabel("Name", { exact: true }).fill("wifi");
  await page.getByLabel("Driver", { exact: true }).selectOption("sim");
  await expect(toolbar(page)).toBeVisible();
  await page.getByLabel("Model", { exact: true }).selectOption("UAL6");
  await expect(page.getByText("A wireless access point has no port settings.")).toBeVisible();
  await expect(toolbar(page)).toHaveCount(0);
  await expect(page.getByLabel("Maximum changed ports")).toHaveCount(0);
  await save(page).click();
  await expect(page.getByText("Target wifi created.")).toBeVisible();
  await expect(page.getByTestId("target-wifi")).toContainText("Access point (experimental)");
  const body = calls(api, "CreateTarget")[0]?.body as { spec: { units: object[] } };
  expect(body.spec.units[0]).toMatchObject({ model: "UAL6" });
  expect(body.spec.units[0]).not.toHaveProperty("ports");

  // The loaded unit is an access point too. A switch model brings the ports back.
  await page.getByTestId("target-wifi").getByRole("link", { name: /edit/i }).click();
  await expect(page.getByText("A wireless access point has no port settings.")).toBeVisible();
  await page.getByLabel("Model", { exact: true }).selectOption("US8");
  await expect(toolbar(page).getByRole("button")).toHaveCount(8);
});

test("a new target without a gate needs a confirmation", async ({ page }) => {
  const api = await open(page, "/config/new");
  await page.getByLabel("Name", { exact: true }).fill("open-gate");
  await page.getByLabel("Driver").selectOption("sim");
  await page.getByRole("switch", { name: "Hold risky plans for approval" }).click();
  await save(page).click();

  const dialog = page.getByRole("dialog", { name: "Add open-gate with these settings?" });
  await expect(dialog).toContainText("does not hold the first config push");
  await expect(dialog).toContainText("Unit 1: safety gate off");
  await dialog.getByRole("button", { name: "Cancel" }).click();
  await expect(dialog).toBeHidden();
  expect(calls(api, "CreateTarget")).toHaveLength(1);
  await expect(page.getByLabel("Name", { exact: true })).toHaveValue("open-gate");

  await save(page).click();
  await dialog.getByRole("button", { name: "Add target" }).click();
  await expect(page).toHaveURL(/\/config$/);
  await expect(page.getByText("Target open-gate created.")).toBeVisible();
  expect(calls(api, "CreateTarget").map((c) => !!c.body["confirmed"])).toEqual([
    false,
    false,
    true,
  ]);
});

test("a target with a problem can be saved without a change", async ({ page }) => {
  const api = await open(page, "/config/rack");
  await expect(page.getByTestId("target-problem")).toContainText("RACK_USER is not set");
  await expect(save(page)).toBeEnabled();
  await save(page).click();
  await expect(page).toHaveURL(/\/config$/);
  await expect(page.getByTestId("target-rack").getByTestId("target-problem")).toHaveCount(0);
  expect(calls(api, "UpdateTarget")).toHaveLength(1);
});

test("a user name in the address is refused at the field", async ({ page }) => {
  await open(page, "/config/lab-8");
  await expect(save(page)).toBeDisabled();
  const address = page.getByLabel("Address", { exact: true });
  await address.fill("http://admin:pw@192.0.2.12");
  await save(page).click();
  await expect(address).toHaveAttribute("aria-invalid", "true");
  await expect(page.getByTestId("save-errors")).toContainText("must not have a user name");
});

test("a name that exists already is refused at the field", async ({ page }) => {
  await open(page, "/config/new");
  await page.getByLabel("Name", { exact: true }).fill("lab-8");
  await page.getByLabel("Driver").selectOption("sim");
  await save(page).click();
  await expect(page.getByLabel("Name", { exact: true })).toHaveAttribute("aria-invalid", "true");
  await expect(page.getByTestId("save-errors")).toContainText("exists already");
});

test("an edit without a safety change saves without a dialog", async ({ page }) => {
  const api = await open(page, "/config/lab-8");
  await expect(page.getByLabel("Name", { exact: true })).toHaveAttribute("readonly", "");
  await expect(save(page)).toBeDisabled();
  await page.getByLabel("Poll interval").fill("30");
  await expect(save(page)).toBeEnabled();
  await save(page).click();
  await expect(page).toHaveURL(/\/config$/);
  const [update] = calls(api, "UpdateTarget");
  expect(update?.body).toMatchObject({
    etag: "etag-lab-8-1",
    spec: { poll: "30s", usernameEnv: "LAB_USER", password: { stored: true } },
  });
  expect(update?.body["confirmed"]).toBeUndefined();
  expect(calls(api, "UpdateTarget")).toHaveLength(1);
});

test("an edit of a protected port needs a confirmation", async ({ page }) => {
  const api = await open(page, "/config/lab-8");
  await expect(port(page, 3)).toHaveAttribute("aria-pressed", "true");
  await port(page, 3).click();
  await save(page).click();

  const dialog = page.getByRole("dialog", { name: "Apply these changes to lab-8?" });
  await expect(dialog).toContainText("Unit 1: protected ports 1, 3 → 1");
  await expect(dialog.getByTestId("safety-warning")).toContainText(
    "port 3 is no longer protected. UniFi can change it.",
  );
  await expect(dialog).toContainText("unibridge restarts the units of this target only.");
  await expect(dialog).toContainText("waits for your approval");

  await dialog.getByRole("button", { name: "Cancel" }).click();
  await expect(dialog).toBeHidden();
  expect(calls(api, "UpdateTarget")).toHaveLength(1);
  await expect(port(page, 3)).toHaveAttribute("aria-pressed", "false");

  await save(page).click();
  await dialog.getByRole("button", { name: "Apply changes" }).click();
  await expect(page).toHaveURL(/\/config$/);
  await expect(page.getByTestId("target-lab-8")).toContainText("protected port 1 ·");
  const updates = calls(api, "UpdateTarget");
  expect(updates).toHaveLength(3);
  expect(updates[2]?.body).toMatchObject({ confirmed: true, etag: "etag-lab-8-1" });
  expect(updates[2]?.body["spec"]).toEqual(updates[1]?.body["spec"]);

  await page.goto("/events");
  const row = page.getByTestId("event-row").filter({ hasText: "config.updated" });
  await expect(row).toContainText("target lab-8 changed by admin");
  await expect(row.locator("[data-tone]")).toHaveAttribute("data-tone", "primary");
});

test("a slow save says that it waits", async ({ page }) => {
  const api = await open(page, "/config/lab-8");
  api.delayMethod("UpdateTarget", 7_000);
  await page.getByLabel("Poll interval").fill("30");
  await save(page).click();
  await expect(saveBar(page).getByRole("button", { name: "Saving..." })).toBeDisabled();
  await expect(page.getByLabel("Poll interval")).toBeDisabled();
  await expect(page.getByText("Waiting for a running change to finish")).toBeVisible({
    timeout: 10_000,
  });
  await expect(page).toHaveURL(/\/config$/, { timeout: 10_000 });
});

test("a change of someone else stops the save", async ({ page }) => {
  const api = await open(page, "/config/lab-8");
  await page.getByLabel("Poll interval").fill("30");
  api.touchTarget("lab-8");
  await save(page).click();
  const alert = page.getByTestId("save-errors");
  await expect(alert).toContainText("Someone else changed this target after you opened it.");
  await expect(alert).toContainText("Your changes are not saved.");
  await expect(alert).toBeFocused();
  // The values stay, so that the user can copy them.
  await expect(page.getByLabel("Poll interval")).toHaveValue("30");
  await expect(save(page)).toBeDisabled();

  await alert.getByRole("button", { name: "Load the new version" }).click();
  await expect(page.getByLabel("Address", { exact: true })).toHaveValue("192.0.2.99");
  await expect(page.getByLabel("Poll interval")).toHaveValue("15");
  await expect(save(page)).toBeDisabled();
  await page.getByLabel("Poll interval").fill("30");
  await save(page).click();
  await expect(page).toHaveURL(/\/config$/);
  expect(calls(api, "UpdateTarget")[1]?.body["etag"]).toBe("etag-lab-8-1-other");
});

test("server validation errors show at the field and keep the input", async ({ page }) => {
  await open(page, "/config/lab-8");
  await page.getByLabel("Password", { exact: true }).selectOption("env");
  const env = page.getByLabel("Password: environment variable name");
  await env.fill("NOT_THERE");
  await save(page).click();
  await expect(page.getByTestId("save-errors")).toContainText(
    "password.env: environment variable NOT_THERE is not set",
  );
  await expect(env).toHaveAttribute("aria-invalid", "true");
  await expect(env).toBeFocused();
  await expect(env).toHaveValue("NOT_THERE");
  await expect(page.locator("#target-password-error")).toHaveText(
    "Environment variable NOT_THERE is not set",
  );
  // The message of the field goes away when the field changes.
  await env.fill("LAB_PASSWORD");
  await expect(page.locator("#target-password-error")).toHaveText("");
});

test("a server error of a unit shows at the unit", async ({ page }) => {
  const api = await open(page, "/config/lab-8");
  api.state.config.targets[0]!.spec.units[0]!.mac = "02:00:00:00:00:01";
  await page.getByLabel("Automatic MAC address of unit 1").uncheck();
  const mac = page.getByLabel("MAC address", { exact: true });
  await mac.fill("02:00:00:00:00:01");
  await save(page).click();
  await expect(mac).toHaveAttribute("aria-invalid", "true");
  await expect(mac).toBeFocused();
  await expect(page.getByTestId("unit-block")).toContainText("Unit lab-5/1 has the MAC");
});

test("replace and remove a stored password", async ({ page }) => {
  const api = await open(page, "/config/lab-8");
  await expect(page.getByText("A password is stored")).toBeVisible();
  await expect(page.locator('input[type="password"]')).toHaveCount(0);

  await page.getByRole("button", { name: /^Replace the password/ }).click();
  await expect(page.getByLabel("Password: new value")).toHaveValue("");
  await expect(page.getByText("Not saved yet: the new password replaces")).toBeVisible();
  await save(page).click();
  await expect(page.getByText("Enter the password")).toBeVisible();
  await page.getByRole("button", { name: "Keep the stored password" }).click();
  await expect(save(page)).toBeDisabled();

  await page.getByRole("button", { name: /^Remove the password/ }).click();
  await expect(page.getByText("Not saved yet: the stored password is removed.")).toBeVisible();
  await page.getByRole("button", { name: "Undo" }).click();
  await expect(page.getByText("A password is stored")).toBeVisible();

  await page.getByRole("button", { name: /^Replace the password/ }).click();
  await page.getByLabel("Password: new value").fill("next-secret-3");
  await save(page).click();
  await expect(page).toHaveURL(/\/config$/);
  expect(calls(api, "UpdateTarget")[0]?.body["spec"]).toMatchObject({
    password: { value: "next-secret-3" },
  });

  await page.getByRole("link", { name: "Edit lab-8" }).click();
  await expect(page.getByText("A password is stored")).toBeVisible();
  await page.getByRole("button", { name: /^Remove the password/ }).click();
  await save(page).click();
  await expect(page).toHaveURL(/\/config$/);
  const spec = calls(api, "UpdateTarget")[1]?.body["spec"] as Record<string, unknown>;
  expect(spec["password"]).toBeUndefined();
});

test("delete a target", async ({ page }) => {
  const api = await open(page, "/config");
  await page.getByRole("button", { name: "Delete lab-5" }).click();
  const dialog = page.getByRole("dialog", { name: "Delete lab-5?" });
  await expect(dialog).toContainText("Held plans are dropped.");
  await expect(dialog).toContainText("comes back adopted");
  await dialog.getByRole("button", { name: "Cancel" }).click();
  expect(calls(api, "DeleteTarget")).toHaveLength(0);

  await page.getByRole("button", { name: "Delete lab-5" }).click();
  await dialog.getByRole("button", { name: "Delete", exact: true }).click();
  await expect(dialog).toBeHidden();
  await expect(page.getByTestId("target-lab-5")).toHaveCount(0);
  // The dialog is the confirmation: one request, no second dialog.
  expect(calls(api, "DeleteTarget")).toHaveLength(1);
  expect(calls(api, "DeleteTarget")[0]?.body).toEqual({
    name: "lab-5",
    etag: "etag-lab-5-1",
    confirmed: true,
  });
});

test("delete of a changed target is refused", async ({ page }) => {
  const api = await open(page, "/config");
  await page.getByRole("button", { name: "Delete lab-8" }).click();
  api.touchTarget("lab-8");
  const dialog = page.getByRole("dialog", { name: "Delete lab-8?" });
  await dialog.getByRole("button", { name: "Delete", exact: true }).click();
  await expect(dialog.getByRole("alert")).toContainText("Someone else changed this target.");
});

test("non-admins see that the config is for admins", async ({ page }) => {
  const api = await open(page, "/config", { isAdmin: false });
  await expect(page.getByText("Admins only")).toBeVisible();
  await expect(page.getByRole("link", { name: "Configuration", exact: true })).toHaveCount(0);
  await page.goto("/config/lab-8");
  await expect(page.getByText("Admins only")).toBeVisible();
  expect(api.calls.filter((c) => c.service === "ConfigService")).toHaveLength(0);
  await page.goto("/units/lab-8%2F0");
  await expect(page.getByRole("heading", { name: "lab-8", level: 1 })).toBeVisible();
  await expect(page.getByRole("link", { name: "Edit config" })).toHaveCount(0);
});

test("the unit page links to the config of its target", async ({ page }) => {
  await open(page, "/units/lab-8%2F0");
  await page.getByRole("link", { name: "Edit config" }).click();
  await expect(page).toHaveURL(/\/config\/lab-8$/);
});

test("an unknown target", async ({ page }) => {
  await open(page, "/config/nope");
  await expect(page.getByText("Target not found")).toBeVisible();
});

test("asks before leaving with unsaved changes", async ({ page }) => {
  await open(page, "/config");
  await page.getByRole("link", { name: "Edit lab-8" }).click();
  await expect(page.getByLabel("Address", { exact: true })).toBeVisible();
  await page.getByLabel("Address", { exact: true }).fill("192.0.2.55");

  const dialog = page.getByRole("dialog", { name: "Leave without saving?" });
  await page.getByRole("link", { name: "Units", exact: true }).click();
  await dialog.getByRole("button", { name: "Stay" }).click();
  await expect(page).toHaveURL(/\/config\/lab-8$/);
  await expect(page.getByLabel("Address", { exact: true })).toHaveValue("192.0.2.55");

  await page.goBack();
  await expect(dialog).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(dialog).toBeHidden();

  // A reload or a closed tab asks too.
  const blocked = await page.evaluate(() => {
    const e = new Event("beforeunload", { cancelable: true });
    window.dispatchEvent(e);
    return e.defaultPrevented;
  });
  expect(blocked).toBe(true);

  await saveBar(page).getByRole("button", { name: "Cancel" }).click();
  await dialog.getByRole("button", { name: "Leave" }).click();
  await expect(page).toHaveURL(/\/config$/);
});

test("leaves without a question when nothing changed", async ({ page }) => {
  await open(page, "/config/lab-8");
  await saveBar(page).getByRole("button", { name: "Cancel" }).click();
  await expect(page).toHaveURL(/\/config$/);
});

const waitDialog = (page: Page, name: string) => page.getByRole("dialog", { name });

test("the confirm dialog says when the gate does not hold the next push", async ({ page }) => {
  await open(page, "/config/lab-8");
  await page.getByRole("switch", { name: "Hold risky plans for approval" }).click();
  await port(page, 3).click();
  await save(page).click();
  const dialog = waitDialog(page, "Apply these changes to lab-8?");
  await expect(dialog.getByTestId("safety-warning")).toHaveCount(2);
  await expect(dialog.getByTestId("safety-warning").last()).toContainText(
    "The safety gate does not hold the next config push",
  );
  await expect(dialog).not.toContainText("waits for your approval");
});

test("a port map that moves a protection shows a warning", async ({ page }) => {
  await open(page, "/config/lab-8");
  await page.getByRole("checkbox", { name: "Port map" }).check();
  await page.getByLabel("Device port for port 5 of unit 1").fill("3");
  await page.getByLabel("Device port for port 3 of unit 1").fill("5");
  await save(page).click();
  await expect(
    waitDialog(page, "Apply these changes to lab-8?").getByTestId("safety-warning"),
  ).toContainText("Device port 3 is no longer protected.");
});

test("a save goes on when the user leaves, and does not move the user", async ({ page }) => {
  const api = await open(page, "/config/lab-8");
  api.delayMethod("UpdateTarget", 2_000);
  await page.getByLabel("Poll interval").fill("30");
  await save(page).click();
  await expect(saveBar(page).getByRole("button", { name: "Cancel" })).toBeDisabled();
  await page.getByRole("link", { name: "Units", exact: true }).click();
  const dialog = waitDialog(page, "Leave during the save?");
  await expect(dialog).toContainText("The save does not stop when you leave.");
  await dialog.getByRole("button", { name: "Leave" }).click();
  await expect(page).toHaveURL(/\/units$/);
  await expect(page.getByText("Target lab-8 saved.")).toBeVisible();
  await expect(page).toHaveURL(/\/units$/);
});

test("a refused save shows a message after the user left", async ({ page }) => {
  const api = await open(page, "/config/lab-8");
  api.delayMethod("UpdateTarget", 2_000);
  await port(page, 3).click();
  await save(page).click();
  await page.getByRole("link", { name: "Units", exact: true }).click();
  await waitDialog(page, "Leave during the save?").getByRole("button", { name: "Leave" }).click();
  await expect(
    page.getByText("Target lab-8 was not saved. The changes need a confirmation."),
  ).toBeVisible();
  await expect(page).toHaveURL(/\/units$/);
});

test("a save without a network fails and is not sent later", async ({ page, context }) => {
  const api = await open(page, "/config/lab-8");
  await page.getByLabel("Poll interval").fill("30");
  await page.route("**/UpdateTarget", (route) => route.abort("internetdisconnected"));
  await context.setOffline(true);
  await save(page).click();
  await expect(page.getByTestId("save-errors")).toContainText("Cannot reach the server.");
  await page.unroute("**/UpdateTarget");
  await context.setOffline(false);
  // The next answer from the server shows that the page is online again.
  await page.getByRole("link", { name: "Units", exact: true }).click();
  await waitDialog(page, "Leave without saving?").getByRole("button", { name: "Leave" }).click();
  await expect(page.getByRole("heading", { name: "Units", level: 1 })).toBeVisible();
  expect(calls(api, "UpdateTarget")).toHaveLength(0);
});

test("a save without an answer does not say that nothing was saved", async ({ page }) => {
  const api = await open(page, "/config/lab-8");
  await page.getByLabel("Poll interval").fill("30");
  await page.route(
    "**/UpdateTarget",
    (route) => route.fulfill({ status: 504, contentType: "text/html", body: "<h1>timeout</h1>" }),
    { times: 1 },
  );
  await save(page).click();
  const alert = page.getByTestId("save-errors");
  await expect(alert).toContainText("It is not known if the target was saved");
  await expect(alert).not.toContainText("was not saved");
  // The first save did work on the server.
  api.touchTarget("lab-8");
  await save(page).click();
  await expect(alert).toContainText("Your save without an answer can be the reason.");
  await expect(alert).not.toContainText("Someone else");
});

test("log out asks when there are unsaved changes", async ({ page }) => {
  const api = await open(page, "/config/lab-8");
  await page.getByLabel("Poll interval").fill("30");
  const logOut = async () => {
    await page.getByRole("button", { name: /^User menu/ }).click();
    await page.getByRole("menuitem", { name: "Log out" }).click();
  };
  await logOut();
  const dialog = waitDialog(page, "Log out without saving?");
  await dialog.getByRole("button", { name: "Stay" }).click();
  await expect(dialog).toBeHidden();
  await expect(page.getByLabel("Poll interval")).toHaveValue("30");
  expect(calls(api, "Logout")).toHaveLength(0);
  await logOut();
  await dialog.getByRole("button", { name: "Log out" }).click();
  await expect(page).toHaveURL(/\/login/);
});

test("an expired session says that the changes were not saved", async ({ page }) => {
  const api = await open(page, "/config/lab-8");
  await page.getByLabel("Poll interval").fill("30");
  api.expireSession();
  await save(page).click();
  await expect(page).toHaveURL(/\/login/);
  await expect(
    page.getByText("Your session expired. Target lab-8 was not saved. Sign in again."),
  ).toBeVisible();
});

test("an expired session after a good save does not say that it failed", async ({ page }) => {
  const api = await open(page, "/config/lab-8");
  await page.getByLabel("Poll interval").fill("30");
  api.delayMethod("ListTargets", 500);
  page.on("response", (r) => {
    if (r.url().endsWith("/UpdateTarget")) api.expireSession();
  });
  await save(page).click();
  await expect(page.getByText("Your session expired. Sign in again.")).toBeVisible();
  await expect(page.getByText("not saved")).toHaveCount(0);
});

test("the log out question goes away when the save ends", async ({ page }) => {
  const api = await open(page, "/config/lab-8");
  api.delayMethod("UpdateTarget", 2_000);
  await page.getByLabel("Poll interval").fill("30");
  await save(page).click();
  await page.getByRole("button", { name: /^User menu/ }).click();
  await page.getByRole("menuitem", { name: "Log out" }).click();
  await expect(waitDialog(page, "Log out during the save?")).toBeVisible();
  await expect(page.getByText("Target lab-8 saved.")).toBeVisible();
  await expect(page.getByRole("dialog")).toHaveCount(0);
  await expect(page).toHaveURL(/\/config$/);
});

test("a delete without an answer says that the result is not known", async ({ page }) => {
  await open(page, "/config");
  await page.route("**/DeleteTarget", (route) =>
    route.fulfill({ status: 500, contentType: "text/html", body: "<h1>error</h1>" }),
  );
  await page.getByRole("button", { name: "Delete lab-5" }).click();
  const dialog = page.getByRole("dialog", { name: "Delete lab-5?" });
  await dialog.getByRole("button", { name: "Delete", exact: true }).click();
  await expect(dialog.getByRole("alert")).toContainText("The target can be deleted already");
});

test("an empty variable name of the username is refused", async ({ page }) => {
  const api = await open(page, "/config/lab-8");
  await page.getByLabel("Username", { exact: true }).fill("");
  await save(page).click();
  await expect(page.getByText("Enter the name of an environment variable")).toBeVisible();
  expect(calls(api, "UpdateTarget")).toHaveLength(0);
});

test("the secret switch on and off keeps the value of an option", async ({ page }) => {
  await open(page, "/config/lab-5");
  const row = page.getByRole("group", { name: "Option ports" });
  const secret = row.getByRole("switch", { name: "Secret" });
  await secret.click();
  await secret.click();
  await expect(row.getByLabel("Value of ports")).toHaveValue("5");
  await expect(save(page)).toBeDisabled();
});

test("the port editor works with the keyboard", async ({ page }) => {
  await open(page, "/config/lab-8");
  const uplink = page.getByRole("button", { name: "Port 1, uplink, always protected" });
  await expect(uplink).toHaveAttribute("aria-pressed", "true");
  await expect(uplink).toHaveAttribute("aria-disabled", "true");
  await uplink.focus();
  await page.keyboard.press("ArrowRight");
  await expect(port(page, 2)).toBeFocused();
  await page.keyboard.press("Space");
  await expect(port(page, 2)).toHaveAttribute("aria-pressed", "true");
  await page.keyboard.press("End");
  await expect(port(page, 8)).toBeFocused();
  await page.keyboard.press("Enter");
  await expect(port(page, 8)).toHaveAttribute("aria-pressed", "true");
  await page.keyboard.press("Home");
  await expect(uplink).toBeFocused();
  await page.keyboard.press("Space");
  await expect(uplink).toHaveAttribute("aria-pressed", "true");
  // One tab stop for the row.
  await page.keyboard.press("Tab");
  await expect(page.getByRole("checkbox", { name: "Port map" })).toBeFocused();

  // A new uplink keeps the protection of the old one.
  await page.getByLabel("Uplink port of unit 1").selectOption("5");
  await expect(
    page.getByRole("button", { name: "Port 5, uplink, always protected" }),
  ).toBeVisible();
  await expect(port(page, 1)).toHaveAttribute("aria-pressed", "true");
});

test("a port map with a double device port is refused", async ({ page }) => {
  const api = await open(page, "/config/lab-8");
  await page.getByRole("checkbox", { name: "Port map" }).check();
  const second = page.getByLabel("Device port for port 2 of unit 1");
  await expect(second).toHaveValue("2");
  await second.fill("3");
  await save(page).click();
  await expect(page.getByText("Ports 2 and 3 both use device port 3")).toBeVisible();
  await expect(page.getByLabel("Device port for port 3 of unit 1")).toBeFocused();
  expect(calls(api, "UpdateTarget")).toHaveLength(0);
});

for (const width of [390, 1280]) {
  test(`no horizontal scroll at ${width} px`, async ({ page }) => {
    await page.setViewportSize({ width, height: 844 });
    const api = await open(page, "/config");
    await expect(page.getByTestId("target-lab-8")).toBeVisible();
    await noHorizontalOverflow(page);
    api.state.config.targets[0]!.spec.address = `unix:/${"a-very-long-path/".repeat(6)}x.sock`;
    await page.goto("/config/rack");
    await expect(toolbar(page).getByRole("button")).toHaveCount(52);
    await page.getByRole("checkbox", { name: "Port map" }).check();
    await noHorizontalOverflow(page);
    await port(page, 2).click();
    await save(page).click();
    await expect(page.getByRole("dialog")).toBeVisible();
    await noHorizontalOverflow(page);
  });
}
