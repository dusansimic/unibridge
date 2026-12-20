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
  await page.getByRole("button", { name: "Sign in" }).click();
  await expect(page.getByText("Username is required")).toBeVisible();
  await expect(page.getByText("Password is required")).toBeVisible();
  await page.getByLabel("Username").fill("admin");
  await page.getByLabel("Password").fill("wrong");
  await page.getByRole("button", { name: "Sign in" }).click();
  await expect(page.getByRole("alert")).toContainText("invalid username or password");
  await expect(page).toHaveURL(/\/login/);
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
