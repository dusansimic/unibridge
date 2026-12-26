// SPDX-License-Identifier: BSD-2-Clause
// The connection to the UniFi controller with the mock API.
import { expect, test, type Page } from "@playwright/test";
import { noHorizontalOverflow, openSignedIn, REAL } from "./helpers";
import type { MockApi } from "./mock-api";
import { FINGERPRINT, makeController, WRONG_KEY } from "./mock-controller";

test.skip(REAL, "changes the connection to the controller");

const open = async (page: Page, path: string, opts = {}) => (await openSignedIn(page, path, opts))!;

/** Opens the app with a saved connection. */
async function openSaved(page: Page, path: string): Promise<MockApi> {
  const api = await open(page, "/units");
  api.state.controller = makeController(Date.now());
  await page.goto(path);
  return api;
}

const calls = (api: MockApi, method: string) => api.calls.filter((c) => c.method === method);
const card = (page: Page) => page.getByTestId("controller-card");
const bar = (page: Page) => page.getByTestId("save-bar");
const save = (page: Page) => bar(page).getByRole("button", { name: "Save" });
const testButton = (page: Page) => bar(page).getByRole("button", { name: "Test connection" });
const address = (page: Page) => page.getByLabel("Address", { exact: true });
const fingerprint = (page: Page) => page.getByLabel("Fingerprint (SHA-256)");
const newKey = (page: Page) => page.getByLabel("API key: new value");

test("set up: off, pin the certificate, test and save", async ({ page }) => {
  const api = await open(page, "/config");
  await expect(card(page)).toContainText("This is optional.");
  await card(page).getByRole("link", { name: "Set up the Controller API" }).click();
  await expect(page).toHaveURL(/\/config\/controller$/);
  await expect(page.getByRole("heading", { name: "Controller API", level: 1 })).toBeVisible();
  await expect(save(page)).toBeDisabled();

  // The first error gets the focus. Nothing is sent.
  await testButton(page).click();
  await expect(address(page)).toBeFocused();
  await expect(address(page)).toHaveAttribute("aria-invalid", "true");
  await expect(page.getByText("Enter the API key")).toBeVisible();
  expect(calls(api, "TestController")).toHaveLength(0);

  await address(page).fill("https://192.0.2.1");
  await expect(page.getByLabel("Site", { exact: true })).toHaveAttribute("placeholder", "default");
  await newKey(page).fill("typed-api-key-1");
  await expect(newKey(page)).toHaveAttribute("type", "password");

  // Without a pin the console is not trusted.
  await testButton(page).click();
  await expect(bar(page).getByTestId("test-result")).toContainText("is not trusted");

  await page.getByRole("button", { name: "Get certificate" }).click();
  const certificate = page.getByTestId("certificate");
  await expect(certificate).toContainText("3F:9A:1C:07");
  await expect(certificate).toContainText("CN=unifi.local");
  await expect(certificate).toContainText("2027-06-01");
  await expect(certificate).toContainText("Compare the fingerprint");
  await expect(certificate).not.toContainText("A pin is not necessary");
  // Nothing fills the field without a click, and the key is not in this request.
  await expect(fingerprint(page)).toHaveValue("");
  expect(calls(api, "GetControllerCertificate")[0]?.body).toEqual({ url: "https://192.0.2.1" });
  await certificate.getByRole("button", { name: "Use this certificate" }).click();
  await expect(fingerprint(page)).toHaveValue(FINGERPRINT);
  // The result of the test was for other values.
  await expect(bar(page).getByTestId("test-result")).toHaveCount(0);

  await testButton(page).click();
  await expect(bar(page).getByTestId("test-result")).toContainText(
    "Connected to site Default. UniFi Network 11.1.61.",
  );
  expect(calls(api, "SaveController")).toHaveLength(0);
  await page.getByLabel("Site", { exact: true }).fill("lab");
  await expect(bar(page).getByTestId("test-result")).toHaveCount(0);

  await save(page).click();
  await expect(page).toHaveURL(/\/config$/);
  await expect(page.getByText("Controller API saved.")).toBeVisible();
  await expect(card(page)).toContainText("https://192.0.2.1");
  await expect(card(page)).toContainText("Certificate pinned");
  await expect(card(page)).toContainText("Stored");
  await expect(card(page)).toContainText("Changed by admin");
  expect(calls(api, "SaveController")[0]?.body).toEqual({
    api: {
      url: "https://192.0.2.1",
      site: "lab",
      fingerprint: FINGERPRINT,
      apiKey: { value: "typed-api-key-1" },
    },
  });

  // The key is not in the page, the address or the storage of the browser.
  const stored = await page.evaluate(() => JSON.stringify([localStorage, sessionStorage]));
  expect(stored).not.toContain("typed-api-key");
  expect(page.url()).not.toContain("typed-api-key");
  await card(page).getByRole("link", { name: "Edit the Controller API" }).click();
  await expect(page.getByText("A key is stored")).toBeVisible();
  await expect(page.locator('input[type="password"]')).toHaveCount(0);

  await page.goto("/events");
  const row = page.getByTestId("event-row").filter({ hasText: "controller.saved" });
  await expect(row).toContainText("connection to the controller API saved by admin");
  await expect(row.locator("[data-tone]")).toHaveAttribute("data-tone", "primary");
});

test("a new address or certificate needs the key again", async ({ page }) => {
  const api = await openSaved(page, "/config/controller");
  await expect(page.getByText("A key is stored")).toBeVisible();
  await expect(save(page)).toBeDisabled();

  // The same address and fingerprint in another spelling keep the stored key.
  await address(page).fill("https://192.0.2.1/");
  await fingerprint(page).fill(FINGERPRINT.toUpperCase());
  await expect(page.getByText("A key is stored")).toBeVisible();
  await testButton(page).click();
  await expect(bar(page).getByTestId("test-result")).toContainText("Connected to site Default");
  expect(calls(api, "TestController")[0]?.body).toMatchObject({
    api: { apiKey: { stored: true } },
  });

  await address(page).fill("https://192.0.2.2");
  // The old fingerprint stays.
  await expect(fingerprint(page)).toHaveValue(FINGERPRINT.toUpperCase());
  await expect(page.getByText("Enter the key again: the address")).toBeVisible();
  await expect(newKey(page)).toHaveValue("");
  await expect(page.getByRole("button", { name: "Keep the stored key" })).toHaveCount(0);
  await save(page).click();
  await expect(page.getByText("Enter the API key", { exact: true })).toBeVisible();
  await expect(newKey(page)).toBeFocused();
  expect(calls(api, "SaveController")).toHaveLength(0);

  // Back to the saved address: the stored key is good again.
  await address(page).fill("https://192.0.2.1");
  await expect(page.getByText("A key is stored")).toBeVisible();

  // The same rule for the certificate.
  await fingerprint(page).fill("");
  await expect(newKey(page)).toBeVisible();
  await newKey(page).pressSequentially("typed-api-key-2");
  await expect(newKey(page)).toBeFocused();
  // The stored key cannot be kept here, so there is no button for it.
  await expect(page.getByRole("button", { name: "Keep the stored key" })).toHaveCount(0);
  await save(page).click();
  await expect(page).toHaveURL(/\/config$/);
  await expect(card(page)).toContainText("Certificate checked by the system CAs");
  expect(calls(api, "SaveController")[0]?.body).toMatchObject({
    etag: "controller-1",
    api: { apiKey: { value: "typed-api-key-2" } },
  });
});

test("a key in an environment variable", async ({ page }) => {
  const api = await openSaved(page, "/config/controller");
  await page.getByLabel("API key", { exact: true }).selectOption("env");
  const env = page.getByLabel("API key: environment variable name");
  await env.fill("NOT_THERE");
  // A refused test marks the field, as a refused save does.
  await testButton(page).click();
  await expect(bar(page).getByTestId("test-result")).toContainText("Correct the marked fields.");
  await expect(env).toHaveAttribute("aria-invalid", "true");
  await expect(page.locator("#controller-key-error")).toHaveText(
    "Environment variable NOT_THERE is not set",
  );
  await save(page).click();
  await expect(env).toHaveAttribute("aria-invalid", "true");
  await expect(env).toBeFocused();
  await expect(page.locator("#controller-key-error")).toHaveText(
    "Environment variable NOT_THERE is not set",
  );
  await env.fill("UNIFI_API_KEY");
  await expect(page.locator("#controller-key-error")).toHaveText("");
  await save(page).click();
  await expect(page).toHaveURL(/\/config$/);
  await expect(card(page)).toContainText("Variable UNIFI_API_KEY");
  expect(calls(api, "SaveController")).toHaveLength(2);
});

test("a refused key shows the error of the console", async ({ page }) => {
  await openSaved(page, "/config/controller");
  await page.getByRole("button", { name: /^Replace the key/ }).click();
  await newKey(page).fill(WRONG_KEY);
  await testButton(page).click();
  await expect(bar(page).getByTestId("test-result")).toContainText(
    "The console refused the API key",
  );
  await newKey(page).fill("another-api-key");
  await expect(bar(page).getByTestId("test-result")).toHaveCount(0);
});

test("the certificate result goes away when the address changes", async ({ page }) => {
  await open(page, "/config/controller");
  await page.getByRole("button", { name: "Get certificate" }).click();
  await expect(address(page)).toBeFocused();
  await address(page).fill("https://192.0.2.1");
  await page.getByRole("button", { name: "Get certificate" }).click();
  await expect(page.getByTestId("certificate")).toBeVisible();
  await address(page).fill("https://192.0.2.9");
  await expect(page.getByTestId("certificate")).toHaveCount(0);
});

test("a change of someone else stops the save", async ({ page }) => {
  const api = await openSaved(page, "/config/controller");
  await page.getByLabel("Site", { exact: true }).fill("lab");
  api.state.controller = { ...api.state.controller!, etag: "controller-other", site: "hq" };
  await save(page).click();
  const alert = page.getByTestId("save-errors");
  await expect(alert).toContainText("Someone else changed the connection after you opened it.");
  await expect(alert).toBeFocused();
  await expect(page.getByLabel("Site", { exact: true })).toHaveValue("lab");
  await expect(save(page)).toBeDisabled();
  await alert.getByRole("button", { name: "Load the new version" }).click();
  await expect(page.getByLabel("Site", { exact: true })).toHaveValue("hq");
  await page.getByLabel("Site", { exact: true }).fill("lab");
  await save(page).click();
  await expect(page).toHaveURL(/\/config$/);
  expect(calls(api, "SaveController")[1]?.body["etag"]).toBe("controller-other");
});

test("asks before leaving with unsaved changes", async ({ page }) => {
  await openSaved(page, "/config/controller");
  await page.getByLabel("Site", { exact: true }).fill("lab");
  await bar(page).getByRole("button", { name: "Cancel" }).click();
  const dialog = page.getByRole("dialog", { name: "Leave without saving?" });
  await dialog.getByRole("button", { name: "Stay" }).click();
  await expect(page).toHaveURL(/\/config\/controller$/);
  await bar(page).getByRole("button", { name: "Cancel" }).click();
  await dialog.getByRole("button", { name: "Leave" }).click();
  await expect(page).toHaveURL(/\/config$/);
});

test("remove the connection, with the etag", async ({ page }) => {
  const api = await openSaved(page, "/config");
  await card(page).getByRole("button", { name: "Remove the Controller API" }).click();
  const dialog = page.getByRole("dialog", { name: "Remove the Controller API?" });
  await dialog.getByRole("button", { name: "Cancel" }).click();
  expect(calls(api, "DeleteController")).toHaveLength(0);

  await card(page).getByRole("button", { name: "Remove the Controller API" }).click();
  api.state.controller = { ...api.state.controller!, etag: "controller-other" };
  await dialog.getByRole("button", { name: "Remove", exact: true }).click();
  await expect(dialog.getByRole("alert")).toContainText("Someone else changed the connection.");
  await dialog.getByRole("button", { name: "Cancel" }).click();

  await card(page).getByRole("button", { name: "Remove the Controller API" }).click();
  await dialog.getByRole("button", { name: "Remove", exact: true }).click();
  await expect(dialog).toBeHidden();
  await expect(card(page)).toContainText("This is optional.");
  expect(calls(api, "DeleteController")[1]?.body).toEqual({ etag: "controller-other" });
});

test("a problem and a load failure do not hide the targets", async ({ page }) => {
  const api = await open(page, "/units");
  api.state.controller = {
    ...makeController(Date.now()),
    env: "UNIFI_API_KEY",
    problem: "environment variable UNIFI_API_KEY is not set",
  };
  await page.goto("/config");
  await expect(card(page).getByRole("alert")).toContainText("UNIFI_API_KEY is not set");

  api.failMethod("GetController", 500);
  await page.reload();
  await expect(card(page).getByTestId("error-alert")).toContainText(
    "Could not load the connection",
    { timeout: 10_000 },
  );
  await expect(page.getByTestId("target-lab-8")).toBeVisible();
});

test("a target with the name controller has its own page", async ({ page }) => {
  const api = await open(page, "/units");
  api.state.config.targets[0]!.spec.name = "controller";
  await page.goto("/config");
  await page.getByRole("link", { name: "Edit controller", exact: true }).click();
  await expect(page.getByRole("heading", { name: "Edit controller", level: 1 })).toBeVisible();
});

test("non-admins cannot open the page", async ({ page }) => {
  const api = await open(page, "/config/controller", { isAdmin: false });
  await expect(page.getByText("Admins only")).toBeVisible();
  expect(api.calls.filter((c) => c.service === "ControllerService")).toHaveLength(0);
});

for (const width of [390, 1280]) {
  test(`no horizontal scroll at ${width} px`, async ({ page }) => {
    await page.setViewportSize({ width, height: 844 });
    const api = await open(page, "/units");
    api.state.controller = {
      ...makeController(Date.now()),
      url: `https://${"a-very-long-name.".repeat(5)}example`,
      problem: "environment variable UNIFI_API_KEY is not set",
    };
    await page.goto("/config");
    await expect(card(page)).toContainText("Certificate pinned");
    await noHorizontalOverflow(page);
    await page.goto("/config/controller");
    await page.getByRole("button", { name: "Get certificate" }).click();
    await expect(page.getByTestId("certificate")).toBeVisible();
    await noHorizontalOverflow(page);
  });
}
