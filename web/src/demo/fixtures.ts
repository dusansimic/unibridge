// SPDX-License-Identifier: BSD-2-Clause
// Demo data for the placeholder pages. Replaced by API queries later.
import type {
  ChangeView,
  EventView,
  PlanView,
  PortMembership,
  PortView,
  UnhandledKeyView,
  UnitView,
  UserView,
} from "@/lib/types";

const NOW = Date.now();
const ago = (seconds: number) => new Date(NOW - seconds * 1000);

function port(
  index: number,
  over: Partial<PortView> & Pick<PortView, "linkUp" | "speedMbps">,
): PortView {
  return {
    index,
    enabled: true,
    isUplink: false,
    isProtected: false,
    pvid: 1,
    label: `Port ${index}`,
    ...over,
  };
}

const us8Ports: PortView[] = [
  port(1, {
    linkUp: true,
    speedMbps: 1000,
    isUplink: true,
    isProtected: true,
    label: "Uplink",
  }),
  port(2, { linkUp: true, speedMbps: 1000, pvid: 10, label: "NAS" }),
  port(3, { linkUp: true, speedMbps: 100, pvid: 10, label: "Printer" }),
  port(4, { linkUp: false, speedMbps: 0, pvid: 20, label: "Spare" }),
  port(5, { linkUp: true, speedMbps: 1000, pvid: 20, label: "Access point" }),
  port(6, { linkUp: false, speedMbps: 0, enabled: false, label: "Disabled" }),
  port(7, { linkUp: false, speedMbps: 0 }),
  port(8, { linkUp: true, speedMbps: 1000, pvid: 30, label: "Camera" }),
];

const us8Membership: PortMembership[] = [
  { index: 1, pvid: 1, untagged: [1], tagged: [10, 20, 30] },
  { index: 2, pvid: 10, untagged: [10], tagged: [] },
  { index: 3, pvid: 10, untagged: [10], tagged: [20] },
  { index: 4, pvid: 20, untagged: [20], tagged: [] },
  { index: 5, pvid: 20, untagged: [20], tagged: [30] },
  { index: 6, pvid: 1, untagged: [1], tagged: [] },
  { index: 7, pvid: 1, untagged: [1], tagged: [] },
  { index: 8, pvid: 30, untagged: [30], tagged: [] },
];

const baseCaps = {
  vlan_8021q: true,
  vlan_max: 32,
  vlan_id_max: 4094,
  pvid: true,
  port_enable: true,
  port_speed: true,
  mirror: true,
  lag_static: true,
  lacp: false,
  igmp_global: true,
  fdb: false,
  byte_counters: true,
  mgmt_vlan: true,
  port_names: false,
  port_no_vlan: false,
  port_tagged_only: false,
  lag_vlans: true,
};

export const vlans = [
  { id: 1, name: "Default" },
  { id: 10, name: "Servers" },
  { id: 20, name: "Clients" },
  { id: 30, name: "Cameras" },
];

export const us8Unit: UnitView = {
  id: "office-sw/0",
  name: "Office switch",
  target: "office-sw",
  driver: "tplink-ess",
  model: "US8",
  modelDisplay: "UniFi Switch 8",
  mac: "f2:3a:5e:01:c4:9d",
  serial: "F23A5E01C49D",
  health: "healthy",
  informState: "connected",
  adopted: true,
  firstPushDone: false,
  lastInform: ago(8),
  lastCollect: ago(12),
  lastError: "",
  heldPlanId: 41,
  kind: "switch",
  ports: us8Ports,
  vlans,
  membership: us8Membership,
  capabilities: baseCaps,
};

const miniPorts: PortView[] = [
  port(1, {
    linkUp: true,
    speedMbps: 1000,
    isUplink: true,
    isProtected: true,
    label: "Uplink",
  }),
  port(2, { linkUp: true, speedMbps: 100, label: "TV" }),
  port(3, { linkUp: false, speedMbps: 0 }),
  port(4, { linkUp: true, speedMbps: 1000, label: "Desktop" }),
  port(5, { linkUp: false, speedMbps: 0, enabled: false, label: "Disabled" }),
];

export const usminiUnit: UnitView = {
  id: "lab-sw/0",
  name: "Lab mini switch",
  target: "lab-sw",
  driver: "sim",
  model: "USMINI",
  modelDisplay: "UniFi Switch Flex Mini",
  mac: "f2:3a:5e:07:11:20",
  serial: "F23A5E071120",
  health: "unhealthy",
  informState: "paused",
  adopted: true,
  firstPushDone: true,
  lastInform: ago(640),
  lastCollect: ago(95),
  lastError: "collect: dial tcp 10.0.99.12:80: i/o timeout",
  heldPlanId: 0,
  kind: "switch",
  ports: miniPorts,
  vlans: vlans.slice(0, 2),
  membership: miniPorts.map((p) => ({
    index: p.index,
    pvid: 1,
    untagged: [1],
    tagged: p.isUplink ? [10] : [],
  })),
  capabilities: { ...baseCaps, igmp_global: false },
};

export const units: UnitView[] = [us8Unit, usminiUnit];

export const heldPlanChanges: ChangeView[] = [
  {
    kind: "PORT_PVID",
    port: 3,
    vlan: 10,
    field: "pvid",
    oldValue: "1",
    newValue: "10",
    tags: [],
  },
  {
    kind: "PORT_MEMBERSHIP",
    port: 3,
    vlan: 20,
    field: "tagged",
    oldValue: "-",
    newValue: "20",
    tags: [],
  },
  {
    kind: "PORT_MEMBERSHIP",
    port: 1,
    vlan: 1,
    field: "untagged",
    oldValue: "1",
    newValue: "-",
    tags: ["protected-port"],
  },
  {
    kind: "VLAN_DELETE",
    port: 0,
    vlan: 30,
    field: "vlan",
    oldValue: "30 (Cameras)",
    newValue: "-",
    tags: ["vlan-in-use"],
  },
];

export const heldPlan: PlanView = {
  id: 41,
  unitId: us8Unit.id,
  cfgversion: "a1f09c3e7b2d4488",
  status: "held",
  changes: heldPlanChanges,
  gateReasons: ["first-push", "vlan-removal"],
  createdAt: ago(210),
};

export const plans: PlanView[] = [
  heldPlan,
  {
    id: 40,
    unitId: us8Unit.id,
    cfgversion: "77c2e1d0aa91b563",
    status: "applied",
    changes: heldPlanChanges.slice(0, 1),
    gateReasons: [],
    createdAt: ago(86_400),
    decidedBy: "admin",
    decidedAt: ago(86_300),
  },
  {
    id: 39,
    unitId: usminiUnit.id,
    cfgversion: "5be40f7712cc0a19",
    status: "failed",
    changes: heldPlanChanges.slice(1, 2),
    gateReasons: ["wide-change"],
    createdAt: ago(172_800),
    decidedBy: "admin",
    decidedAt: ago(172_000),
  },
  {
    id: 38,
    unitId: us8Unit.id,
    cfgversion: "0d9a88f3be11c240",
    status: "superseded",
    changes: heldPlanChanges.slice(0, 2),
    gateReasons: ["mgmt-path"],
    createdAt: ago(259_200),
  },
  {
    id: 37,
    unitId: us8Unit.id,
    cfgversion: "3c6a1f8e902b7d55",
    status: "auto-applied",
    changes: heldPlanChanges.slice(1, 2),
    gateReasons: [],
    createdAt: ago(345_600),
    decidedBy: "auto",
    decidedAt: ago(345_599),
  },
];

const eventTemplates: { kind: string; message: string; unit: string }[] = [
  {
    kind: "inform.state",
    message: "Inform state changed to connected",
    unit: us8Unit.id,
  },
  { kind: "adopted", message: "Adopted by controller", unit: us8Unit.id },
  {
    kind: "cfg.pending",
    message: "Config push received (cfgversion a1f09c3e)",
    unit: us8Unit.id,
  },
  {
    kind: "plan.held",
    message: "Plan 41 held: first-push, vlan-removal",
    unit: us8Unit.id,
  },
  {
    kind: "health",
    message: "Unit unhealthy after 3 failed collects",
    unit: usminiUnit.id,
  },
  {
    kind: "plan.applied",
    message: "Plan 40 applied by admin",
    unit: us8Unit.id,
  },
  {
    kind: "unhandled.key",
    message: "Unhandled key: mgmt_network_guest",
    unit: us8Unit.id,
  },
  {
    kind: "plan.failed",
    message: "Plan 39 failed: port 2 refused",
    unit: usminiUnit.id,
  },
  { kind: "cmd.locate", message: "Locate requested", unit: us8Unit.id },
  {
    kind: "upgrade.faked",
    message: "Firmware upgrade accepted (no-op)",
    unit: us8Unit.id,
  },
];

export const events: EventView[] = Array.from({ length: 20 }, (_, i) => {
  const t = eventTemplates[i % eventTemplates.length]!;
  return {
    id: 120 - i,
    unitId: t.unit,
    kind: t.kind,
    message: t.message,
    at: ago(30 + i * 410),
  };
});

export const unhandledKeys: UnhandledKeyView[] = [
  {
    unitId: us8Unit.id,
    key: "mgmt_network_guest",
    firstSeen: ago(90_000),
    lastSeen: ago(300),
    count: 14,
  },
  {
    unitId: us8Unit.id,
    key: "radius_profile",
    firstSeen: ago(80_000),
    lastSeen: ago(3_000),
    count: 3,
  },
  {
    unitId: usminiUnit.id,
    key: "stp_priority",
    firstSeen: ago(40_000),
    lastSeen: ago(900),
    count: 7,
  },
];

export const users: UserView[] = [
  { id: "1", username: "admin", isAdmin: true, createdAt: ago(900_000) },
  { id: "2", username: "viewer", isAdmin: false, createdAt: ago(604_800) },
];

export function findUnit(id: string): UnitView | undefined {
  return units.find((u) => u.id === id);
}

export function findPlan(id: number): PlanView | undefined {
  return plans.find((p) => p.id === id);
}
