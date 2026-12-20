// SPDX-License-Identifier: BSD-2-Clause
import { expect, type Page } from "@playwright/test";
import { CREDENTIALS, installMockApi, type MockApi, type MockOptions } from "./mock-api";

/** True when tests run against a real backend instead of the mock API. */
export const REAL = !!process.env.UB_UI_BASE_URL && process.env.UB_UI_REAL === "1";

export const USER = REAL ? (process.env.UB_UI_USER ?? "admin") : CREDENTIALS.username;
export const PASS = REAL ? (process.env.UB_UI_PASS ?? "") : CREDENTIALS.password;

export async function signIn(page: Page) {
  await page.goto("/login");
  await page.getByLabel("Username").fill(USER);
  await page.getByLabel("Password").fill(PASS);
  await page.getByRole("button", { name: "Sign in" }).click();
  await expect(page).toHaveURL(/\/units$/);
}

/**
 * Opens `path` as a signed in user. With the mock API the session starts valid; against a real
 * backend the login form is used.
 */
export async function openSignedIn(
  page: Page,
  path: string,
  opts: MockOptions = {},
): Promise<MockApi | undefined> {
  if (REAL) {
    await signIn(page);
    if (path !== "/units") await page.goto(path);
    return undefined;
  }
  const api = await installMockApi(page, { loggedIn: true, ...opts });
  await page.goto(path);
  return api;
}

export async function noHorizontalOverflow(page: Page) {
  const overflow = await page.evaluate(
    () => document.documentElement.scrollWidth - document.documentElement.clientWidth,
  );
  expect(overflow).toBeLessThanOrEqual(0);
}
