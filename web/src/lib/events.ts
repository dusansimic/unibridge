// SPDX-License-Identifier: BSD-2-Clause
import type { EventView } from "@/lib/types";

/** Merges history and live events by id (newest first). Live data wins on duplicates. */
export function mergeEvents(history: EventView[], live: EventView[], max = 500): EventView[] {
  const byId = new Map<number, EventView>();
  for (const e of history) byId.set(e.id, e);
  for (const e of live) byId.set(e.id, e);
  return [...byId.values()].sort((a, b) => b.id - a.id).slice(0, max);
}

export function filterEvents(events: EventView[], unitId: string, kind: string): EventView[] {
  return events.filter(
    (e) => (unitId === "" || e.unitId === unitId) && (kind === "" || e.kind === kind),
  );
}

export const KNOWN_KINDS = [
  "inform.state",
  "adopted",
  "forgotten",
  "health",
  "cfg.pending",
  "plan.held",
  "plan.applied",
  "plan.failed",
  "plan.superseded",
  "cmd.locate",
  "cmd.reboot",
  "upgrade.faked",
  "unhandled.key",
  "error",
  "config.imported",
  "config.created",
  "config.updated",
  "config.deleted",
  "controller.saved",
  "controller.deleted",
  "seed.applied",
  "seed.failed",
];

export type EventTone = "success" | "danger" | "warning" | "primary" | "muted";

const KIND_TONE: Record<string, EventTone> = {
  adopted: "success",
  "plan.applied": "success",
  error: "danger",
  "plan.failed": "danger",
  "cfg.pending": "warning",
  "plan.held": "warning",
  "unhandled.key": "warning",
  "inform.state": "primary",
  health: "primary",
  "cmd.locate": "primary",
  "cmd.reboot": "primary",
  forgotten: "muted",
  "plan.superseded": "muted",
  "upgrade.faked": "muted",
  "config.imported": "primary",
  "config.created": "success",
  "config.updated": "primary",
  "config.deleted": "warning",
  "controller.saved": "primary",
  "controller.deleted": "warning",
  "seed.applied": "success",
  "seed.failed": "danger",
};

/** Color group of an event kind. Unknown kinds are muted. */
export function eventTone(kind: string): EventTone {
  return Object.hasOwn(KIND_TONE, kind) ? KIND_TONE[kind]! : "muted";
}
