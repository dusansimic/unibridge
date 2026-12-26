// SPDX-License-Identifier: BSD-2-Clause
// The logic of the seed page: what a plan writes, what a result says.
import { Code, ConnectError } from "@connectrpc/connect";
import { errorMessage } from "@/lib/errors";
import type { SeedPlanView, SeedWriteStatus, SeedWriteView } from "@/lib/types";

export function plural(n: number, word: string): string {
  return `${n} ${word}${n === 1 ? "" : "s"}`;
}

/** The writes of new networks and of ports. A network write has no port. */
export function splitWrites(writes: SeedWriteView[]) {
  return {
    networks: writes.filter((w) => w.port === 0),
    ports: writes.filter((w) => w.port !== 0),
  };
}

/** "1 new network and 3 ports". */
export function writeCounts(writes: SeedWriteView[]): string {
  const { networks, ports } = splitWrites(writes);
  return `${plural(networks.length, "new network")} and ${plural(ports.length, "port")}`;
}

/** The new list of selected VLANs, sorted. */
export function selectVlan(selected: number[], vlan: number, on: boolean): number[] {
  const rest = selected.filter((v) => v !== vlan);
  return on ? [...rest, vlan].sort((a, b) => a - b) : rest;
}

/**
 * True when the plan is for this unit and creates exactly the selected networks. ApplySeed gets the
 * selection, so it must be the same as what the page shows.
 */
export function planMatches(plan: SeedPlanView, unitId: string, createVlans: number[]): boolean {
  const created = splitWrites(plan.writes)
    .networks.map((w) => w.vlan)
    .sort((a, b) => a - b);
  return plan.unitId === unitId && created.join() === createVlans.join();
}

export function writeTitle(w: SeedWriteView): string {
  return w.port === 0 ? `New network for VLAN ${w.vlan}` : `Port ${w.port}`;
}

/** The text of a field value; an empty one is not set. */
export function fieldValue(value: string): string {
  return value === "" ? "not set" : value;
}

/** All fields of a write in one line. */
export function writeSummary(w: SeedWriteView): string {
  return w.fields
    .map((f) =>
      // A new network has no value before.
      w.port === 0 && f.before === ""
        ? `${f.name}: ${fieldValue(f.after)}`
        : `${f.name}: ${fieldValue(f.before)} → ${fieldValue(f.after)}`,
    )
    .join("; ");
}

const STATUS_ORDER: [SeedWriteStatus, string][] = [
  ["done", "done"],
  ["failed", "failed"],
  ["unknown", "unknown"],
  ["skipped", "not sent"],
  ["planned", "without a result"],
];

/** "2 done, 1 failed, 3 not sent". */
export function statusSummary(writes: SeedWriteView[]): string {
  return STATUS_ORDER.flatMap(([status, word]) => {
    const n = writes.filter((w) => w.status === status).length;
    return n === 0 ? [] : [`${n} ${word}`];
  }).join(", ");
}

/**
 * What a failed ApplySeed means.
 * - stale: the server refused the plan because it is out of date. Nothing was written.
 * - refused: the server refused the request. Nothing was written.
 * - unsure: there is no answer that tells. The writes can be done or not.
 */
export interface ApplyFailure {
  kind: "stale" | "refused" | "unsure";
  message: string;
}

// Codes that the server only sends before the first write.
const REFUSED = new Set([
  Code.FailedPrecondition,
  Code.InvalidArgument,
  Code.NotFound,
  Code.PermissionDenied,
  Code.Unauthenticated,
  Code.Unimplemented,
]);

export function applyFailure(err: unknown): ApplyFailure {
  const { code } = ConnectError.from(err);
  const kind = code === Code.Aborted ? "stale" : REFUSED.has(code) ? "refused" : "unsure";
  return { kind, message: errorMessage(err) };
}
