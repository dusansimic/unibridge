// SPDX-License-Identifier: BSD-2-Clause
import { expect, test } from "@playwright/test";
import { openSignedIn, PASS, REAL, signIn, USER } from "./helpers";
import { installMockApi } from "./mock-api";

test("anonymous visitors are sent to login and return to their page", async ({ page }) => {
  if (!REAL) await installMockApi(page, { loggedIn: false });
  await page.goto("/plans/41");
  await expect(page).toHaveURL(/\/login\?next=%2Fplans%2F41$/);
  await page.getByLabel("Username").fill(USER);
  await page.getByLabel("Password").fill(PASS);
  await page.getByRole("button", { name: "Sign in" }).click();
  await expect(page).toHaveURL(/\/plans\/41$/);
});

test("login shows field errors and a server error", async ({ page }) => {
  test.skip(REAL, "uses mock credentials");
  await installMockApi(page, { loggedIn: false });
  await page.goto("/login");
  await expect(page).toHaveTitle(/Sign in/);
  const button = page.getByRole("button", { name: "Sign in" });
  await expect(button).toBeDisabled();
  await page.getByLabel("Password").press("Enter");
  await expect(page.getByText("Username is required")).toBeVisible();
  await expect(page.getByText("Password is required")).toBeVisible();
  await expect(page.getByLabel("Username")).toBeFocused();
  await page.getByLabel("Username").fill("admin");
  await page.getByLabel("Password").fill("wrong");
  await page.getByRole("button", { name: "Sign in" }).click();
  await expect(page.getByRole("alert")).toHaveText("Wrong username or password.");
  await expect(page).toHaveURL(/\/login/);
});

test("login shows the throttle message with and without a wait time", async ({ page }) => {
  test.skip(REAL, "would block logins of the real backend");
  const api = await installMockApi(page, { loggedIn: false });
  await page.goto("/login");
  await page.getByLabel("Username").fill(USER);
  await page.getByLabel("Password").fill(PASS);
  const button = page.getByRole("button", { name: "Sign in" });
  const before = await button.boundingBox();
  api.throttleLogin(841);
  await button.click();
  await expect(page.getByRole("alert")).toHaveText(
    "Too many failed sign-in attempts. Try again in 15 minutes.",
  );
  expect(await button.boundingBox()).toEqual(before);
  api.throttleLogin();
  await button.click();
  await expect(page.getByRole("alert")).toHaveText(
    "Too many failed sign-in attempts. Try again later.",
  );
});

test("the real backend blocks too many failed logins and sends the wait time", async ({ page }) => {
  test.skip(!REAL, "needs the real backend");
  await page.goto("/login");
  // An unknown username, so that the logins of the other tests are not blocked.
  await page.getByLabel("Username").fill(`ghost-${Date.now()}`);
  await page.getByLabel("Password").fill("wrong");
  const button = page.getByRole("button", { name: "Sign in" });
  for (let i = 0; i < 5; i++) {
    const response = page.waitForResponse(/AuthService\/Login$/);
    await button.click();
    expect((await response).status()).toBe(401);
    await expect(page.getByRole("alert")).toHaveText("Wrong username or password.");
  }
  await button.click();
  await expect(page.getByRole("alert")).toHaveText(
    "Too many failed sign-in attempts. Try again in 15 minutes.",
  );
});

test("an unreachable server has its own message and login works again without a reload", async ({
  page,
}) => {
  if (!REAL) await installMockApi(page, { loggedIn: false });
  await page.goto("/login");
  await page.getByLabel("Username").fill(USER);
  await page.getByLabel("Password").fill(PASS);
  await page.route(/AuthService\/Login$/, (route) => route.abort("connectionrefused"));
  await page.getByRole("button", { name: "Sign in" }).click();
  await expect(page.getByRole("alert")).toHaveText(
    "Cannot reach the server. Check your connection and try again.",
  );
  await page.unroute(/AuthService\/Login$/);
  await page.getByRole("button", { name: "Sign in" }).click();
  await expect(page).toHaveURL(/\/units$/);
});

test("a server that does not answer does not lock the login form", async ({ page }) => {
  if (!REAL) await installMockApi(page, { loggedIn: false });
  await page.clock.install();
  await page.goto("/login");
  await page.getByLabel("Username").fill(USER);
  await page.getByLabel("Password").fill(PASS);
  await page.route(/AuthService\/Login$/, () => {});
  await page.getByRole("button", { name: "Sign in" }).click();
  const busy = page.getByRole("button", { name: "Signing in..." });
  await expect(busy).toBeDisabled();
  await page.clock.fastForward(21_000);
  await expect(page.getByRole("alert")).toContainText("Cannot reach the server.");
  await expect(page.getByRole("button", { name: "Sign in" })).toBeEnabled();
});

for (const viewport of [
  { width: 640, height: 360 }, // 1280x720 at 200% zoom
  { width: 667, height: 375 }, // phone in landscape
]) {
  test(`a login error is in view at ${viewport.width}x${viewport.height}`, async ({ page }) => {
    test.skip(REAL, "uses mock credentials");
    await installMockApi(page, { loggedIn: false });
    await page.setViewportSize(viewport);
    await page.goto("/login");
    await page.getByLabel("Username").fill("admin");
    await page.getByLabel("Password").fill("wrong");
    await page.getByLabel("Password").press("Enter");
    await expect(page.getByRole("alert")).toBeInViewport({ ratio: 1 });
    await expect(page.getByLabel("Password")).toBeInViewport({ ratio: 1 });
  });
}

test("login works when the browser fills the form without events", async ({ page }) => {
  if (!REAL) await installMockApi(page, { loggedIn: false });
  await page.goto("/login");
  await expect(page.getByLabel("Username")).toBeFocused();
  await page.evaluate(
    ([user, pass]) => {
      document.querySelector<HTMLInputElement>("#username")!.value = user!;
      document.querySelector<HTMLInputElement>("#password")!.value = pass!;
    },
    [USER, PASS],
  );
  // The button is still marked as disabled, so skip the Playwright check for that.
  await page.getByRole("button", { name: "Sign in" }).click({ force: true });
  await expect(page).toHaveURL(/\/units$/);
});

test("login then logout", async ({ page }) => {
  if (!REAL) await installMockApi(page, { loggedIn: false });
  await signIn(page);
  await expect(page.getByRole("heading", { name: "Units", level: 1 })).toBeVisible();
  await expect(page.getByTestId("username")).toHaveText(USER);
  await page.getByRole("button", { name: /User menu/ }).click();
  await page.getByRole("menuitem", { name: "Log out" }).click();
  await expect(page).toHaveURL(/\/login/);
  await page.goto("/units");
  await expect(page).toHaveURL(/\/login\?next=%2Funits$|\/login$/);
});

test("an expired session sends the user back to login with a toast", async ({ page }) => {
  test.skip(REAL, "needs the mock API to expire the session");
  const api = await openSignedIn(page, "/units");
  await expect(page.getByTestId("unit-grid")).toBeVisible();
  api!.expireSession();
  await page.getByRole("link", { name: "Plans" }).click();
  await expect(page).toHaveURL(/\/login\?next=%2Fplans$/);
  await expect(page.getByText("Your session expired")).toBeVisible();
});

test("the admin badge shows for administrators only", async ({ page }) => {
  test.skip(REAL, "uses mock users");
  await page.setViewportSize({ width: 1280, height: 800 });
  await openSignedIn(page, "/units", { isAdmin: false });
  await expect(page.getByTestId("username")).toHaveText("viewer");
  await expect(page.getByTestId("admin-badge")).toHaveCount(0);
});
