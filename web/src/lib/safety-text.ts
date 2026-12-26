// SPDX-License-Identifier: BSD-2-Clause
// The text of the safety changes that a create or an update needs a confirmation for.
import { SafetyChangeKind, type SafetyChange } from "@/gen/unibridge/admin/v1/admin_pb";

export interface SafetyGroup {
  kind: SafetyChangeKind;
  title: string;
  /** What this kind of change means. */
  note?: string;
  /** One line for each change, for example "Unit 1: protected ports 1, 3 → 1". */
  lines: string[];
}

export interface SafetyText {
  groups: SafetyGroup[];
  /** One warning for each unit where a port loses its protection. */
  lostProtection: string[];
  consequences: string;
  /** The confirm button uses the destructive style. */
  destructive: boolean;
}

const GROUPS: [SafetyChangeKind, string, string?][] = [
  [SafetyChangeKind.UPLINK, "Uplink"],
  [SafetyChangeKind.PROTECTED_PORTS, "Protected ports"],
  [SafetyChangeKind.PORT_MAP, "Port map"],
  [SafetyChangeKind.DEVICE, "Device", "The target can be another device now."],
  [
    SafetyChangeKind.IDENTITY,
    "Identity",
    "The controller can see a new device. Then you must adopt it again.",
  ],
  [SafetyChangeKind.GATE, "Safety gate", "The safety gate holds fewer changes."],
  [
    SafetyChangeKind.UNIT_REMOVED,
    "Removed units",
    "unibridge stops the unit. The controller shows it as disconnected until you forget it there. A held plan of this unit is dropped.",
  ],
];

const value = (s: string) => (s === "" ? "(not set)" : s);
const arrow = (before: string, after: string) => `${value(before)} → ${value(after)}`;

function ports(text: string): number[] {
  return text
    .split(",")
    .map((p) => Number(p.trim()))
    .filter((p) => p > 0);
}

function listPorts(list: number[]): string {
  if (list.length === 1) return String(list[0]);
  return `${list.slice(0, -1).join(", ")} and ${list[list.length - 1]}`;
}

function lostText(unit: number, lost: number[]): string {
  const one = lost.length === 1;
  return (
    `Unit ${unit}: ${one ? "port" : "ports"} ${listPorts(lost)} ${one ? "is" : "are"} no longer protected. ` +
    `UniFi can change ${one ? "it" : "them"}. If ${one ? "this port" : "one of these ports"} carries the management network, you can lose access to the switch.`
  );
}

/** A new target has no old value: only the value that loosens the gate is shown. */
function line(c: SafetyChange, create: boolean): string {
  const who = c.unitIndex === 0 ? "" : `Unit ${c.unitIndex}`;
  const unit = (text: string) => (who ? `${who}: ${text}` : text);
  switch (c.kind) {
    case SafetyChangeKind.UPLINK:
      return unit(`uplink port ${arrow(c.before, c.after)}`);
    case SafetyChangeKind.PROTECTED_PORTS:
      return unit(`protected ports ${arrow(c.before, c.after)}`);
    case SafetyChangeKind.PORT_MAP:
      return unit(`port map ${arrow(c.before, c.after)}`);
    case SafetyChangeKind.UNIT_REMOVED:
      return unit(c.before ? `removed (${c.before})` : "removed");
    case SafetyChangeKind.GATE:
      if (c.field === "gate.enabled") {
        // A new unit has no old value.
        if (c.before === "") return unit(create ? "safety gate off" : "new unit, safety gate off");
        return unit("safety gate on → off");
      }
      if (c.field === "gate.max_ports") {
        return unit(`max ports ${arrow(c.before, c.after)}`);
      }
      if (create) return unit(`auto approve ${c.after}`);
      return unit(`auto approve ${c.before || "(none)"} → ${c.after || "(none)"}`);
    default: {
      const label = fieldLabel(c.field);
      // A secret has no values here.
      if (c.before === "" && c.after === "") return unit(`${label} changed`);
      return unit(`${label} ${arrow(c.before, c.after)}`);
    }
  }
}

function fieldLabel(field: string): string {
  if (field.startsWith("secret_options.")) return `secret option ${field.slice(15)}`;
  if (field.startsWith("options.")) return `option ${field.slice(8)}`;
  if (field === "mac") return "MAC address";
  if (field === "spec") return "stored config";
  return field;
}

const capital = (s: string) => s.charAt(0).toUpperCase() + s.slice(1);

export function safetyText(changes: SafetyChange[], create = false): SafetyText {
  const groups: SafetyGroup[] = [];
  for (const [kind, title, note] of GROUPS) {
    const own = changes.filter((c) => c.kind === kind);
    if (own.length > 0) {
      groups.push({
        kind,
        title,
        note: create ? undefined : note,
        lines: own.map((c) => capital(line(c, create))),
      });
    }
  }
  // A kind that this UI does not know must not be hidden.
  const known = new Set(GROUPS.map(([kind]) => kind));
  const other = changes.filter((c) => !known.has(c.kind));
  if (other.length > 0) {
    groups.push({
      kind: SafetyChangeKind.UNSPECIFIED,
      title: "Other",
      lines: other.map((c) => capital(line(c, create))),
    });
  }

  const lostProtection: string[] = [];
  for (const c of changes) {
    if (c.kind !== SafetyChangeKind.PROTECTED_PORTS) continue;
    const after = new Set(ports(c.after));
    const lost = ports(c.before).filter((p) => !after.has(p));
    if (lost.length > 0) lostProtection.push(lostText(c.unitIndex, lost));
  }

  const holdsNextPush = changes.some(
    (c) => c.kind !== SafetyChangeKind.GATE && c.kind !== SafetyChangeKind.UNIT_REMOVED,
  );
  // The note of the identity group says what happens to the adoption.
  const newDevice = changes.some((c) => c.kind === SafetyChangeKind.IDENTITY);
  return {
    groups,
    lostProtection,
    consequences: create
      ? "The safety gate does not hold the first config push. That push can change the switch without your approval."
      : "unibridge restarts the units of this target only." +
        (newDevice ? "" : " The adoption stays.") +
        (holdsNextPush ? " The next config push from the controller waits for your approval." : ""),
    destructive:
      lostProtection.length > 0 ||
      changes.some(
        (c) => c.kind === SafetyChangeKind.GATE || c.kind === SafetyChangeKind.UNIT_REMOVED,
      ),
  };
}
