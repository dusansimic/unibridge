// SPDX-License-Identifier: BSD-2-Clause
import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { describe, expect, it } from "vitest";
import {
  InformState,
  PlanSchema,
  PlanStatus,
  UnitHealth,
  UnitKind,
  UnitSchema,
} from "@/gen/unibridge/admin/v1/admin_pb";
import { portDescription } from "@/components/port-strip";
import { ChangeKind, PortConfigSchema } from "@/gen/unibridge/model/v1/model_pb";
import { mapPlan, mapUnit } from "@/lib/map";
import { accessPointMsg } from "@/test/access-point";

const at = new Date("2026-03-01T10:00:00Z");

function unitMsg() {
  return create(UnitSchema, {
    id: "lab-8/0",
    name: "lab-8",
    target: "lab-8",
    driver: "sim",
    model: "US8",
    modelDisplay: "UniFi Switch 8",
    mac: "02:00:00:00:00:01",
    serial: "020000000001",
    health: UnitHealth.HEALTHY,
    informState: InformState.DEFAULT,
    adopted: false,
    lastInform: timestampFromDate(at),
    heldPlanId: 41n,
    controllerUrl: "https://unifi.example",
    portMap: { uplink: 1, protected: [1], profilePortCount: 8 },
    switchInfo: {
      portCount: 2,
      ports: [{ index: 1, name: "uplink" }, { index: 2 }],
      caps: { vlan8021q: true, vlanMax: 32, byteCounters: false },
    },
    snapshot: {
      at: timestampFromDate(at),
      ports: [
        {
          index: 1,
          linkUp: true,
          speedMbps: 1000,
          fullDuplex: true,
          enabled: true,
          rxPackets: 12n,
          txErrors: 2n,
        },
        { index: 2, linkUp: false, enabled: false },
      ],
      config: {
        vlans: [
          { id: 1, name: "Default" },
          { id: 10, name: "Servers" },
        ],
        ports: [
          { index: 1, pvid: 1, untagged: [1], tagged: [10] },
          { index: 2, pvid: 10, untagged: [10] },
        ],
      },
    },
  });
}

describe("mapUnit", () => {
  const v = mapUnit(unitMsg());

  it("maps scalars and enums", () => {
    expect(v.id).toBe("lab-8/0");
    expect(v.health).toBe("healthy");
    expect(v.informState).toBe("pending");
    expect(v.heldPlanId).toBe(41);
    expect(v.lastInform?.toISOString()).toBe(at.toISOString());
    expect(v.lastCollect).toBeNull();
    expect(v.controllerUrl).toBe("https://unifi.example");
  });

  it("merges switch_info with the snapshot into ports", () => {
    expect(v.ports.map((p) => p.index)).toEqual([1, 2]);
    expect(v.ports[0]).toMatchObject({
      linkUp: true,
      speedMbps: 1000,
      isUplink: true,
      isProtected: true,
      label: "uplink",
      pvid: 1,
    });
    expect(v.ports[1]).toMatchObject({ linkUp: false, enabled: false, label: "Port 2", pvid: 10 });
  });

  it("converts counters from bigint", () => {
    expect(v.portStats?.[0]).toMatchObject({ rxPackets: 12, txErrors: 2, fullDuplex: true });
  });

  it("maps vlans, membership and capabilities", () => {
    expect(v.vlans).toEqual([
      { id: 1, name: "Default" },
      { id: 10, name: "Servers" },
    ]);
    expect(v.membership[0]).toEqual({ index: 1, pvid: 1, untagged: [1], tagged: [10] });
    expect(v.capabilities["vlan_8021q"]).toBe(true);
    expect(v.capabilities["vlan_max"]).toBe(32);
    expect(v.capabilities["byte_counters"]).toBe(false);
  });

  it("shows no PVID for a port in no VLAN", () => {
    const msg = unitMsg();
    msg.snapshot!.config!.ports[1] = create(PortConfigSchema, { index: 2, noVlan: true });
    const none = mapUnit(msg);
    expect(none.membership[1]).toEqual({ index: 2, pvid: 0, untagged: [], tagged: [] });
    expect(none.ports[1]?.pvid).toBe(0);
    expect(portDescription(none.ports[1]!)).toContain("PVID none");
  });

  it("copes with a unit that has no snapshot yet", () => {
    const bare = mapUnit(create(UnitSchema, { id: "a/0", health: UnitHealth.STARTING }));
    expect(bare.ports).toEqual([]);
    expect(bare.name).toBe("a/0");
    expect(bare.health).toBe("starting");
    expect(bare.capabilities).toEqual({});
  });
});

describe("mapUnit of an access point", () => {
  const v = mapUnit(accessPointMsg());
  const wifi = v.wireless!;

  it("sets the kind; an old server has only switches", () => {
    expect(v.kind).toBe("wireless");
    expect(v.ports).toEqual([]);
    expect(mapUnit(unitMsg()).kind).toBe("switch");
    expect(mapUnit(unitMsg()).wireless).toBeUndefined();
  });

  it("merges radio facts, state and config", () => {
    expect(wifi.country).toBe("DE");
    expect(wifi.radios[0]).toEqual({
      index: 1,
      name: "radio0",
      band: "2.4 GHz",
      up: true,
      channel: 6,
      widthMhz: 20,
      txPowerDbm: 20,
      noiseDbm: -95,
      utilization: 0,
      channelAuto: true,
      txPowerAuto: true,
    });
    // A fixed channel and a TX power that is not managed are not automatic.
    expect(wifi.radios[1]).toMatchObject({
      band: "5 GHz",
      up: false,
      channel: 0,
      utilization: null,
      channelAuto: false,
      txPowerAuto: false,
    });
  });

  it("groups a WLAN of several radios only when its settings are equal", () => {
    expect(wifi.wlans.map((w) => [w.ssid, w.security, w.radios.map((r) => r.radio)])).toEqual([
      ["Home", "wpa2", [1, 2]],
      ["Odd", "unknown", [1]],
      ["Split", "open", [1]],
      ["Split", "wpa3", [2]],
      ["by-hand", "unknown", [1]],
    ]);
    const home = wifi.wlans[0]!;
    expect(home.radios[0]).toMatchObject({ up: true, rxBytes: 2048, txBytes: 4096, clients: 1 });
    expect(home.radios[1]).toMatchObject({ up: false, clients: 1 });
    expect(wifi.wlans[1]).toMatchObject({ hidden: true, clientIsolation: true });
    expect(wifi.wlans[1]?.radios[0]?.up).toBeNull();
    // Not made by unibridge: no id and no settings.
    expect(wifi.wlans[4]).toMatchObject({ id: "", vlan: null });
  });

  it("sorts clients by WLAN, then MAC, with the WLAN name and band", () => {
    expect(wifi.clients.map((c) => [c.ssid, c.mac, c.band])).toEqual([
      ["Home", "02:00:00:00:00:01", "2.4 GHz"],
      ["Home", "02:00:00:00:00:02", "5 GHz"],
      ["Split", "02:00:00:00:00:03", "2.4 GHz"],
    ]);
    expect(wifi.clients[1]).toMatchObject({ connectedSeconds: 3700, rxRateKbps: 433_300 });
  });

  it("maps the wireless capabilities", () => {
    expect(v.capabilities).toMatchObject({
      max_wlans_per_radio: "not known",
      wpa3: true,
      hidden: false,
      vlan: true,
      vlan_ids: "untagged, 20",
    });
    const vlanIds = (caps: { vlan: boolean; vlanIds?: number[] }) => {
      const msg = accessPointMsg();
      Object.assign(msg.wirelessInfo!.caps!, { vlanIds: [], ...caps });
      return mapUnit(msg).capabilities["vlan_ids"];
    };
    expect(vlanIds({ vlan: true })).toBe("every VLAN");
    expect(vlanIds({ vlan: false })).toBe("untagged");
    expect(v.capabilities["vlan_8021q"]).toBeUndefined();
  });

  it("copes with a unit that has no snapshot or no info yet", () => {
    const early = mapUnit(accessPointMsg({})).wireless!;
    expect(early.radios.map((r) => r.up)).toEqual([null, null]);
    expect(early.wlans).toEqual([]);
    const bare = mapUnit(create(UnitSchema, { id: "a/1", kind: UnitKind.ACCESS_POINT }));
    expect(bare.wireless).toEqual({
      known: false,
      country: "",
      radios: [],
      wlans: [],
      clients: [],
      counters: false,
    });
    expect(bare.capabilities).toEqual({});
  });
});

describe("mapPlan of Wi-Fi changes", () => {
  it("knows the kinds 12 to 23", () => {
    const kinds = Array.from({ length: 12 }, (_, i) => ({ kind: (12 + i) as ChangeKind }));
    const plan = mapPlan(create(PlanSchema, { changes: kinds }));
    expect(plan.changes.map((c) => c.kind)).toEqual([
      "WLAN_CREATE",
      "WLAN_DELETE",
      "WLAN_SSID",
      "WLAN_SECURITY",
      "WLAN_PASSPHRASE",
      "WLAN_VLAN",
      "WLAN_OPTION",
      "RADIO_ENABLE",
      "RADIO_CHANNEL",
      "RADIO_WIDTH",
      "RADIO_TX_POWER",
      "WIFI_COUNTRY",
    ]);
  });

  it("keeps the number of a kind that it does not know, and never calls it System", () => {
    const plan = mapPlan(
      create(PlanSchema, { changes: [{ kind: 99 as ChangeKind }, { radio: 2, wlan: "w" }] }),
    );
    expect(plan.changes.map((c) => [c.kind, c.kindNumber])).toEqual([
      ["UNKNOWN", 99],
      ["UNKNOWN", 0],
    ]);
    expect(plan.changes[1]).toMatchObject({ radio: 2, wlan: "w" });
  });
});

describe("mapPlan", () => {
  const plan = mapPlan(
    create(PlanSchema, {
      id: 7n,
      unitId: "lab-8/0",
      cfgversion: "abc",
      status: PlanStatus.AUTO_APPLIED,
      changes: [
        {
          kind: ChangeKind.PORT_PVID,
          port: 3,
          vlan: 10,
          field: "pvid",
          oldValue: "1",
          newValue: "10",
        },
        { kind: ChangeKind.VLAN_DELETE, vlan: 30, tags: ["vlan-in-use"] },
      ],
      gateReasons: ["first-push", "something-new"],
      commitErrors: [{ key: "k", message: "unsupported" }],
      createdAt: timestampFromDate(at),
      decidedBy: "admin",
      result: { results: [{ changeIndex: 1, ok: false, error: "refused" }] },
    }),
  );

  it("maps status, kinds, indexes and tags", () => {
    expect(plan.id).toBe(7);
    expect(plan.status).toBe("auto-applied");
    expect(plan.changes.map((c) => [c.kind, c.index])).toEqual([
      ["PORT_PVID", 0],
      ["VLAN_DELETE", 1],
    ]);
    expect(plan.changes[1]?.tags).toEqual(["vlan-in-use"]);
  });

  it("keeps every gate reason, including unknown ones", () => {
    expect(plan.gateReasons).toEqual(["first-push", "something-new"]);
  });

  it("maps commit errors, results and decision", () => {
    expect(plan.commitErrors).toEqual([{ key: "k", message: "unsupported" }]);
    expect(plan.results).toEqual([{ changeIndex: 1, ok: false, error: "refused" }]);
    expect(plan.decidedBy).toBe("admin");
    expect(plan.decidedAt).toBeUndefined();
  });
});
