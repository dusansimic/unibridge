// SPDX-License-Identifier: BSD-2-Clause
// Mappers from generated protobuf messages to the view-model types in ./types.
import { timestampDate, type Timestamp } from "@bufbuild/protobuf/wkt";
import {
  InformState as PbInformState,
  PlanStatus as PbPlanStatus,
  SeedStatus as PbSeedStatus,
  SeedWriteStatus as PbSeedWriteStatus,
  UnitHealth as PbUnitHealth,
  type ControllerConnection as PbController,
  type Event as PbEvent,
  type GetConfigOptionsResponse as PbConfigOptions,
  type Plan as PbPlan,
  type Seed as PbSeed,
  type SeedPlan as PbSeedPlan,
  type SeedWrite as PbSeedWrite,
  type Session as PbSession,
  type Target as PbTarget,
  type UnhandledKey as PbUnhandledKey,
  type Unit as PbUnit,
  type User as PbUser,
  UnitKind,
} from "@/gen/unibridge/admin/v1/admin_pb";
import {
  ChangeKind as PbChangeKind,
  WifiBand,
  WlanSecurity,
  type Change as PbChange,
  type PortConfig,
  type PortState as PbPortState,
  type WlanConfig,
  type WlanState,
} from "@/gen/unibridge/model/v1/model_pb";
import type {
  ChangeKind,
  ChangeView,
  ClientView,
  ConfigOptionsView,
  ControllerView,
  EventView,
  InformState,
  PlanStatus,
  PlanView,
  PortMembership,
  PortStatsView,
  PortView,
  RadioView,
  SeedPlanView,
  SeedStatus,
  SeedView,
  SeedWriteStatus,
  SeedWriteView,
  SessionView,
  TargetView,
  UnhandledKeyView,
  UnitHealth,
  UnitView,
  UserView,
  WirelessView,
  WlanSecurityView,
  WlanView,
} from "@/lib/types";

export function toDate(ts: Timestamp | undefined): Date | null {
  return ts ? timestampDate(ts) : null;
}

/** Converts int64 values (bigint) to numbers; ids and counters stay far below 2^53. */
export function toNum(v: bigint | number): number {
  return Number(v);
}

export function mapHealth(h: PbUnitHealth): UnitHealth {
  switch (h) {
    case PbUnitHealth.HEALTHY:
      return "healthy";
    case PbUnitHealth.UNHEALTHY:
      return "unhealthy";
    default:
      return "starting";
  }
}

export function mapInformState(s: PbInformState): InformState {
  switch (s) {
    case PbInformState.ADOPTING:
      return "adopting";
    case PbInformState.CONNECTED:
      return "connected";
    case PbInformState.PAUSED:
      return "paused";
    default:
      return "pending";
  }
}

export function mapPlanStatus(s: PbPlanStatus): PlanStatus {
  switch (s) {
    case PbPlanStatus.HELD:
      return "held";
    case PbPlanStatus.APPLIED:
      return "applied";
    case PbPlanStatus.FAILED:
      return "failed";
    case PbPlanStatus.SUPERSEDED:
      return "superseded";
    case PbPlanStatus.AUTO_APPLIED:
      return "auto-applied";
    default:
      return "held";
  }
}

const CHANGE_KINDS: Partial<Record<PbChangeKind, ChangeKind>> = {
  [PbChangeKind.VLAN_CREATE]: "VLAN_CREATE",
  [PbChangeKind.VLAN_DELETE]: "VLAN_DELETE",
  [PbChangeKind.PORT_PVID]: "PORT_PVID",
  [PbChangeKind.PORT_MEMBERSHIP]: "PORT_MEMBERSHIP",
  [PbChangeKind.PORT_ENABLE]: "PORT_ENABLE",
  [PbChangeKind.PORT_SPEED]: "PORT_SPEED",
  [PbChangeKind.MIRROR]: "MIRROR",
  [PbChangeKind.LAG]: "LAG",
  [PbChangeKind.SYSTEM_MGMT_VLAN]: "SYSTEM_MGMT_VLAN",
  [PbChangeKind.SYSTEM_OTHER]: "SYSTEM_OTHER",
  [PbChangeKind.PORT_NAME]: "PORT_NAME",
  [PbChangeKind.WLAN_CREATE]: "WLAN_CREATE",
  [PbChangeKind.WLAN_DELETE]: "WLAN_DELETE",
  [PbChangeKind.WLAN_SSID]: "WLAN_SSID",
  [PbChangeKind.WLAN_SECURITY]: "WLAN_SECURITY",
  [PbChangeKind.WLAN_PASSPHRASE]: "WLAN_PASSPHRASE",
  [PbChangeKind.WLAN_VLAN]: "WLAN_VLAN",
  [PbChangeKind.WLAN_OPTION]: "WLAN_OPTION",
  [PbChangeKind.RADIO_ENABLE]: "RADIO_ENABLE",
  [PbChangeKind.RADIO_CHANNEL]: "RADIO_CHANNEL",
  [PbChangeKind.RADIO_WIDTH]: "RADIO_WIDTH",
  [PbChangeKind.RADIO_TX_POWER]: "RADIO_TX_POWER",
  [PbChangeKind.WIFI_COUNTRY]: "WIFI_COUNTRY",
};

export function mapChange(c: PbChange, index?: number): ChangeView {
  const kind = CHANGE_KINDS[c.kind];
  return {
    kind: kind ?? "UNKNOWN",
    ...(kind ? {} : { kindNumber: c.kind }),
    radio: c.radio,
    wlan: c.wlan,
    port: c.port,
    vlan: c.vlan,
    field: c.field,
    oldValue: c.oldValue,
    newValue: c.newValue,
    tags: [...c.tags],
    index,
  };
}

export function mapPlan(p: PbPlan): PlanView {
  return {
    id: toNum(p.id),
    unitId: p.unitId,
    cfgversion: p.cfgversion,
    status: mapPlanStatus(p.status),
    changes: p.changes.map((c, i) => mapChange(c, i)),
    gateReasons: [...p.gateReasons],
    createdAt: toDate(p.createdAt) ?? new Date(0),
    decidedBy: p.decidedBy || undefined,
    decidedAt: toDate(p.decidedAt) ?? undefined,
    commitErrors: p.commitErrors.map((e) => ({ key: e.key, message: e.message })),
    results: (p.result?.results ?? []).map((r) => ({
      changeIndex: r.changeIndex,
      ok: r.ok,
      error: r.error,
    })),
  };
}

export function mapEvent(e: PbEvent): EventView {
  return {
    id: toNum(e.id),
    unitId: e.unitId,
    kind: e.kind,
    message: e.message,
    at: toDate(e.at) ?? new Date(0),
  };
}

export function mapUnhandledKey(k: PbUnhandledKey): UnhandledKeyView {
  return {
    unitId: k.unitId,
    key: k.key,
    firstSeen: toDate(k.firstSeen) ?? new Date(0),
    lastSeen: toDate(k.lastSeen) ?? new Date(0),
    count: toNum(k.count),
  };
}

export function mapUser(u: PbUser): UserView {
  return {
    id: String(u.id),
    username: u.username,
    isAdmin: u.isAdmin,
    createdAt: toDate(u.createdAt),
  };
}

export function mapSession(s: PbSession): SessionView {
  return {
    id: s.id,
    userId: String(s.userId),
    username: s.username,
    createdAt: toDate(s.createdAt),
    lastSeenAt: toDate(s.lastSeenAt),
    expiresAt: toDate(s.expiresAt),
    userAgent: s.userAgent,
    ip: s.ip,
    current: s.current,
  };
}

const CAP_KEYS = [
  "vlan_8021q",
  "vlan_max",
  "vlan_id_max",
  "pvid",
  "port_enable",
  "port_speed",
  "mirror",
  "lag_static",
  "lacp",
  "igmp_global",
  "fdb",
  "byte_counters",
  "mgmt_vlan",
  "port_names",
  "port_no_vlan",
  "port_tagged_only",
  "lag_vlans",
] as const;

function mapCapabilities(u: PbUnit): Record<string, boolean | number> {
  const caps = u.switchInfo?.caps;
  if (!caps) return {};
  return {
    vlan_8021q: caps.vlan8021q,
    vlan_max: caps.vlanMax,
    vlan_id_max: caps.vlanIdMax,
    pvid: caps.pvid,
    port_enable: caps.portEnable,
    port_speed: caps.portSpeed,
    mirror: caps.mirror,
    lag_static: caps.lagStatic,
    lacp: caps.lacp,
    igmp_global: caps.igmpGlobal,
    fdb: caps.fdb,
    byte_counters: caps.byteCounters,
    mgmt_vlan: caps.mgmtVlan,
    port_names: caps.portNames,
    port_no_vlan: caps.portNoVlan,
    port_tagged_only: caps.portTaggedOnly,
    lag_vlans: caps.lagVlans,
  };
}

export const CAPABILITY_KEYS: readonly string[] = CAP_KEYS;

function mapWirelessCapabilities(u: PbUnit): Record<string, boolean | number | string> {
  const caps = u.wirelessInfo?.caps;
  if (!caps) return {};
  return {
    max_wlans_per_radio: caps.maxWlansPerRadio || "not known",
    wpa3: caps.wpa3,
    vlan: caps.vlan,
    hidden: caps.hidden,
    client_isolation: caps.clientIsolation,
    channel: caps.channel,
    width: caps.width,
    tx_power: caps.txPower,
    radio_enable: caps.radioEnable,
    country: caps.country,
    client_counters: caps.clientCounters,
    vlan_ids: !caps.vlan
      ? "untagged"
      : caps.vlanIds.length === 0
        ? "every VLAN"
        : caps.vlanIds.map((v) => (v === 0 ? "untagged" : String(v))).join(", "),
  };
}

const BANDS: Partial<Record<WifiBand, string>> = {
  [WifiBand.WIFI_BAND_2G4]: "2.4 GHz",
  [WifiBand.WIFI_BAND_5G]: "5 GHz",
  [WifiBand.WIFI_BAND_6G]: "6 GHz",
};

const SECURITY: Partial<Record<WlanSecurity, WlanSecurityView>> = {
  [WlanSecurity.OPEN]: "open",
  [WlanSecurity.WPA2_PSK]: "wpa2",
  [WlanSecurity.WPA2_WPA3_PSK]: "wpa2-wpa3",
  [WlanSecurity.WPA3_SAE]: "wpa3",
};

/** Byte-wise order, the same in every locale. */
function compare(a: string, b: string): number {
  return a < b ? -1 : a > b ? 1 : 0;
}

function mapRadios(u: PbUnit): RadioView[] {
  const infos = new Map((u.wirelessInfo?.radios ?? []).map((r) => [r.index, r]));
  const states = new Map((u.wireless?.radios ?? []).map((r) => [r.index, r]));
  const configs = new Map((u.wireless?.config?.radios ?? []).map((r) => [r.radio, r]));
  const indexes = [...new Set([...infos.keys(), ...states.keys()])].sort((a, b) => a - b);
  return indexes.map((index) => {
    const info = infos.get(index);
    const state = states.get(index);
    const config = configs.get(index);
    return {
      index,
      name: info?.name ?? "",
      band: (info && BANDS[info.band]) ?? "",
      up: state ? state.up : null,
      channel: state?.channel ?? 0,
      widthMhz: state?.widthMhz ?? 0,
      txPowerDbm: state?.txPowerDbm ?? 0,
      noiseDbm: state?.noiseDbm ?? 0,
      utilization: state?.utilizationPercent ?? null,
      // Not set means not managed; 0 means automatic.
      channelAuto: config?.channel === 0,
      txPowerAuto: config?.txPowerDbm === 0,
    };
  });
}

const wlanKey = (radio: number, id: string) => `${radio}/${id}`;

/**
 * The WLANs of the config and of the state. A WLAN with equal settings on several radios is one
 * entry. A state without an id is a WLAN that unibridge did not make.
 */
function mapWlans(u: PbUnit, radios: RadioView[], clients: ClientView[]): WlanView[] {
  const configs = new Map<string, WlanConfig>(
    (u.wireless?.config?.wlans ?? []).map((w) => [wlanKey(w.radio, w.id), w]),
  );
  const states = u.wireless?.wlans ?? [];
  const managed = new Map<string, WlanState>(
    states.filter((s) => s.id !== "").map((s) => [wlanKey(s.radio, s.id), s]),
  );
  const band = (radio: number) => radios.find((r) => r.index === radio)?.band ?? "";

  const radioView = (radio: number, state: WlanState | undefined, count: number) => ({
    radio,
    band: band(radio),
    up: state ? state.up : null,
    rxBytes: toNum(state?.rxBytes ?? 0n),
    txBytes: toNum(state?.txBytes ?? 0n),
    clients: count,
  });

  const groups = new Map<string, WlanView>();
  for (const key of new Set([...configs.keys(), ...managed.keys()])) {
    const config = configs.get(key);
    const state = managed.get(key);
    const radio = config?.radio ?? state?.radio ?? 0;
    const id = config?.id ?? state?.id ?? "";
    const security = (config && SECURITY[config.security]) ?? "unknown";
    const settings = {
      id,
      ssid: config?.ssid ?? state?.ssid ?? "",
      security,
      // A driver that cannot read the settings of a WLAN sends no security and VLAN 0.
      vlan: security === "unknown" ? config?.vlan || null : (config?.vlan ?? null),
      hidden: config?.hidden ?? false,
      clientIsolation: config?.clientIsolation ?? false,
    };
    const group = JSON.stringify(Object.values(settings));
    const entry = groups.get(group) ?? { key: group, ...settings, radios: [] };
    const count = clients.filter((c) => c.radio === radio && c.wlanId === id).length;
    entry.radios.push(radioView(radio, state, count));
    groups.set(group, entry);
  }
  const own = [...groups.values()];
  for (const w of own) w.radios.sort((a, b) => a.radio - b.radio);
  own.sort(
    (a, b) =>
      compare(a.ssid, b.ssid) ||
      compare(a.id, b.id) ||
      (a.radios[0]?.radio ?? 0) - (b.radios[0]?.radio ?? 0),
  );

  const foreign: WlanView[] = states
    .filter((s) => s.id === "")
    .map((s, i) => ({
      key: `foreign-${i}`,
      id: "",
      ssid: s.ssid,
      security: "unknown",
      vlan: null,
      hidden: false,
      clientIsolation: false,
      radios: [radioView(s.radio, s, 0)],
    }));
  return [...own, ...foreign];
}

function mapClients(u: PbUnit, radios: RadioView[]): ClientView[] {
  const ssids = new Map<string, string>(
    [...(u.wireless?.wlans ?? []), ...(u.wireless?.config?.wlans ?? [])].map((w) => [
      wlanKey(w.radio, w.id),
      w.ssid,
    ]),
  );
  // WLANs of somebody else all have an empty id: only the BSSID says which one it is.
  const byBssid = new Map((u.wireless?.wlans ?? []).map((w) => [w.bssid, w.ssid]));
  byBssid.delete("");
  const ssid = (c: { radio: number; wlanId: string; bssid: string }) =>
    (c.wlanId === "" ? byBssid.get(c.bssid) : ssids.get(wlanKey(c.radio, c.wlanId))) ?? null;
  return (u.wireless?.clients ?? [])
    .map((c) => ({
      mac: c.mac,
      radio: c.radio,
      band: radios.find((r) => r.index === c.radio)?.band ?? "",
      wlanId: c.wlanId,
      ssid: ssid(c),
      signalDbm: c.signalDbm,
      rxRateKbps: c.rxRateKbps,
      txRateKbps: c.txRateKbps,
      rxBytes: toNum(c.rxBytes),
      txBytes: toNum(c.txBytes),
      connectedSeconds: toNum(c.connectedSeconds),
    }))
    .sort(
      (a, b) =>
        compare(a.ssid ?? "", b.ssid ?? "") || compare(a.wlanId, b.wlanId) || compare(a.mac, b.mac),
    );
}

function mapWireless(u: PbUnit): WirelessView {
  const radios = mapRadios(u);
  const clients = mapClients(u, radios);
  return {
    known: u.wireless !== undefined,
    country: u.wireless?.config?.country ?? "",
    radios,
    wlans: mapWlans(u, radios, clients),
    clients,
    counters: u.wirelessInfo?.caps?.clientCounters ?? false,
  };
}

function cfgFor(cfgPorts: PortConfig[], index: number): PortConfig | undefined {
  return cfgPorts.find((p) => p.index === index);
}

/**
 * Maps a unit message to the view model. Ports come from switch_info (static layout) merged with
 * the latest snapshot (state and config). Snapshot ports without switch_info are still shown.
 */
export function mapUnit(u: PbUnit): UnitView {
  const info = u.switchInfo;
  const snap = u.snapshot;
  const cfgPorts = snap?.config?.ports ?? [];
  const states = new Map<number, PbPortState>((snap?.ports ?? []).map((p) => [p.index, p]));

  const indexes = new Set<number>();
  info?.ports.forEach((p) => indexes.add(p.index));
  snap?.ports.forEach((p) => indexes.add(p.index));
  const sorted = [...indexes].sort((a, b) => a - b);
  const infoByIndex = new Map((info?.ports ?? []).map((p) => [p.index, p]));

  const uplink = u.portMap?.uplink ?? 0;
  const prot = new Set(u.portMap?.protected ?? []);

  const ports: PortView[] = [];
  const stats: PortStatsView[] = [];
  const membership: PortMembership[] = [];
  for (const index of sorted) {
    const st = states.get(index);
    const cfg = cfgFor(cfgPorts, index);
    const name = infoByIndex.get(index)?.name || cfg?.name || "";
    const pvid = cfg ? (cfg.pvid ?? 0) : 1;
    const untagged = cfg ? [...cfg.untagged] : [];
    const tagged = cfg ? [...cfg.tagged] : [];
    ports.push({
      index,
      linkUp: st?.linkUp ?? false,
      speedMbps: st?.speedMbps ?? 0,
      enabled: st?.enabled ?? true,
      isUplink: uplink === index,
      isProtected: prot.has(index),
      pvid,
      label: name || `Port ${index}`,
    });
    membership.push({ index, pvid, untagged, tagged });
    stats.push({
      index,
      name,
      linkUp: st?.linkUp ?? false,
      speedMbps: st?.speedMbps ?? 0,
      fullDuplex: st?.fullDuplex ?? false,
      enabled: st?.enabled ?? true,
      pvid,
      untagged,
      tagged,
      rxPackets: toNum(st?.rxPackets ?? 0n),
      txPackets: toNum(st?.txPackets ?? 0n),
      rxBytes: toNum(st?.rxBytes ?? 0n),
      txBytes: toNum(st?.txBytes ?? 0n),
      rxErrors: toNum(st?.rxErrors ?? 0n),
      txErrors: toNum(st?.txErrors ?? 0n),
    });
  }

  return {
    id: u.id,
    name: u.name || u.id,
    target: u.target,
    driver: u.driver,
    model: u.model,
    modelDisplay: u.modelDisplay || u.model,
    mac: u.mac,
    serial: u.serial,
    health: mapHealth(u.health),
    informState: mapInformState(u.informState),
    adopted: u.adopted,
    lastInform: toDate(u.lastInform),
    lastCollect: toDate(u.lastCollect),
    lastError: u.lastError,
    heldPlanId: toNum(u.heldPlanId),
    // An old server does not send the kind: it has only switches.
    ...(u.kind === UnitKind.ACCESS_POINT
      ? { kind: "wireless", wireless: mapWireless(u) }
      : { kind: "switch" }),
    ports,
    vlans: (snap?.config?.vlans ?? []).map((v) => ({ id: v.id, name: v.name })),
    membership,
    capabilities:
      u.kind === UnitKind.ACCESS_POINT ? mapWirelessCapabilities(u) : mapCapabilities(u),
    portStats: stats,
    controllerUrl: u.controllerUrl || undefined,
    portMap: u.portMap
      ? {
          uplink: u.portMap.uplink,
          protected: [...u.portMap.protected],
          profilePortCount: u.portMap.profilePortCount,
        }
      : undefined,
    snapshotAt: toDate(snap?.at ?? u.wireless?.at),
    firstPushDone: u.firstPushDone,
  };
}

export function mapTarget(t: PbTarget): TargetView {
  return {
    name: t.spec?.name ?? "",
    driver: t.spec?.driver ?? "",
    address: t.spec?.address ?? "",
    units: (t.spec?.units ?? []).map((u) => ({
      index: u.index,
      model: u.model,
      accessPoint: !u.ports,
      uplink: u.ports?.uplink || 1,
      protected: [...(u.ports?.protected ?? [])],
      gateEnabled: u.gate?.enabled ?? true,
      maxPorts: u.gate?.maxPorts ?? 0,
    })),
    etag: t.etag,
    updatedAt: toDate(t.updatedAt),
    updatedBy: t.updatedBy,
    problem: t.problem,
  };
}

export function mapConfigOptions(r: PbConfigOptions): ConfigOptionsView {
  return {
    drivers: r.drivers.map((d) => ({ name: d.name, description: d.description })),
    models: r.models.map((m) => ({
      model: m.model,
      display: m.display,
      portCount: m.portCount,
      accessPoint: m.kind === UnitKind.ACCESS_POINT,
    })),
    gateRules: [...r.gateRules],
  };
}

export function mapController(c: PbController): ControllerView {
  return {
    url: c.api?.url ?? "",
    site: c.api?.site ?? "",
    fingerprint: c.api?.fingerprint ?? "",
    keyEnv: c.api?.apiKey?.env ?? "",
    keyStored: c.api?.apiKey?.stored ?? false,
    etag: c.etag,
    updatedBy: c.updatedBy,
    updatedAt: toDate(c.updatedAt),
    problem: c.problem,
  };
}

export function mapSeedWriteStatus(s: PbSeedWriteStatus): SeedWriteStatus {
  switch (s) {
    case PbSeedWriteStatus.UNSPECIFIED:
      return "planned";
    case PbSeedWriteStatus.DONE:
      return "done";
    case PbSeedWriteStatus.FAILED:
      return "failed";
    case PbSeedWriteStatus.SKIPPED:
      return "skipped";
    default:
      return "unknown";
  }
}

export function mapSeedWrite(w: PbSeedWrite): SeedWriteView {
  return {
    unifiPort: w.unifiPort,
    port: w.port,
    vlan: w.vlan,
    fields: w.fields.map((f) => ({ name: f.name, before: f.before, after: f.after })),
    status: mapSeedWriteStatus(w.status),
    error: w.error,
  };
}

export function mapSeedPlan(p: PbSeedPlan): SeedPlanView {
  return {
    unitId: p.unitId,
    digest: p.digest,
    controllerUrl: p.controllerUrl,
    site: p.site,
    deviceName: p.deviceName,
    missingVlans: p.missingVlans.map((v) => ({
      vlan: v.vlan,
      name: v.name,
      ports: [...v.ports],
      create: v.create,
      problem: v.problem,
    })),
    changes: p.changes.map((c, i) => mapChange(c, i)),
    writes: p.writes.map(mapSeedWrite),
    skipped: p.skipped.map((s) => ({
      port: s.port,
      unifiPort: s.unifiPort,
      reasons: [...s.reasons],
    })),
    notes: [...p.notes],
    firstPushHeld: p.firstPushHeld,
  };
}

export function mapSeedStatus(s: PbSeedStatus): SeedStatus {
  switch (s) {
    case PbSeedStatus.RUNNING:
      return "running";
    case PbSeedStatus.APPLIED:
      return "applied";
    case PbSeedStatus.FAILED:
      return "failed";
    case PbSeedStatus.INTERRUPTED:
      return "interrupted";
    default:
      return "unknown";
  }
}

export function mapSeed(s: PbSeed): SeedView {
  return {
    id: toNum(s.id),
    unitId: s.unitId,
    status: mapSeedStatus(s.status),
    writes: s.writes.map(mapSeedWrite),
    error: s.error,
    createdBy: s.createdBy,
    createdAt: toDate(s.createdAt),
    finishedAt: toDate(s.finishedAt),
  };
}
