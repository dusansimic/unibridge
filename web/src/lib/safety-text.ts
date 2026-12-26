// SPDX-License-Identifier: BSD-2-Clause
// The text of the safety changes that a create or an update needs a confirmation for.
import {
  SafetyChangeKind,
  type SafetyChange,
  type TargetSpec,
  type UnitSpec,
} from "@/gen/unibridge/admin/v1/admin_pb";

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
  /** Ports that lose their protection, and units whose next push does not wait. */
  warnings: string[];
  consequences: string;
  /** The confirm button uses the destructive style. */
  destructive: boolean;
}

const GROUPS: [SafetyChangeKind, string, string?][] = [
  [SafetyChangeKind.UPLINK, "Uplink"],
  [SafetyChangeKind.PROTECTED_PORTS, "Protected ports"],
  [SafetyChangeKind.PORT_MAP, "Port map"],
  [
    SafetyChangeKind.DEVICE,
    "Device",
    "The target can be another device now. If its MAC address is different, you must adopt it again.",
  ],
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

function listNumbers(list: number[]): string {
  if (list.length === 1) return String(list[0]);
  return `${list.slice(0, -1).join(", ")} and ${list[list.length - 1]}`;
}

function lostText(unit: number, lost: number[]): string {
  const one = lost.length === 1;
  return (
    `Unit ${unit}: ${one ? "port" : "ports"} ${listNumbers(lost)} ${one ? "is" : "are"} no longer protected. ` +
    `UniFi can change ${one ? "it" : "them"}. If ${one ? "this port" : "one of these ports"} carries the management network, you can lose access to the switch.`
  );
}

function lostDeviceText(lost: number[]): string {
  const one = lost.length === 1;
  return (
    `Device ${one ? "port" : "ports"} ${listNumbers(lost)} ${one ? "is" : "are"} no longer protected. ` +
    `If ${one ? "this port" : "one of these ports"} carries the management network, you can lose access to the switch.`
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

/** The device ports that no unit of the target may change, as the server finds them. */
function protectedDevicePorts(spec: TargetSpec): Set<number> {
  const out = new Set<number>();
  for (const u of spec.units) {
    if (!u.ports) continue; // an access point
    const { map, uplink, protected: list } = u.ports;
    for (const p of [uplink || 1, ...list]) out.add(map[p] ?? p);
  }
  return out;
}

/** The gate holds the first push of the unit. */
function holdsFirstPush(u: UnitSpec): boolean {
  return (u.gate?.enabled ?? true) && !(u.gate?.autoApprove ?? []).includes("first-push");
}

/** Changes after which the server handles the next push of a unit as a first push. */
const FIRST_PUSH_KINDS = new Set([
  SafetyChangeKind.UPLINK,
  SafetyChangeKind.PROTECTED_PORTS,
  SafetyChangeKind.PORT_MAP,
  SafetyChangeKind.DEVICE,
  SafetyChangeKind.IDENTITY,
]);

/** The units of `spec` whose next push is a first push after an update. */
function firstPushUnits(changes: SafetyChange[], spec: TargetSpec, before: TargetSpec) {
  const own = changes.filter((c) => FIRST_PUSH_KINDS.has(c.kind));
  return spec.units.filter(
    (u) =>
      !before.units.some((b) => b.index === u.index) ||
      own.some((c) => c.unitIndex === 0 || c.unitIndex === u.index),
  );
}

const capital = (s: string) => s.charAt(0).toUpperCase() + s.slice(1);

/**
 * The text for the changes that the server wants to be confirmed. `spec` is the refused request and
 * `before` the loaded target; without it the target is new.
 */
export function safetyText(
  changes: SafetyChange[],
  spec: TargetSpec,
  before?: TargetSpec,
): SafetyText {
  const create = !before;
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

  const destructive = changes.some(
    (c) => c.kind === SafetyChangeKind.GATE || c.kind === SafetyChangeKind.UNIT_REMOVED,
  );
  if (!before) {
    return {
      groups,
      warnings: [],
      consequences:
        "The safety gate does not hold the first config push. That push can change the switch without your approval.",
      destructive,
    };
  }

  const warnings: string[] = [];
  const named = new Set<number>(); // device ports that a warning has already
  for (const c of changes) {
    if (c.kind !== SafetyChangeKind.PROTECTED_PORTS) continue;
    const after = new Set(ports(c.after));
    const lost = ports(c.before).filter((p) => !after.has(p));
    if (lost.length === 0) continue;
    warnings.push(lostText(c.unitIndex, lost));
    const map = before.units.find((u) => u.index === c.unitIndex)?.ports?.map ?? {};
    for (const p of lost) named.add(map[p] ?? p);
  }
  // A new port map can move the protection to another device port.
  const still = protectedDevicePorts(spec);
  const lostDevice = [...protectedDevicePorts(before)]
    .filter((p) => !still.has(p) && !named.has(p))
    .sort((a, b) => a - b);
  if (lostDevice.length > 0) warnings.push(lostDeviceText(lostDevice));

  const first = firstPushUnits(changes, spec, before);
  const held = first.filter(holdsFirstPush);
  const open = first.filter((u) => !holdsFirstPush(u));
  const who = (units: UnitSpec[]) =>
    spec.units.length === 1
      ? "from the controller"
      : `of ${units.length === 1 ? "unit" : "units"} ${listNumbers(units.map((u) => u.index))}`;
  if (open.length > 0) {
    warnings.push(
      `The safety gate does not hold the next config push ${who(open)}. ` +
        "That push can change the switch without your approval.",
    );
  }
  // The notes of these groups say what happens to the adoption.
  const newDevice = changes.some(
    (c) => c.kind === SafetyChangeKind.IDENTITY || c.kind === SafetyChangeKind.DEVICE,
  );
  return {
    groups,
    warnings,
    consequences:
      "unibridge restarts the units of this target only." +
      (newDevice ? "" : " The adoption stays.") +
      (held.length > 0 ? ` The next config push ${who(held)} waits for your approval.` : ""),
    destructive: destructive || warnings.length > 0,
  };
}
