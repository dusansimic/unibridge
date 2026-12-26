// SPDX-License-Identifier: BSD-2-Clause
// A mock of the unibridge admin API (ConnectRPC, JSON encoding) for browser tests. It lets the SPA
// run without the Go backend. Message shapes follow the protobuf JSON mapping: int64 and uint64 are
// strings, enums are full names, timestamps are RFC 3339 strings.
import type { Page, Route } from "@playwright/test";
import { configCall, makeTargets, type ConfigState } from "./mock-config";
import { controllerCall, type MockController } from "./mock-controller";
import { makeSeedState, seedCall, type MockSeed } from "./mock-seed";

type Json = Record<string, unknown>;

const NOW = Date.now();
const iso = (secondsAgo: number) => new Date(NOW - secondsAgo * 1000).toISOString();

export const CREDENTIALS = { username: "admin", password: "correct-horse-battery" };

interface Port {
  index: number;
  up: boolean;
  speed: number;
  enabled?: boolean;
  pvid: number;
  untagged: number[];
  tagged?: number[];
  name?: string;
  rx: number;
  tx: number;
  err?: number;
}

function snapshot(ports: Port[], vlans: { id: number; name: string }[], secondsAgo: number): Json {
  return {
    at: iso(secondsAgo),
    ports: ports.map((p) => ({
      index: p.index,
      linkUp: p.up,
      speedMbps: p.up ? p.speed : 0,
      fullDuplex: p.up,
      enabled: p.enabled ?? true,
      rxPackets: String(p.rx),
      txPackets: String(p.tx),
      rxBytes: String(p.rx * 812),
      txBytes: String(p.tx * 604),
      rxErrors: String(p.err ?? 0),
      txErrors: "0",
    })),
    config: {
      vlans,
      ports: ports.map((p) => ({
        index: p.index,
        pvid: p.pvid,
        untagged: p.untagged,
        tagged: p.tagged ?? [],
        name: p.name ?? "",
      })),
    },
  };
}

const CAPS_FULL = {
  vlan8021q: true,
  vlanMax: 32,
  vlanIdMax: 4094,
  pvid: true,
  portEnable: true,
  portSpeed: true,
  mirror: true,
  lagStatic: true,
  lacp: false,
  igmpGlobal: true,
  fdb: false,
  byteCounters: true,
  mgmtVlan: true,
  portNames: false,
  portNoVlan: false,
  portTaggedOnly: false,
  lagVlans: true,
};

function switchInfo(count: number, caps: Json): Json {
  return {
    portCount: count,
    ports: Array.from({ length: count }, (_, i) => ({
      index: i + 1,
      name: "",
      media: "GE",
      speedCapsMbps: [10, 100, 1000],
      isUplinkCapable: i === 0,
    })),
    caps,
  };
}

const US8_VLANS = [
  { id: 1, name: "Default" },
  { id: 10, name: "Servers" },
  { id: 20, name: "Clients" },
  { id: 30, name: "Cameras" },
];

const HOME = "65000000000000000000a001";
const WORK = "65000000000000000000a002";
const VISITORS = "65000000000000000000a003";

/** A simulated access point: WPA2 on both radios, an open WLAN, WPA3 in a VLAN, and one WLAN of somebody else. */
function accessPoint(): Json {
  const radio = (index: number, band: string, widths: number[], maxTx: number) => ({
    index,
    name: `radio${index - 1}`,
    band,
    widthsMhz: widths,
    minTxPowerDbm: 1,
    maxTxPowerDbm: maxTx,
    nss: 2,
  });
  const wlan = (r: number, id: string, ssid: string, security: string, extra: Json = {}) => ({
    radio: r,
    id,
    ssid,
    security: `WLAN_SECURITY_${security}`,
    ...extra,
  });
  const state = (r: number, id: string, ssid: string, rx: number, tx: number) => ({
    radio: r,
    id,
    ssid,
    bssid: `02:3a:5e:10:0${r}:${id.slice(-2)}`,
    up: true,
    rxBytes: String(rx),
    txBytes: String(tx),
  });
  const client = (mac: string, r: number, wlanId: string, signal: number, seconds: number) => ({
    mac,
    radio: r,
    wlanId,
    signalDbm: signal,
    noiseDbm: -95,
    rxBytes: String(seconds * 4100),
    txBytes: String(seconds * 18_300),
    rxRateKbps: r === 1 ? 144_400 : 433_300,
    txRateKbps: r === 1 ? 144_400 : 866_700,
    connectedSeconds: String(seconds),
    authorized: true,
  });
  return {
    id: "lab-ap/1",
    name: "lab-ap",
    target: "lab-ap",
    driver: "sim",
    model: "UAL6",
    modelDisplay: "UniFi U6 Lite",
    kind: "UNIT_KIND_ACCESS_POINT",
    mac: "02:3a:5e:10:00:01",
    serial: "023A5E100001",
    health: "UNIT_HEALTH_HEALTHY",
    informState: "INFORM_STATE_CONNECTED",
    adopted: true,
    lastInform: iso(4),
    lastCollect: iso(6),
    lastError: "",
    heldPlanId: "42",
    controllerUrl: "http://192.0.2.10:8080/inform",
    wirelessInfo: {
      radios: [
        radio(1, "WIFI_BAND_2G4", [20, 40], 20),
        radio(2, "WIFI_BAND_5G", [20, 40, 80, 160], 23),
      ],
      caps: {
        maxWlansPerRadio: 8,
        wpa3: true,
        vlan: true,
        hidden: true,
        clientIsolation: true,
        channel: true,
        width: true,
        txPower: true,
        radioEnable: true,
        country: true,
        clientCounters: true,
        vlanIds: [0, 20],
      },
    },
    wireless: {
      at: iso(6),
      radios: [
        {
          index: 1,
          up: true,
          channel: 6,
          widthMhz: 20,
          txPowerDbm: 20,
          noiseDbm: -95,
          utilizationPercent: 17,
        },
        { index: 2, up: true, channel: 36, widthMhz: 80, txPowerDbm: 23, utilizationPercent: 4 },
      ],
      config: {
        country: "US",
        radios: [
          { radio: 1, enabled: true, channel: 0, widthMhz: 20, txPowerDbm: 0 },
          { radio: 2, enabled: true, channel: 36, widthMhz: 80, txPowerDbm: 0 },
        ],
        wlans: [
          wlan(1, HOME, "Demo-Home", "WPA2_PSK"),
          wlan(1, VISITORS, "Demo Visitors", "OPEN", { clientIsolation: true }),
          wlan(2, HOME, "Demo-Home", "WPA2_PSK"),
          wlan(2, WORK, "Demo-Work", "WPA3_SAE", { vlan: 20, hidden: true }),
        ],
      },
      wlans: [
        { radio: 1, ssid: "printer-setup", bssid: "02:3a:5e:10:01:ff", up: true },
        state(1, HOME, "Demo-Home", 18_400_000, 221_000_000),
        state(1, VISITORS, "Demo Visitors", 120_000, 900_000),
        state(2, HOME, "Demo-Home", 92_000_000, 1_410_000_000),
        state(2, WORK, "Demo-Work", 5_100_000, 33_000_000),
      ],
      clients: [
        client("02:3a:5e:c1:00:02", 2, HOME, -48, 7450),
        client("02:3a:5e:c1:00:01", 1, HOME, -63, 940),
        client("02:3a:5e:c1:00:03", 2, WORK, -71, 93_600),
        client("02:3a:5e:c1:00:04", 1, VISITORS, -82, 35),
      ],
    },
  };
}

function wifiChange(
  kind: string,
  radio: number,
  wlan: string,
  field: string,
  oldValue: string,
  newValue: string,
  tags: string[] = [],
): Json {
  return { kind: `CHANGE_KIND_${kind}`, radio, wlan, field, oldValue, newValue, tags };
}

const WIFI_CHANGES = [
  wifiChange("WIFI_COUNTRY", 0, "", "country", "US", "DE", ["mgmt-path"]),
  wifiChange("RADIO_CHANNEL", 1, "", "channel", "auto", "11"),
  wifiChange("RADIO_TX_POWER", 2, "", "tx_power_dbm", "auto", "17"),
  wifiChange("WLAN_DELETE", 2, WORK, "wlan", '"Demo-Work" WPA3, VLAN 20, hidden', ""),
  wifiChange("WLAN_SECURITY", 1, HOME, "security", "WPA2", "WPA2/WPA3", ["mgmt-path"]),
  wifiChange("WLAN_PASSPHRASE", 1, HOME, "passphrase", "", "", ["mgmt-path"]),
  wifiChange("WLAN_SSID", 2, HOME, "ssid", "Demo-Home", "Demo Home 5G"),
  wifiChange(
    "WLAN_CREATE",
    1,
    "65000000000000000000a004",
    "wlan",
    "",
    '"Demo Lobby" open, client isolation',
  ),
];

function makeUnits(): Json[] {
  return [
    {
      id: "lab-8/0",
      name: "lab-8",
      target: "lab-8",
      driver: "tplink-ess",
      model: "US8",
      modelDisplay: "UniFi Switch 8",
      mac: "02:3a:5e:01:c4:9d",
      serial: "023A5E01C49D",
      health: "UNIT_HEALTH_HEALTHY",
      informState: "INFORM_STATE_CONNECTED",
      adopted: true,
      lastInform: iso(7),
      lastCollect: iso(9),
      lastError: "",
      switchInfo: switchInfo(8, CAPS_FULL),
      snapshot: snapshot(
        [
          {
            index: 1,
            up: true,
            speed: 1000,
            pvid: 1,
            untagged: [1],
            tagged: [10, 20, 30],
            rx: 1893422,
            tx: 2210344,
          },
          { index: 2, up: true, speed: 1000, pvid: 10, untagged: [10], rx: 903412, tx: 411920 },
          {
            index: 3,
            up: true,
            speed: 100,
            pvid: 10,
            untagged: [10],
            tagged: [20],
            rx: 2211,
            tx: 1890,
            err: 3,
          },
          { index: 4, up: false, speed: 0, pvid: 20, untagged: [20], rx: 0, tx: 0 },
          {
            index: 5,
            up: true,
            speed: 1000,
            pvid: 20,
            untagged: [20],
            tagged: [30],
            rx: 77120,
            tx: 81222,
          },
          { index: 6, up: false, speed: 0, enabled: false, pvid: 1, untagged: [1], rx: 0, tx: 0 },
          { index: 7, up: false, speed: 0, pvid: 1, untagged: [1], rx: 0, tx: 0 },
          { index: 8, up: true, speed: 1000, pvid: 30, untagged: [30], rx: 55012, tx: 9120 },
        ],
        US8_VLANS,
        9,
      ),
      portMap: { uplink: 1, protected: [1], profilePortCount: 8 },
      heldPlanId: "41",
      controllerUrl: "http://192.0.2.10:8080/inform",
    },
    {
      id: "lab-5/0",
      name: "lab-5",
      target: "lab-5",
      driver: "sim",
      model: "USMINI",
      modelDisplay: "UniFi Switch Flex Mini",
      mac: "02:3a:5e:07:11:20",
      serial: "023A5E071120",
      health: "UNIT_HEALTH_UNHEALTHY",
      informState: "INFORM_STATE_PAUSED",
      adopted: true,
      lastInform: iso(640),
      lastCollect: iso(95),
      lastError: "collect: dial tcp 192.0.2.12:80: i/o timeout",
      switchInfo: switchInfo(5, { ...CAPS_FULL, byteCounters: false, igmpGlobal: false }),
      firstPushDone: true,
      snapshot: snapshot(
        [1, 2, 3, 4, 5].map((i) => ({
          index: i,
          up: i !== 3 && i !== 5,
          speed: i === 2 ? 100 : 1000,
          pvid: 1,
          untagged: [1],
          tagged: i === 1 ? [10] : [],
          rx: 1000 * i,
          tx: 800 * i,
        })),
        US8_VLANS.slice(0, 2),
        95,
      ),
      portMap: { uplink: 1, protected: [1], profilePortCount: 5 },
      heldPlanId: "0",
      controllerUrl: "",
    },
    accessPoint(),
  ];
}

function change(
  kind: string,
  port: number,
  vlan: number,
  field: string,
  oldValue: string,
  newValue: string,
  tags: string[] = [],
): Json {
  return { kind: `CHANGE_KIND_${kind}`, port, vlan, field, oldValue, newValue, tags };
}

const HELD_CHANGES = [
  change("VLAN_CREATE", 0, 10, "vlan", "-", "10 (Servers)"),
  change("VLAN_CREATE", 0, 20, "vlan", "-", "20 (Clients)"),
  change("PORT_PVID", 2, 10, "pvid", "1", "10"),
  change("PORT_MEMBERSHIP", 2, 10, "untagged", "-", "10"),
  change("PORT_MEMBERSHIP", 3, 20, "tagged", "-", "20"),
  change("PORT_MEMBERSHIP", 1, 1, "untagged", "1", "-", ["protected-port"]),
];

function makePlans(): Json[] {
  return [
    {
      id: "42",
      unitId: "lab-ap/1",
      cfgversion: "d81e4a0b6c5f2397",
      status: "PLAN_STATUS_HELD",
      changes: WIFI_CHANGES,
      gateReasons: ["country", "mgmt-path"],
      commitErrors: [],
      createdAt: iso(100),
    },
    {
      id: "41",
      unitId: "lab-8/0",
      cfgversion: "a1f09c3e7b2d4488",
      status: "PLAN_STATUS_HELD",
      changes: HELD_CHANGES,
      gateReasons: ["first-push", "wide-change"],
      commitErrors: [{ key: "mgmt_network_guest", message: "not supported by this device" }],
      createdAt: iso(210),
    },
    {
      id: "40",
      unitId: "lab-8/0",
      cfgversion: "77c2e1d0aa91b563",
      status: "PLAN_STATUS_APPLIED",
      changes: [change("PORT_PVID", 5, 20, "pvid", "1", "20")],
      gateReasons: [],
      commitErrors: [],
      createdAt: iso(86_400),
      decidedBy: "admin",
      decidedAt: iso(86_300),
      result: { results: [{ changeIndex: 0, ok: true, error: "" }] },
    },
    {
      id: "39",
      unitId: "lab-5/0",
      cfgversion: "5be40f7712cc0a19",
      status: "PLAN_STATUS_FAILED",
      changes: [
        change("PORT_ENABLE", 2, 0, "enabled", "true", "false"),
        change("PORT_SPEED", 4, 0, "speed", "auto", "100"),
      ],
      gateReasons: ["mgmt-path"],
      commitErrors: [],
      createdAt: iso(172_800),
      decidedBy: "admin",
      decidedAt: iso(172_000),
      result: {
        results: [
          { changeIndex: 0, ok: false, error: "port 2 is protected" },
          { changeIndex: 1, ok: true, error: "" },
        ],
      },
    },
    {
      id: "38",
      unitId: "lab-8/0",
      cfgversion: "0d9a88f3be11c240",
      status: "PLAN_STATUS_SUPERSEDED",
      changes: [change("VLAN_DELETE", 0, 30, "vlan", "30 (Cameras)", "-", ["vlan-in-use"])],
      gateReasons: ["vlan-removal", "vlan-mode", "future-rule"],
      commitErrors: [],
      createdAt: iso(259_200),
    },
  ];
}

const EVENT_KINDS: [string, string, string][] = [
  ["inform.state", "lab-8/0", "Inform state changed to connected"],
  ["adopted", "lab-8/0", "Adopted by controller"],
  ["cfg.pending", "lab-8/0", "Config push received (cfgversion a1f09c3e)"],
  ["plan.held", "lab-8/0", "Plan 41 held: first-push, wide-change"],
  ["health", "lab-5/0", "Unit unhealthy after 3 failed collects"],
  ["plan.applied", "lab-8/0", "Plan 40 applied by admin"],
  ["unhandled.key", "lab-8/0", "Unhandled key: mgmt_network_guest"],
  ["plan.failed", "lab-5/0", "Plan 39 failed: port 2 is protected"],
  ["cmd.locate", "lab-8/0", "Locate requested"],
  ["upgrade.faked", "lab-5/0", "Firmware upgrade accepted (no-op)"],
  ["inform.state", "lab-5/0", "Inform state changed to paused"],
  ["error", "lab-5/0", "collect: dial tcp 192.0.2.12:80: i/o timeout"],
];

function makeEvents(): Json[] {
  return EVENT_KINDS.map(([kind, unitId, message], i) => ({
    id: String(100 - i),
    unitId,
    kind,
    message,
    at: iso(40 + i * 380),
  }));
}

const UNHANDLED = [
  {
    unitId: "lab-8/0",
    key: "mgmt_network_guest.*",
    firstSeen: iso(90_000),
    lastSeen: iso(300),
    count: "14",
  },
  {
    unitId: "lab-8/0",
    key: "radius_profile.*",
    firstSeen: iso(80_000),
    lastSeen: iso(3_000),
    count: "3",
  },
  {
    unitId: "lab-5/0",
    key: "stp_priority",
    firstSeen: iso(40_000),
    lastSeen: iso(900),
    count: "7",
  },
];

export interface MockOptions {
  /** Start with a valid session cookie. */
  loggedIn?: boolean;
  isAdmin?: boolean;
  /** Make every API call fail with this HTTP status (for error-state tests). */
  failWith?: number;
}

export interface MockApi {
  calls: { service: string; method: string; body: Json }[];
  state: {
    loggedIn: boolean;
    units: Json[];
    plans: Json[];
    users: Json[];
    sessions: Json[];
    events: Json[];
    config: ConfigState;
    /** The connection to the controller API; null: none, the default. */
    controller: MockController | null;
    seed: MockSeed;
  };
  /** Block logins as after too many failures; `retryAfter` is the Retry-After header in seconds. */
  throttleLogin(retryAfter?: number): void;
  /** Force the next request(s) of a method to fail; pass null to clear. */
  failMethod(method: string, status: number | null): void;
  /** Hold the answers of a method for this long, to see the pending state. */
  delayMethod(method: string, ms: number): void;
  /** Change a target as another admin does: its etag changes. */
  touchTarget(name: string): void;
  /** Expire the session: the next calls return unauthenticated. */
  expireSession(): void;
}

function connectError(
  route: Route,
  status: number,
  code: string,
  message: string,
  headers: Record<string, string> = {},
) {
  return route.fulfill({
    status,
    headers,
    contentType: "application/json",
    body: JSON.stringify({ code, message }),
  });
}

function frame(flags: number, payload: unknown): Buffer {
  const data = Buffer.from(JSON.stringify(payload));
  const head = Buffer.alloc(5);
  head.writeUInt8(flags, 0);
  head.writeUInt32BE(data.length, 1);
  return Buffer.concat([head, data]);
}

export async function installMockApi(page: Page, opts: MockOptions = {}): Promise<MockApi> {
  const isAdmin = opts.isAdmin ?? true;
  const me: Json = {
    id: isAdmin ? "1" : "2",
    username: isAdmin ? "admin" : "viewer",
    isAdmin,
    createdAt: iso(900_000),
  };
  const api: MockApi = {
    calls: [],
    state: {
      loggedIn: opts.loggedIn ?? false,
      units: makeUnits(),
      plans: makePlans(),
      users: [
        { id: "1", username: "admin", isAdmin: true, createdAt: iso(900_000) },
        { id: "2", username: "viewer", isAdmin: false, createdAt: iso(604_800) },
      ],
      sessions: [
        {
          id: "s-current",
          userId: String(me["id"]),
          username: me["username"],
          createdAt: iso(3600),
          lastSeenAt: iso(5),
          expiresAt: new Date(NOW + 7 * 86_400_000).toISOString(),
          userAgent: "Mozilla/5.0 (X11; Linux x86_64) Chrome/140",
          ip: "192.0.2.50",
          current: true,
        },
        {
          id: "s-phone",
          userId: "1",
          username: "admin",
          createdAt: iso(90_000),
          lastSeenAt: iso(7200),
          expiresAt: new Date(NOW + 5 * 86_400_000).toISOString(),
          userAgent: "Mobile Safari 18",
          ip: "192.0.2.77",
          current: false,
        },
      ],
      events: makeEvents(),
      config: { targets: makeTargets(NOW), fileTargets: "FILE_TARGETS_NONE" },
      controller: null,
      seed: makeSeedState(),
    },
    delayMethod(method, ms) {
      delays.set(method, ms);
    },
    touchTarget(name) {
      const t = api.state.config.targets.find((x) => x.spec.name === name)!;
      t.etag = `${t.etag}-other`;
      t.updatedBy = "other-admin";
      t.spec.address = "192.0.2.99";
    },
    throttleLogin(retryAfter) {
      throttled = { retryAfter };
    },
    failMethod(method, status) {
      if (status === null) failing.delete(method);
      else failing.set(method, status);
    },
    expireSession() {
      api.state.loggedIn = false;
    },
  };
  const failing = new Map<string, number>();
  const delays = new Map<string, number>();
  let throttled: { retryAfter?: number } | undefined;

  await page.route(/\/unibridge\.admin\.v1\.[A-Za-z]+\/[A-Za-z]+$/, async (route) => {
    const req = route.request();
    if (req.method() !== "POST") return route.fallback();
    const url = new URL(req.url());
    const [, svcFull, method = ""] = url.pathname.split("/");
    const service = (svcFull ?? "").replace("unibridge.admin.v1.", "");
    let body: Json = {};
    const text = req.postData();
    if (text) {
      try {
        body = JSON.parse(text) as Json;
      } catch {
        // streaming requests are enveloped; the body is not needed
      }
    }
    api.calls.push({ service, method, body });
    const delay = delays.get(method);
    if (delay) await new Promise((resolve) => setTimeout(resolve, delay));

    if (opts.failWith) return connectError(route, opts.failWith, "unavailable", "backend is down");
    const forced = failing.get(method);
    if (forced) return connectError(route, forced, "internal", "forced failure");

    if (service === "AuthService" && method === "Login") {
      if (throttled) {
        const { retryAfter } = throttled;
        return connectError(
          route,
          429,
          "resource_exhausted",
          "too many failed logins, try again later",
          retryAfter === undefined ? {} : { "Retry-After": String(retryAfter) },
        );
      }
      if (body["username"] === CREDENTIALS.username && body["password"] === CREDENTIALS.password) {
        api.state.loggedIn = true;
        return route.fulfill({ json: { user: me } });
      }
      return connectError(route, 401, "unauthenticated", "invalid username or password");
    }
    if (!api.state.loggedIn) {
      return connectError(route, 401, "unauthenticated", "no valid session");
    }
    const s = api.state;
    const ok = (json: unknown = {}) => route.fulfill({ json: json as object });

    if (["ConfigService", "ControllerService", "SeedService"].includes(service)) {
      if (!isAdmin) return connectError(route, 403, "permission_denied", "admin only");
      const user = String(me["username"]);
      const reply =
        service === "ConfigService"
          ? configCall(s.config, method, body, user)
          : service === "ControllerService"
            ? controllerCall(s, method, body, user)
            : seedCall(s, method, body, user);
      if (!("ok" in reply)) {
        const { status, ...error } = reply;
        return route.fulfill({ status, json: error });
      }
      if (reply.event) {
        s.events.unshift({
          id: String(101 + s.events.length),
          unitId: "",
          ...reply.event,
          at: new Date().toISOString(),
        });
      }
      return ok(reply.ok);
    }

    switch (`${service}.${method}`) {
      case "AuthService.Me":
        return ok({ user: me });
      case "AuthService.Logout":
        s.loggedIn = false;
        return ok();
      case "UnitService.ListUnits":
        return ok({ units: s.units });
      case "UnitService.GetUnit": {
        const unit = s.units.find((u) => u["id"] === body["id"]);
        return unit ? ok({ unit }) : connectError(route, 404, "not_found", "unit not found");
      }
      case "UnitService.ListUnhandledKeys":
        return ok({ keys: UNHANDLED });
      case "PlanService.ListPlans":
        return ok({ plans: s.plans });
      case "PlanService.GetPlan": {
        const plan = s.plans.find((p) => p["id"] === String(body["id"]));
        return plan ? ok({ plan }) : connectError(route, 404, "not_found", "plan not found");
      }
      case "PlanService.ApprovePlan": {
        const plan = s.plans.find((p) => p["id"] === String(body["id"]));
        if (!plan) return connectError(route, 404, "not_found", "plan not found");
        if (plan["status"] !== "PLAN_STATUS_HELD") {
          return connectError(route, 400, "failed_precondition", "plan is not held");
        }
        plan["status"] = "PLAN_STATUS_APPLIED";
        plan["decidedBy"] = me["username"];
        plan["decidedAt"] = new Date().toISOString();
        plan["result"] = {
          results: (plan["changes"] as Json[]).map((_, i) => ({
            changeIndex: i,
            ok: true,
            error: "",
          })),
        };
        for (const u of s.units) if (u["heldPlanId"] === plan["id"]) u["heldPlanId"] = "0";
        s.events.unshift({
          id: String(101 + s.events.length),
          unitId: plan["unitId"],
          kind: "plan.applied",
          message: `Plan ${String(plan["id"])} applied by ${String(me["username"])}`,
          at: new Date().toISOString(),
        });
        return ok({ plan });
      }
      case "EventService.ListEvents":
        return ok({ events: s.events.slice(0, Number(body["limit"]) || 100) });
      case "EventService.WatchEvents":
        // One live event, then the stream ends. The page reconnects with backoff.
        return route.fulfill({
          status: 200,
          headers: { "content-type": "application/connect+json" },
          body: Buffer.concat([
            frame(0, {
              event: {
                id: "500",
                unitId: "lab-8/0",
                kind: "inform.state",
                message: "Live: inform accepted by controller",
                at: new Date().toISOString(),
              },
            }),
            frame(2, {}),
          ]),
        });
      case "UserService.ListUsers":
        return isAdmin
          ? ok({ users: s.users })
          : connectError(route, 403, "permission_denied", "admin only");
      case "UserService.CreateUser": {
        const user = {
          id: String(s.users.length + 1),
          username: body["username"],
          isAdmin: body["isAdmin"] === true,
          createdAt: new Date().toISOString(),
        };
        if (s.users.some((u) => u["username"] === user.username)) {
          return connectError(route, 409, "already_exists", "username already exists");
        }
        s.users.push(user);
        return ok({ user });
      }
      case "UserService.DeleteUser":
        s.users = s.users.filter((u) => u["id"] !== String(body["id"]));
        return ok();
      case "UserService.ChangePassword":
        return ok();
      case "UserService.ListSessions": {
        const uid = String(body["userId"] ?? "0");
        const list = body["allUsers"]
          ? s.sessions
          : uid === "0"
            ? s.sessions.filter((x) => x["userId"] === me["id"] || x["current"])
            : s.sessions.filter((x) => x["userId"] === uid);
        return ok({ sessions: list });
      }
      case "UserService.RevokeSession":
        s.sessions = s.sessions.filter((x) => x["id"] !== body["id"]);
        return ok();
      default:
        return connectError(route, 404, "unimplemented", `${service}.${method} is not mocked`);
    }
  });
  return api;
}
