// SPDX-License-Identifier: BSD-2-Clause
// The ConfigService of the mock API. It behaves like the server for the cases of the tests: the
// secret rules, the etag, some checks and the safety changes that need a confirmation.
import { create, fromJson, toBinary, toJson, type JsonValue } from "@bufbuild/protobuf";
import {
  ConfirmationRequiredSchema,
  SafetyChangeKind,
  TargetSpecSchema,
  type SafetyChange,
  type TargetSpec,
  type UnitSpec,
} from "../src/gen/unibridge/admin/v1/admin_pb";

type Json = Record<string, unknown>;

export const CONFIG_OPTIONS = {
  drivers: [
    {
      name: "remote",
      description: "Forwards to a driver server over ConnectRPC (unix socket or HTTPS)",
    },
    { name: "sim", description: "Simulated in-memory switch for development and tests" },
    { name: "tplink-ess", description: "TP-Link Easy Smart switches (TL-SG108E V6) over ESCP" },
  ],
  models: (
    [
      ["S216150", "UniFi Switch 16 AT-150W", 18],
      ["US16P150", "UniFi Switch 16 POE-150W", 18],
      ["US24", "UniFi Switch 24", 26],
      ["US24P250", "UniFi Switch 24 POE-250W", 26],
      ["US48", "UniFi Switch 48", 52],
      ["US48P500", "UniFi Switch 48 POE-500W", 52],
      ["US6XG150", "UniFi Switch 6 XG PoE", 6],
      ["US8", "UniFi Switch 8", 8],
      ["US8P150", "UniFi Switch 8 POE-150W", 10],
      ["US8P60", "UniFi Switch 8 POE-60W", 8],
      ["USC8", "UniFi Switch 8", 8],
      ["USF5P", "UniFi Switch Flex", 5],
      ["USL16P", "UniFi Switch 16 POE", 18],
      ["USL24", "UniFi Switch 24", 26],
      ["USL48", "UniFi Switch 48", 52],
      ["USL8LP", "UniFi Switch Lite 8 POE", 8],
      ["USM8P", "USW-Ultra", 8],
      ["USMINI", "Unifi Switch Mini", 5],
    ] as const
  )
    .map(([model, display, portCount]) => ({
      model: model as string,
      display: display as string,
      portCount: portCount as number,
      kind: "UNIT_KIND_SWITCH",
    }))
    .concat([
      { model: "UAL6", display: "UniFi 6 Lite", portCount: 0, kind: "UNIT_KIND_ACCESS_POINT" },
    ]),
  gateRules: ["first-push", "wide-change", "mgmt-path", "vlan-removal"],
};

export interface MockTarget {
  spec: TargetSpec;
  etag: string;
  updatedBy: string;
  updatedAt: string;
  problem: string;
}

/** Environment variables that the "server" has. */
const ENV = new Set(["LAB_USER", "LAB_PASSWORD", "BRIDGE_TOKEN"]);

export function makeTargets(now: number): MockTarget[] {
  const at = (ago: number) => new Date(now - ago * 1000).toISOString();
  const gate = { enabled: true, maxPorts: 2, autoApprove: [] };
  const unit = (model: string, protectedPorts: number[]) => ({
    index: 1,
    model,
    mac: "auto",
    serial: "auto",
    ports: { uplink: 1, protected: protectedPorts },
    gate,
  });
  const target = (spec: Json, updatedBy: string, ago: number, problem = ""): MockTarget => ({
    spec: fromJson(TargetSpecSchema, spec as JsonValue),
    etag: `etag-${String(spec["name"])}-1`,
    updatedBy,
    updatedAt: at(ago),
    problem,
  });
  return [
    target(
      {
        name: "lab-5",
        driver: "sim",
        options: { ports: "5", link_flap: "0" },
        poll: "5s",
        unhealthyAfter: 3,
        units: [unit("USMINI", [1])],
      },
      "",
      90_000,
    ),
    target(
      {
        name: "lab-8",
        driver: "tplink-ess",
        address: "192.0.2.12",
        usernameEnv: "LAB_USER",
        password: { stored: true },
        poll: "15s",
        unhealthyAfter: 3,
        units: [unit("US8", [1, 3])],
      },
      "admin",
      300,
    ),
    target(
      {
        name: "rack",
        driver: "remote",
        address: "unix:/run/driver.sock",
        secretOptions: { token: { stored: true } },
        poll: "15s",
        unhealthyAfter: 3,
        units: [unit("US48", [1])],
      },
      "admin",
      86_400,
      "environment variable RACK_USER is not set (username_env)",
    ),
  ];
}

export interface ConfigState {
  targets: MockTarget[];
  fileTargets: string;
}

export type ConfigReply =
  | { ok: Json; event?: { kind: string; message: string } }
  | { status: number; code: string; message: string; details?: { type: string; value: string }[] };

const fail = (status: number, code: string, message: string): ConfigReply => ({
  status,
  code,
  message,
});

export function targetJson(t: MockTarget): Json {
  return {
    spec: toJson(TargetSpecSchema, t.spec),
    etag: t.etag,
    updatedBy: t.updatedBy,
    updatedAt: t.updatedAt,
    problem: t.problem,
  };
}

const portCount = (model: string) =>
  CONFIG_OPTIONS.models.find((m) => m.model === model)?.portCount ?? 0;

/** Applies the secret rules in place. Returns the problems. */
function mergeSecrets(spec: TargetSpec, old: TargetSpec | undefined): string[] {
  const errors: string[] = [];
  const secrets = [
    ["password", spec.password, old?.password] as const,
    ...Object.entries(spec.secretOptions).map(
      ([k, s]) => [`secret_options.${k}`, s, old?.secretOptions[k]] as const,
    ),
  ];
  for (const [path, s, before] of secrets) {
    if (!s) continue;
    if (s.value) {
      s.value = "";
      s.stored = true;
    } else if (s.env) {
      if (!ENV.has(s.env)) errors.push(`${path}.env: environment variable ${s.env} is not set`);
    } else if (s.stored && !before?.stored) {
      errors.push(`${path}: there is no stored value, enter it again`);
    }
  }
  return errors;
}

function check(spec: TargetSpec, others: MockTarget[]): string[] {
  const errors: string[] = [];
  if (/^[a-z]+:\/\/[^/]*@|^[^/]*@/.test(spec.address)) {
    errors.push("address: must not have a user name or password");
  }
  if (!/^[a-z0-9][a-z0-9_-]*$/.test(spec.name)) {
    errors.push(`name "${spec.name}" must match ^[a-z0-9][a-z0-9_-]*$`);
  }
  if (!spec.driver) errors.push("driver is required");
  if (spec.units.length === 0) errors.push("units must not be empty");
  if (spec.usernameEnv && !ENV.has(spec.usernameEnv)) {
    errors.push(`username_env: environment variable ${spec.usernameEnv} is not set`);
  }
  for (const k of Object.keys(spec.options)) {
    if (/token|secret|passw/i.test(k)) {
      errors.push(`options.${k}: this looks like a secret, mark it as a secret`);
    }
  }
  spec.units.forEach((u, i) => {
    const n = portCount(u.model);
    const uplink = u.ports?.uplink ?? 1;
    const accessPoint =
      CONFIG_OPTIONS.models.find((m) => m.model === u.model)?.kind === "UNIT_KIND_ACCESS_POINT";
    if (accessPoint) {
      if (u.ports) {
        errors.push(
          `units[${i}].ports: model "${u.model}" is an access point, it has no ports settings`,
        );
      }
    } else if (uplink > n) {
      errors.push(
        `units[${i}].ports.uplink: port ${uplink} is not a port of ${u.model} (1 to ${n})`,
      );
    }
    if (u.mac === "auto") return;
    for (const t of others) {
      for (const other of t.spec.units) {
        if (other.mac.toLowerCase() === u.mac.toLowerCase()) {
          errors.push(
            `units[${i}].mac: unit ${t.spec.name}/${other.index} has the MAC ${u.mac} already`,
          );
        }
      }
    }
  });
  return errors;
}

/** The fields that the server fills in. */
function canonical(spec: TargetSpec) {
  for (const u of spec.units) {
    const uplink = u.ports?.uplink || 1;
    if (u.ports) {
      u.ports.uplink = uplink;
      u.ports.protected = [...new Set([uplink, ...u.ports.protected])].sort((a, b) => a - b);
    }
  }
}

function safetyChange(
  kind: SafetyChangeKind,
  unitIndex: number,
  field: string,
  before: string,
  after: string,
): SafetyChange {
  return {
    $typeName: "unibridge.admin.v1.SafetyChange",
    kind,
    unitIndex,
    field,
    before,
    after,
  };
}

/** The failed_precondition answer of a request that needs confirmed = true. */
function confirmationRequired(changes: SafetyChange[]): ConfigReply {
  const detail = toBinary(
    ConfirmationRequiredSchema,
    create(ConfirmationRequiredSchema, { changes }),
  );
  return {
    status: 400,
    code: "failed_precondition",
    message: "confirm the safety changes: send the request again with confirmed = true",
    details: [
      {
        type: ConfirmationRequiredSchema.typeName,
        value: Buffer.from(detail).toString("base64"),
      },
    ],
  };
}

/** The gates of new units that do not hold the first push. */
function openGates(units: UnitSpec[]): SafetyChange[] {
  return units.flatMap((u) => {
    if (u.gate?.enabled === false) {
      return [safetyChange(SafetyChangeKind.GATE, u.index, "gate.enabled", "", "false")];
    }
    const rules = u.gate?.autoApprove ?? [];
    if (!rules.includes("first-push")) return [];
    return [
      safetyChange(SafetyChangeKind.GATE, u.index, "gate.auto_approve", "", rules.join(", ")),
    ];
  });
}

function safetyChanges(old: TargetSpec, next: TargetSpec): SafetyChange[] {
  const out: SafetyChange[] = [];
  const add = (...change: Parameters<typeof safetyChange>) => {
    out.push(safetyChange(...change));
  };
  const device = (field: string, before: string, after: string) => {
    if (before !== after) add(SafetyChangeKind.DEVICE, 0, field, before, after);
  };
  device("driver", old.driver, next.driver);
  device("address", old.address, next.address);
  for (const k of new Set([...Object.keys(old.options), ...Object.keys(next.options)])) {
    device(`options.${k}`, old.options[k] ?? "", next.options[k] ?? "");
  }
  const list = (u: UnitSpec) => (u.ports?.protected ?? []).join(", ");
  const map = (u: UnitSpec) =>
    Object.entries(u.ports?.map ?? {})
      .map(([k, v]) => `${k}:${v}`)
      .join(", ") || "same numbers";
  for (const u of old.units) {
    const v = next.units.find((x) => x.index === u.index);
    if (!v) {
      add(SafetyChangeKind.UNIT_REMOVED, u.index, "units", u.model, "");
      continue;
    }
    const identity = (field: "model" | "mac" | "serial") => {
      if (u[field] !== v[field]) {
        add(SafetyChangeKind.IDENTITY, u.index, field, u[field], v[field]);
      }
    };
    identity("model");
    identity("mac");
    identity("serial");
    if (u.ports?.uplink !== v.ports?.uplink) {
      add(
        SafetyChangeKind.UPLINK,
        u.index,
        "ports.uplink",
        `${u.ports?.uplink}`,
        `${v.ports?.uplink}`,
      );
    }
    if (list(u) !== list(v)) {
      add(SafetyChangeKind.PROTECTED_PORTS, u.index, "ports.protected", list(u), list(v));
    }
    if (map(u) !== map(v)) add(SafetyChangeKind.PORT_MAP, u.index, "ports.map", map(u), map(v));
    if (u.gate?.enabled !== false && v.gate?.enabled === false) {
      add(SafetyChangeKind.GATE, u.index, "gate.enabled", "true", "false");
    }
    if ((v.gate?.maxPorts ?? 0) > (u.gate?.maxPorts ?? 0)) {
      add(
        SafetyChangeKind.GATE,
        u.index,
        "gate.max_ports",
        `${u.gate?.maxPorts}`,
        `${v.gate?.maxPorts}`,
      );
    }
  }
  out.push(...openGates(next.units.filter((u) => !old.units.some((x) => x.index === u.index))));
  return out;
}

export function configCall(
  state: ConfigState,
  method: string,
  body: Json,
  user: string,
): ConfigReply {
  const find = (name: string) => state.targets.find((t) => t.spec.name === name);
  const invalid = (errors: string[]) => fail(400, "invalid_argument", errors.join("\n"));
  const saved = (t: MockTarget) => {
    t.updatedBy = user;
    t.updatedAt = new Date().toISOString();
    t.etag = `${t.etag}+`;
    t.problem = "";
  };
  switch (method) {
    case "ListTargets":
      return { ok: { targets: state.targets.map(targetJson), fileTargets: state.fileTargets } };
    case "GetConfigOptions":
      return { ok: CONFIG_OPTIONS };
    case "CreateTarget": {
      const spec = fromJson(TargetSpecSchema, body["spec"] as JsonValue);
      if (find(spec.name)) {
        return fail(409, "already_exists", "a target with this name exists already");
      }
      const errors = [...mergeSecrets(spec, undefined), ...check(spec, state.targets)];
      if (errors.length > 0) return invalid(errors);
      canonical(spec);
      const open = openGates(spec.units);
      if (open.length > 0 && !body["confirmed"]) return confirmationRequired(open);
      const t = { spec, etag: `etag-${spec.name}-1`, updatedBy: "", updatedAt: "", problem: "" };
      saved(t);
      state.targets.push(t);
      state.targets.sort((a, b) => a.spec.name.localeCompare(b.spec.name));
      return {
        ok: { target: targetJson(t) },
        event: { kind: "config.created", message: `target ${spec.name} created by ${user}` },
      };
    }
    case "UpdateTarget": {
      const spec = fromJson(TargetSpecSchema, body["spec"] as JsonValue);
      const t = find(spec.name);
      if (!t) return fail(404, "not_found", "target not found");
      if (t.etag !== body["etag"]) {
        return fail(409, "aborted", "someone else changed this target, load it again");
      }
      const others = state.targets.filter((x) => x !== t);
      const errors = [...mergeSecrets(spec, t.spec), ...check(spec, others)];
      if (errors.length > 0) return invalid(errors);
      canonical(spec);
      const changes = safetyChanges(t.spec, spec);
      if (changes.length > 0 && !body["confirmed"]) return confirmationRequired(changes);
      t.spec = spec;
      saved(t);
      return {
        ok: { target: targetJson(t) },
        event: { kind: "config.updated", message: `target ${spec.name} changed by ${user}` },
      };
    }
    case "DeleteTarget": {
      const t = find(String(body["name"]));
      if (!t) return fail(404, "not_found", "target not found");
      if (t.etag !== body["etag"]) {
        return fail(409, "aborted", "someone else changed this target, load it again");
      }
      if (!body["confirmed"]) {
        return confirmationRequired(
          t.spec.units.map((u) =>
            safetyChange(SafetyChangeKind.UNIT_REMOVED, u.index, "units", u.model, ""),
          ),
        );
      }
      state.targets = state.targets.filter((x) => x !== t);
      return {
        ok: {},
        event: { kind: "config.deleted", message: `target ${t.spec.name} deleted by ${user}` },
      };
    }
    default:
      return fail(404, "unimplemented", `ConfigService.${method} is not mocked`);
  }
}
