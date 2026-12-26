// SPDX-License-Identifier: BSD-2-Clause
import { expect, test } from "@playwright/test";
import { noHorizontalOverflow, openSignedIn, REAL } from "./helpers";

const schemes = ["light", "dark"] as const;
const viewports = [
  { name: "phone", width: 390, height: 844 },
  { name: "desktop", width: 1280, height: 800 },
] as const;
const paths = ["/units", "/plans", "/events", "/unhandled", "/users"];

for (const scheme of schemes) {
  for (const vp of viewports) {
    test(`pages render without horizontal overflow (${scheme}, ${vp.name})`, async ({
      browser,
    }) => {
      const context = await browser.newContext({
        colorScheme: scheme,
        viewport: { width: vp.width, height: vp.height },
      });
      const page = await context.newPage();
      await openSignedIn(page, "/units");
      await expect(page.locator("html")).toHaveClass(new RegExp(scheme));
      for (const p of paths) {
        await page.goto(p);
        await expect(page.getByRole("heading", { level: 1 })).toBeVisible();
        await noHorizontalOverflow(page);
      }
      if (!REAL) {
        await page.goto("/units/lab-8%2F0");
        await expect(page.getByTestId("port-strip")).toBeVisible();
        await noHorizontalOverflow(page);
        await page.goto("/units/lab-ap%2F1");
        await expect(page.getByTestId("wlan-table")).toBeVisible();
        await noHorizontalOverflow(page);
        await page.goto("/plans/42");
        await expect(page.getByTestId("plan-diff-row").first()).toBeVisible();
        await noHorizontalOverflow(page);
      }
      await context.close();
    });
  }
}

test("login page in both schemes", async ({ browser }) => {
  for (const scheme of schemes) {
    const context = await browser.newContext({ colorScheme: scheme });
    const page = await context.newPage();
    await page.goto("/login");
    await expect(page.locator("html")).toHaveClass(new RegExp(scheme));
    await expect(page.getByRole("button", { name: "Sign in" })).toBeVisible();
    await context.close();
  }
});
