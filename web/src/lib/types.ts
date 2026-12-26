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
  | "PORT_NAME"
  | "WLAN_CREATE"
  | "WLAN_DELETE"
  | "WLAN_SSID"
  | "WLAN_SECURITY"
  | "WLAN_PASSPHRASE"
  | "WLAN_VLAN"
  | "WLAN_OPTION"
  | "RADIO_ENABLE"
  | "RADIO_CHANNEL"
  | "RADIO_WIDTH"
  | "RADIO_TX_POWER"
  | "WIFI_COUNTRY"
  /** A kind that this UI does not know, for example from a newer server. */
  | "UNKNOWN";

export interface ChangeView {
  kind: ChangeKind;
  /** Device port index; 0 for changes that do not belong to a port. */
  port: number;
  /** Device radio number; 0 or absent for changes that do not belong to a radio. */
  radio?: number;
  /** WLAN id of a WLAN change. */
  wlan?: string;
  /** The number of the kind, for UNKNOWN. */
  kindNumber?: number;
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

export type UnitKindView = "switch" | "wireless";

export interface RadioView {
  /** Device radio number; the first radio is 1. */
  index: number;
  /** Name on the device; "" when not known. */
  name: string;
  /** "2.4 GHz", "5 GHz", "6 GHz", or "" when not known. */
  band: string;
  /** null when the radio has no state yet. */
  up: boolean | null;
  /** State values; 0 means not known. */
  channel: number;
  widthMhz: number;
  txPowerDbm: number;
  noiseDbm: number;
  utilization: number | null;
  /** The config leaves the channel or the TX power to the device. */
  channelAuto: boolean;
  txPowerAuto: boolean;
}

export type WlanSecurityView = "open" | "wpa2" | "wpa2-wpa3" | "wpa3" | "unknown";

export interface WlanRadioView {
  radio: number;
  band: string;
  /** null when the device reports no state for the WLAN on this radio. */
  up: boolean | null;
  rxBytes: number;
  txBytes: number;
  clients: number;
}

/** One WLAN with equal settings on one or more radios. It never has a password. */
export interface WlanView {
  key: string;
  /** Empty: unibridge did not make this WLAN, and its settings are not known. */
  id: string;
  ssid: string;
  security: WlanSecurityView;
  /** 0 means untagged, null not known. */
  vlan: number | null;
  hidden: boolean;
  clientIsolation: boolean;
  radios: WlanRadioView[];
}

export interface ClientView {
  mac: string;
  radio: number;
  band: string;
  wlanId: string;
  /** null when it is not known which WLAN the client uses. */
  ssid: string | null;
  /** 0 means not known. */
  signalDbm: number;
  rxRateKbps: number;
  txRateKbps: number;
  rxBytes: number;
  txBytes: number;
  /** 0 means not known. */
  connectedSeconds: number;
}

export interface WirelessView {
  /** False until unibridge has read the device: then the lists are empty because nothing is known. */
  known: boolean;
  /** ISO 3166 alpha-2; "" when not known. */
  country: string;
  radios: RadioView[];
  wlans: WlanView[];
  /** Sorted by WLAN, then MAC. */
  clients: ClientView[];
  /** The device counts the traffic of WLANs and clients. */
  counters: boolean;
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
  kind: UnitKindView;
  /** Only for a wireless unit. Such a unit has no ports and VLANs. */
  wireless?: WirelessView;
  ports: PortView[];
  vlans: VlanView[];
  membership: PortMembership[];
  capabilities: Record<string, boolean | number | string>;
  /** Per-port counters and membership. Absent in demo fixtures. */
  portStats?: PortStatsView[];
  controllerUrl?: string;
  portMap?: { uplink: number; protected: number[]; profilePortCount: number };
  snapshotAt?: Date | null;
  /** The first config push to the device is done. */
  firstPushDone: boolean;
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

/** A VLAN of the device without a usable UniFi network. */
export interface SeedVlanView {
  vlan: number;
  /** Name of the network that unibridge would create. */
  name: string;
  ports: number[];
  create: boolean;
  /** Why no network can be created; empty when it is possible. */
  problem: string;
}

export interface SeedFieldView {
  name: string;
  /** Empty: the field is not set. */
  before: string;
  after: string;
}

/** "planned" is a write of a plan, or one without a known result. */
export type SeedWriteStatus = "planned" | "done" | "failed" | "unknown" | "skipped";

/** One write to the controller: a new network (port 0) or the override of one port. */
export interface SeedWriteView {
  unifiPort: number;
  port: number;
  vlan: number;
  fields: SeedFieldView[];
  status: SeedWriteStatus;
  error: string;
}

export interface SeedSkippedView {
  port: number;
  unifiPort: number;
  reasons: string[];
}

export interface SeedPlanView {
  unitId: string;
  digest: string;
  controllerUrl: string;
  site: string;
  deviceName: string;
  missingVlans: SeedVlanView[];
  changes: ChangeView[];
  writes: SeedWriteView[];
  skipped: SeedSkippedView[];
  notes: string[];
  /** The safety gate holds the first push. */
  firstPushHeld: boolean;
}

export type SeedStatus = "running" | "applied" | "failed" | "interrupted" | "unknown";

export interface SeedView {
  id: number;
  unitId: string;
  status: SeedStatus;
  writes: SeedWriteView[];
  error: string;
  createdBy: string;
  createdAt: Date | null;
  finishedAt: Date | null;
}
