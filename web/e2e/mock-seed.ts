// SPDX-License-Identifier: BSD-2-Clause
// The SeedService of the mock API. It follows the server for the cases of the tests: a plan per
// selection, a digest that must still match, and the result of each write.
import type { ConfigReply } from "./mock-config";
import type { MockController } from "./mock-controller";

type Json = Record<string, unknown>;

/** How the next ApplySeed ends. "lost": the writes are done, but no answer arrives. */
export type ApplyMode = "ok" | "partial" | "unknown" | "lost";

export interface MockSeed {
  /** Changes when the switch or UniFi changes: older digests become stale. */
  version: number;
  applyMode: ApplyMode;
  /** A switch with 48 ports, to check long plans. */
  big: boolean;
  /** The safety gate of the switch is off. */
  gateOff: boolean;
  seeds: Json[];
}

export function makeSeedState(): MockSeed {
  return { version: 1, applyMode: "ok", big: false, gateOff: false, seeds: [] };
}

interface PortSpec {
  port: number;
  /** VLANs that need a new network before this port can be written. */
  needs: number[];
  native: string;
  tagged?: string[];
  disable?: boolean;
  speed?: number;
}

const SMALL: PortSpec[] = [
  { port: 2, needs: [], native: "Servers" },
  { port: 3, needs: [20], native: "Servers", tagged: ["VLAN 20"] },
  { port: 4, needs: [20], native: "VLAN 20" },
  { port: 5, needs: [20, 30], native: "VLAN 20", tagged: ["VLAN 30"] },
  { port: 6, needs: [], native: "", disable: true },
  { port: 8, needs: [30], native: "VLAN 30", speed: 100 },
];

const BIG: PortSpec[] = Array.from({ length: 47 }, (_, i) => ({
  port: i + 2,
  needs: i % 2 ? [20] : [],
  native: i % 2 ? "VLAN 20" : "Servers",
}));

const MISSING = [
  { vlan: 20, name: "VLAN 20" },
  { vlan: 30, name: "VLAN 30" },
  { vlan: 99, name: "VLAN 99", problem: "two networks in UniFi have VLAN 99" },
];

const field = (name: string, before: string, after: string) => ({ name, before, after });

function portFields(p: PortSpec): Json[] {
  if (p.disable) {
    return [
      field("native_networkconf_id", "Default", "none"),
      field("tagged_vlan_mgmt", "auto", "block_all"),
      field("forward", "all", "disabled"),
    ];
  }
  const out = [
    field("native_networkconf_id", "Default", p.native),
    field("tagged_vlan_mgmt", "auto", p.tagged ? "custom" : "block_all"),
    field("forward", "all", p.tagged ? "customize" : "native"),
  ];
  if (p.tagged) {
    out.push(field("excluded_networkconf_ids", "", "Default, Guests, Management and cameras"));
  }
  if (p.speed) {
    out.push(field("autoneg", "true", "false"), field("speed", "", String(p.speed)));
    out.push(field("full_duplex", "", "true"));
  }
  return out;
}

function change(kind: string, port: number, fieldName: string, oldValue: string, newValue: string) {
  return { kind: `CHANGE_KIND_PORT_${kind}`, port, field: fieldName, oldValue, newValue };
}

function makePlan(
  state: MockSeed,
  controller: MockController,
  unitId: string,
  createVlans: number[],
) {
  const specs = state.big ? BIG : SMALL;
  const missing = state.big ? MISSING.slice(0, 1) : MISSING;
  const ready = (p: PortSpec) => p.needs.every((v) => createVlans.includes(v));
  const written = specs.filter(ready);
  const skipped = specs
    .filter((p) => !ready(p))
    .map((p) => ({
      port: p.port,
      unifiPort: p.port,
      reasons: p.needs
        .filter((v) => !createVlans.includes(v))
        .map((v) => `VLAN ${v} has no network in UniFi`),
    }));
  if (!state.big) {
    skipped.unshift({ port: 1, unifiPort: 1, reasons: ["protected port"] });
    skipped.push({ port: 7, unifiPort: 7, reasons: ["VLAN 99 has no usable network"] });
  }
  return {
    unitId,
    digest: `digest-${state.version}-${createVlans.join("-")}`,
    controllerUrl: controller.url,
    site: controller.site,
    deviceName: "Lab switch",
    missingVlans: missing.map((v) => ({
      ...v,
      ports: v.vlan === 99 ? [7] : specs.filter((p) => p.needs.includes(v.vlan)).map((p) => p.port),
      create: createVlans.includes(v.vlan),
    })),
    changes: specs.flatMap((p) =>
      p.disable
        ? [change("ENABLE", p.port, "enabled", "enabled", "disabled")]
        : [change("PVID", p.port, "pvid", "1", p.native === "Servers" ? "10" : "20")],
    ),
    writes: [
      ...createVlans.map((vlan) => ({
        vlan,
        fields: [
          field("name", "", `VLAN ${vlan}`),
          field("purpose", "", "vlan-only"),
          field("vlan", "", String(vlan)),
        ],
      })),
      ...written.map((p) => ({ port: p.port, unifiPort: p.port, fields: portFields(p) })),
    ],
    skipped,
    notes: ["The switch mirrors port 2 to port 3. The mirror is not copied."],
    firstPushHeld: !state.gateOff,
  };
}

function seedStatus(mode: ApplyMode): string {
  return mode === "partial" || mode === "unknown" ? "SEED_STATUS_FAILED" : "SEED_STATUS_APPLIED";
}

/** The first write is done; then one fails or has no answer and the rest is not sent. */
function writeStatus(mode: ApplyMode, i: number): Json {
  if (mode === "ok" || mode === "lost" || i === 0) return { status: "SEED_WRITE_STATUS_DONE" };
  if (i > 1) return { status: "SEED_WRITE_STATUS_SKIPPED" };
  return mode === "partial"
    ? { status: "SEED_WRITE_STATUS_FAILED", error: "the console refused: api.err.VlanUsed" }
    : { status: "SEED_WRITE_STATUS_UNKNOWN", error: "no answer from the console" };
}

const fail = (status: number, code: string, message: string): ConfigReply => ({
  status,
  code,
  message,
});

export function seedCall(
  state: { seed: MockSeed; controller: MockController | null; units: Json[] },
  method: string,
  body: Json,
  user: string,
): ConfigReply {
  const s = state.seed;
  const unitId = String(body["unitId"] ?? "");
  if (method === "ListSeeds") {
    return { ok: { seeds: s.seeds.filter((x) => x["unitId"] === unitId) } };
  }
  const unit = state.units.find((u) => u["id"] === unitId);
  if (!unit) return fail(404, "not_found", "unit not found");
  if (!state.controller) {
    return fail(400, "failed_precondition", "there is no connection to the controller API");
  }
  if (unit["firstPushDone"]) return fail(400, "failed_precondition", "the first push is done");
  const createVlans = ((body["createVlans"] ?? []) as number[]).slice().sort((a, b) => a - b);
  const plan = makePlan(s, state.controller, unitId, createVlans);
  switch (method) {
    case "PlanSeed":
      return { ok: { plan } };
    case "ApplySeed": {
      if (body["digest"] !== plan.digest) {
        return fail(409, "aborted", "the plan changed: make a new one");
      }
      const mode = s.applyMode;
      const now = new Date().toISOString();
      const seed = {
        id: String(s.seeds.length + 1),
        unitId,
        status: seedStatus(mode),
        writes: plan.writes.map((w, i) => ({ ...w, ...writeStatus(mode, i) })),
        error:
          mode === "partial" || mode === "unknown" ? "a write failed: the rest is not sent" : "",
        createdBy: user,
        createdAt: now,
        finishedAt: now,
      };
      s.seeds.unshift(seed);
      s.version++;
      if (mode === "lost") return fail(503, "unavailable", "upstream timeout");
      const writes = plan.writes.length;
      return {
        ok: { seed },
        event: {
          kind: seed.status === "SEED_STATUS_FAILED" ? "seed.failed" : "seed.applied",
          message: `seed with ${writes} writes by ${user}`,
        },
      };
    }
    default:
      return fail(404, "unimplemented", `SeedService.${method} is not mocked`);
  }
}
