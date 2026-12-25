// SPDX-License-Identifier: BSD-2-Clause
import { expect, test, type Locator } from "@playwright/test";
import { REAL } from "./helpers";
import { installMockApi, type MockApi } from "./mock-api";

test.skip(REAL, "uses mock data");

type Unit = MockApi["state"]["units"][number];

/** A copy of `unit` with `count` ports and its own markers. */
function withPorts(unit: Unit, name: string, count: number, uplink: number, locked: number[]) {
  const u = structuredClone(unit) as Unit & {
    switchInfo: { portCount: number; ports: object[] };
    snapshot: { ports: object[]; config: { ports: object[] } };
  };
  const resize = (list: object[]) =>
    Array.from({ length: count }, (_, i) => ({ ...list[i % list.length], index: i + 1 }));
  u.switchInfo.portCount = count;
  u.switchInfo.ports = resize(u.switchInfo.ports);
  u.snapshot.ports = resize(u.snapshot.ports);
  u.snapshot.config.ports = resize(u.snapshot.config.ports);
  return {
    ...u,
    id: `${name}/0`,
    name,
    portMap: { uplink, protected: locked, profilePortCount: count },
  };
}

/** Measures the strip. A problem is a marker that is too near a port, or outside the strip. */
function measure(strip: Locator) {
  return strip.evaluate((el) => {
    // The ring of a selected port is 3 px wide and is not part of the element box.
    const ring = 3;
    const outer = el.getBoundingClientRect();
    const ports = [...el.querySelectorAll("[data-testid^=port-]")];
    const problems: string[] = [];
    let markers = 0;
    for (const owner of ports) {
      for (const svg of owner.querySelectorAll("svg")) {
        markers++;
        const m = svg.getBoundingClientRect();
        const name = `marker ${svg.getAttribute("class")} of ${owner.getAttribute("data-testid")}`;
        if (
          m.left < outer.left ||
          m.right > outer.right ||
          m.top < outer.top ||
          m.bottom > outer.bottom
        ) {
          problems.push(`${name} is outside the strip`);
        }
        for (const port of ports) {
          const p = port.getBoundingClientRect();
          if (
            m.left < p.right + ring &&
            m.right > p.left - ring &&
            m.top < p.bottom + ring &&
            m.bottom > p.top - ring
          ) {
            problems.push(`${name} touches ${port.getAttribute("data-testid")}`);
          }
        }
      }
    }
    const lines = new Set(ports.map((p) => p.getBoundingClientRect().top)).size;
    return { problems, markers, lines };
  });
}

for (const scheme of ["light", "dark"] as const) {
  for (const width of [390, 1280]) {
    test.describe(`${scheme}, ${width}px`, () => {
      test.use({ colorScheme: scheme, viewport: { width, height: 844 } });

      test("port markers do not touch a port", async ({ page }) => {
        const api = await installMockApi(page, { loggedIn: true });
        const unit = api.state.units[0]!;
        const all = Array.from({ length: 24 }, (_, i) => i + 1);
        api.state.units = [
          withPorts(unit, "one", 8, 1, [1]),
          withPorts(unit, "neighbours", 8, 1, [1, 2, 8]),
          withPorts(unit, "every", 24, 24, all),
        ];

        await page.goto("/units");
        const strips = page.getByTestId("port-strip");
        await expect(strips).toHaveCount(3);
        for (const [i, markers] of [2, 4, 25].entries()) {
          const got = await measure(strips.nth(i));
          expect(got).toMatchObject({ problems: [], markers });
          // The 24 ports must wrap, so that markers between two lines are measured.
          if (markers === 25) expect(got.lines).toBeGreaterThan(1);
        }

        for (const [name, markers] of [
          ["one", 2],
          ["neighbours", 4],
          ["every", 25],
        ] as const) {
          await page.goto(`/units/${name}%2F0`);
          const got = await measure(page.getByTestId("port-strip"));
          expect(got).toMatchObject({ problems: [], markers });
          if (markers === 25 && width === 390) expect(got.lines).toBeGreaterThan(1);
        }
      });
    });
  }
}
