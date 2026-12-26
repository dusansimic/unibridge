// SPDX-License-Identifier: BSD-2-Clause
import type { UnitView } from "@/lib/types";

export interface UnitsSummary {
  total: number;
  /** Units that are connected to the controller. */
  online: number;
  /** Units with a plan that waits for approval. */
  heldPlans: number;
  /** Units with switch ports; access points have none. */
  switches: number;
  portsUp: number;
  portsTotal: number;
  unhealthy: number;
}

export function summarizeUnits(units: UnitView[]): UnitsSummary {
  const s: UnitsSummary = {
    total: units.length,
    online: 0,
    heldPlans: 0,
    switches: 0,
    portsUp: 0,
    portsTotal: 0,
    unhealthy: 0,
  };
  for (const u of units) {
    if (u.informState === "connected") s.online++;
    if (u.heldPlanId > 0) s.heldPlans++;
    if (u.health === "unhealthy") s.unhealthy++;
    if (u.kind !== "switch") continue;
    s.switches++;
    for (const p of u.ports) {
      s.portsTotal++;
      if (p.enabled && p.linkUp) s.portsUp++;
    }
  }
  return s;
}
