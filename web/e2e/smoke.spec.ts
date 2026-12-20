// SPDX-License-Identifier: BSD-2-Clause
import { expect, test } from "@playwright/test";

const schemes = ["light", "dark"] as const;
const viewports = [
  { name: "phone", width: 390, height: 844 },
  { name: "desktop", width: 1280, height: 800 },
] as const;

for (const scheme of schemes) {
  for (const vp of viewports) {
    test(`units page renders port strip (${scheme}, ${vp.name})`, async ({ browser }) => {
      const context = await browser.newContext({
        colorScheme: scheme,
        viewport: { width: vp.width, height: vp.height },
      });
      const page = await context.newPage();
      await page.goto("/units");

      await expect(page.getByRole("heading", { name: "Units", level: 1 })).toBeVisible();
      const strips = page.getByTestId("port-strip");
      await expect(strips.first()).toBeVisible();
      await expect(strips.first().getByTestId("port-1")).toBeVisible();
      await expect(page.locator("html")).toHaveClass(new RegExp(scheme));

      // No horizontal page overflow, even at phone width.
      const overflow = await page.evaluate(
        () => document.documentElement.scrollWidth - document.documentElement.clientWidth,
      );
      expect(overflow).toBeLessThanOrEqual(0);
      await context.close();
    });
  }
}

test("root redirects to /units and login page renders", async ({ page }) => {
  await page.goto("/");
  await expect(page).toHaveURL(/\/units$/);
  await page.goto("/login");
  await expect(page.getByRole("button", { name: "Sign in" })).toBeVisible();
});
