// SPDX-License-Identifier: BSD-2-Clause
// View-model types used by presentational components. They are independent of the
// generated protobuf types; pages map API messages to these shapes.

export interface PortView {
  index: number;
  linkUp: boolean;
  speedMbps: number;
  enabled: boolean;
  isUplink: boolean;
  isProtected: boolean;
  /** 0: the port has no PVID. */
  pvid: number;
  label: string;
}

export type ChangeKind =
  | "VLAN_CREATE"
  | "VLAN_DELETE"
  | "PORT_PVID"
  | "PORT_MEMBERSHIP"
  | "PORT_ENABLE"
  | "PORT_SPEED"
  | "MIRROR"
  | "LAG"
  | "SYSTEM_MGMT_VLAN"
  | "SYSTEM_OTHER"
  | "PORT_NAME";

export interface ChangeView {
  kind: ChangeKind;
  /** Device port index; 0 for changes that do not belong to a port. */
  port: number;
  vlan: number;
  field: string;
  oldValue: string;
  newValue: string;
  tags: string[];
  /** Position in the plan change list; links a change to its apply result. */
  index?: number;
}

/** Why a plan was held. The backend may add reasons; unknown ones are shown as raw ids. */
export type GateRule = string;

export type PlanStatus = "held" | "applied" | "failed" | "superseded" | "auto-applied";
export type UnitHealth = "healthy" | "unhealthy" | "starting";
export type InformState = "pending" | "adopting" | "connected" | "paused";

export interface PlanView {
  id: number;
  unitId: string;
  cfgversion: string;
  status: PlanStatus;
  changes: ChangeView[];
  gateReasons: GateRule[];
  createdAt: Date;
  decidedBy?: string;
  decidedAt?: Date;
  commitErrors?: CommitErrorView[];
  results?: ChangeResultView[];
}

export interface CommitErrorView {
  key: string;
  message: string;
}

export interface ChangeResultView {
  changeIndex: number;
  ok: boolean;
  error: string;
}

export interface EventView {
  id: number;
  unitId: string;
  kind: string;
  message: string;
  at: Date;
}

export interface VlanView {
  id: number;
  name: string;
}

export interface PortMembership {
  index: number;
  pvid: number;
  untagged: number[];
  tagged: number[];
}

export interface UnitView {
  id: string;
  name: string;
  target: string;
  driver: string;
  model: string;
  modelDisplay: string;
  mac: string;
  serial: string;
  health: UnitHealth;
  informState: InformState;
  adopted: boolean;
  lastInform: Date | null;
  lastCollect: Date | null;
  lastError: string;
  heldPlanId: number;
  ports: PortView[];
  vlans: VlanView[];
  membership: PortMembership[];
  capabilities: Record<string, boolean | number>;
  /** Per-port counters and membership. Absent in demo fixtures. */
  portStats?: PortStatsView[];
  controllerUrl?: string;
  portMap?: { uplink: number; protected: number[]; profilePortCount: number };
  snapshotAt?: Date | null;
}

export interface PortStatsView {
  index: number;
  name: string;
  linkUp: boolean;
  speedMbps: number;
  fullDuplex: boolean;
  enabled: boolean;
  pvid: number;
  untagged: number[];
  tagged: number[];
  rxPackets: number;
  txPackets: number;
  rxBytes: number;
  txBytes: number;
  rxErrors: number;
  txErrors: number;
}

export interface UnhandledKeyView {
  unitId: string;
  key: string;
  firstSeen: Date;
  lastSeen: Date;
  count: number;
}

export interface UserView {
  id: string;
  username: string;
  isAdmin: boolean;
  createdAt: Date | null;
}

export interface SessionView {
  id: string;
  userId: string;
  username: string;
  createdAt: Date | null;
  lastSeenAt: Date | null;
  expiresAt: Date | null;
  userAgent: string;
  ip: string;
  current: boolean;
}

export interface TargetUnitView {
  index: number;
  model: string;
  /** A wireless access point: it has no ports settings. */
  accessPoint: boolean;
  uplink: number;
  protected: number[];
  gateEnabled: boolean;
  maxPorts: number;
}

export interface TargetView {
  name: string;
  driver: string;
  address: string;
  units: TargetUnitView[];
  etag: string;
  updatedAt: Date | null;
  updatedBy: string;
  /** Why the target cannot start; empty when it is fine. */
  problem: string;
}

export interface DriverOptionView {
  name: string;
  description: string;
}

export interface ModelOptionView {
  model: string;
  display: string;
  portCount: number;
  /** A wireless access point: such a unit has no ports settings. */
  accessPoint: boolean;
}

export interface ConfigOptionsView {
  drivers: DriverOptionView[];
  models: ModelOptionView[];
  gateRules: GateRule[];
}

/** The connection to the API of the UniFi Network application. */
export interface ControllerView {
  url: string;
  site: string;
  /** Pinned certificate; empty when the system CAs check it. */
  fingerprint: string;
  /** Name of the environment variable of the key; empty for a stored key. */
  keyEnv: string;
  keyStored: boolean;
  etag: string;
  updatedBy: string;
  updatedAt: Date | null;
  /** Why the connection cannot be used; empty when it is fine. */
  problem: string;
}
