// SPDX-License-Identifier: BSD-2-Clause
import { describe, expect, it } from "vitest";
import { us8Unit } from "@/demo/fixtures";
import { summarizeUnits } from "@/lib/summary";
import type { UnitView } from "@/lib/types";

describe("summarizeUnits", () => {
  it("counts online, held, unhealthy units and ports that are up", () => {
    const a: UnitView = { ...us8Unit, informState: "connected", health: "healthy", heldPlanId: 0 };
    const b: UnitView = { ...us8Unit, informState: "pending", health: "unhealthy", heldPlanId: 3 };
    const s = summarizeUnits([a, b]);
    const up = us8Unit.ports.filter((p) => p.enabled && p.linkUp).length;
    expect(s).toEqual({
      total: 2,
      online: 1,
      heldPlans: 1,
      portsUp: up * 2,
      portsTotal: us8Unit.ports.length * 2,
      unhealthy: 1,
    });
  });
  it("handles no units", () => {
    expect(summarizeUnits([]).total).toBe(0);
  });
});
