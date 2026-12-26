// SPDX-License-Identifier: BSD-2-Clause
// The state of the target form and the mapping between it and the protobuf TargetSpec. A secret
// that the user types lives only in this state.
import { create, equals, type MessageInitShape } from "@bufbuild/protobuf";
import type { Duration, DurationSchema } from "@bufbuild/protobuf/wkt";
import {
  SecretSchema,
  TargetSpecSchema,
  type Secret,
  type TargetSpec,
  type UnitSpec,
} from "@/gen/unibridge/admin/v1/admin_pb";
import { defaultPortModel, type PortsForm } from "@/lib/port-rules";

export const NAME_PATTERN = /^[a-z0-9][a-z0-9_-]*$/;
export const ENV_PATTERN = /^[A-Z_][A-Z0-9_]*$/;
/** Option names that the server treats as secret, so the form marks them by itself. */
export const SECRET_NAME_PATTERN = /token|secret|passw|key|psk/i;

export const DEFAULT_MODEL = "US8";
export const DEFAULT_MAX_PORTS = 2;
export const DEFAULT_POLL_SECONDS = 15;
export const DEFAULT_UNHEALTHY_AFTER = 3;

export type SecretMode = "none" | "stored" | "env";

export interface SecretForm {
  mode: SecretMode;
  env: string;
  /** The server has a stored value for this secret (from the loaded spec). */
  hasStored: boolean;
  /** The user types a new value in place of the stored one. */
  replacing: boolean;
  /** The typed value. */
  value: string;
}

export interface OptionForm {
  /** Stable key of the row. */
  id: number;
  name: string;
  secret: boolean;
  /** Value of an option that is not a secret. */
  value: string;
  /** The plain value on the server. It comes back when the user turns "Secret" on and off. */
  loadedValue: string;
  /** Value of a secret option. */
  secretValue: SecretForm;
}

export interface GateForm {
  enabled: boolean;
  maxPorts: string;
  autoApprove: string[];
}

export interface UnitForm {
  /** Stable key of the block. */
  id: number;
  /** The unit exists on the server, so its index cannot change. */
  stored: boolean;
  index: string;
  model: string;
  /** The model is an access point: the unit has no ports settings. `ports` keeps the values of the form. */
  accessPoint: boolean;
  macAuto: boolean;
  mac: string;
  serialAuto: boolean;
  serial: string;
  ports: PortsForm;
  gate: GateForm;
}

export interface TargetForm {
  name: string;
  driver: string;
  address: string;
  usernameMode: "text" | "env";
  username: string;
  usernameEnv: string;
  password: SecretForm;
  options: OptionForm[];
  /** Seconds. */
  poll: string;
  unhealthyAfter: string;
  units: UnitForm[];
}

let lastId = 0;
/** Keys for list rows. */
export const nextId = () => ++lastId;

export function emptySecret(): SecretForm {
  return { mode: "none", env: "", hasStored: false, replacing: false, value: "" };
}

export function emptyOption(): OptionForm {
  return {
    id: nextId(),
    name: "",
    secret: false,
    value: "",
    loadedValue: "",
    secretValue: emptySecret(),
  };
}

export function newUnit(index: number, model = DEFAULT_MODEL, accessPoint = false): UnitForm {
  return {
    id: nextId(),
    stored: false,
    index: String(index),
    model,
    accessPoint,
    macAuto: true,
    mac: "",
    serialAuto: true,
    serial: "",
    ports: defaultPortModel(),
    gate: { enabled: true, maxPorts: String(DEFAULT_MAX_PORTS), autoApprove: [] },
  };
}

/** The first free unit index. */
export function nextIndex(units: UnitForm[]): number {
  const used = new Set(units.map((u) => Number(u.index)));
  let i = 1;
  while (used.has(i)) i++;
  return i;
}

export function blankForm(driver = ""): TargetForm {
  return {
    name: "",
    driver,
    address: "",
    usernameMode: "text",
    username: "",
    usernameEnv: "",
    password: emptySecret(),
    options: [],
    poll: String(DEFAULT_POLL_SECONDS),
    unhealthyAfter: String(DEFAULT_UNHEALTHY_AFTER),
    units: [newUnit(1)],
  };
}

function secretForm(s: Secret | undefined): SecretForm {
  if (s?.env) return { ...emptySecret(), mode: "env", env: s.env };
  if (s?.stored) return { ...emptySecret(), mode: "stored", hasStored: true };
  return emptySecret();
}

/** The message of a secret in a request, or undefined for no secret. */
export function secretSpec(s: SecretForm): Secret | undefined {
  switch (s.mode) {
    case "env":
      return create(SecretSchema, { env: s.env.trim() });
    case "stored":
      if (s.hasStored && !s.replacing) return create(SecretSchema, { stored: true });
      return create(SecretSchema, { value: s.value });
    default:
      return undefined;
  }
}

function secondsText(d: Duration | undefined): string {
  if (!d) return String(DEFAULT_POLL_SECONDS);
  return String(Number(d.seconds) + d.nanos / 1e9);
}

function durationOf(text: string): MessageInitShape<typeof DurationSchema> | undefined {
  const n = Number(text);
  if (text.trim() === "" || !Number.isFinite(n)) return undefined;
  const seconds = Math.trunc(n);
  return { seconds: BigInt(seconds), nanos: Math.round((n - seconds) * 1e9) };
}

/** An integer from a text field; 0 (the default of the server) when the text is not one. */
function int(text: string): number {
  const n = Number(text);
  return Number.isInteger(n) ? n : 0;
}

function unitForm(u: UnitSpec): UnitForm {
  const map = u.ports?.map ?? {};
  return {
    id: nextId(),
    stored: true,
    index: String(u.index),
    model: u.model,
    accessPoint: !u.ports, // the server sends the ports of each switch unit
    macAuto: u.mac === "auto",
    mac: u.mac === "auto" ? "" : u.mac,
    serialAuto: u.serial === "auto",
    serial: u.serial === "auto" ? "" : u.serial,
    ports: {
      uplink: u.ports?.uplink || 1,
      protected: [...(u.ports?.protected ?? [])],
      mapOn: Object.keys(map).length > 0,
      map: Object.fromEntries(Object.entries(map).map(([k, v]) => [Number(k), String(v)])),
    },
    gate: {
      enabled: u.gate?.enabled ?? true,
      maxPorts: String(u.gate?.maxPorts || DEFAULT_MAX_PORTS),
      autoApprove: [...(u.gate?.autoApprove ?? [])],
    },
  };
}

export function formFromSpec(spec: TargetSpec): TargetForm {
  const options: OptionForm[] = [
    ...Object.entries(spec.options).map(([name, value]) => ({
      ...emptyOption(),
      name,
      value,
      loadedValue: value,
    })),
    ...Object.entries(spec.secretOptions).map(([name, s]) => ({
      ...emptyOption(),
      name,
      secret: true,
      secretValue: secretForm(s),
    })),
  ].sort((a, b) => a.name.localeCompare(b.name));
  return {
    name: spec.name,
    driver: spec.driver,
    address: spec.address,
    usernameMode: spec.usernameEnv ? "env" : "text",
    username: spec.username,
    usernameEnv: spec.usernameEnv,
    password: secretForm(spec.password),
    options,
    poll: secondsText(spec.poll),
    unhealthyAfter: String(spec.unhealthyAfter || DEFAULT_UNHEALTHY_AFTER),
    units: spec.units.map(unitForm),
  };
}

function portSpec(p: PortsForm) {
  return {
    uplink: p.uplink,
    protected: p.protected,
    map: p.mapOn
      ? Object.fromEntries(
          Object.entries(p.map)
            .filter(([, v]) => v.trim() !== "")
            .map(([k, v]) => [Number(k), int(v)]),
        )
      : {},
  };
}

export function toSpec(f: TargetForm): TargetSpec {
  const options: Record<string, string> = {};
  const secretOptions: Record<string, Secret> = {};
  for (const o of f.options) {
    const name = o.name.trim();
    if (!o.secret) {
      options[name] = o.value;
      continue;
    }
    const s = secretSpec(o.secretValue);
    if (s) secretOptions[name] = s;
  }
  return create(TargetSpecSchema, {
    name: f.name,
    driver: f.driver,
    address: f.address,
    username: f.usernameMode === "text" ? f.username : "",
    usernameEnv: f.usernameMode === "env" ? f.usernameEnv.trim() : "",
    password: secretSpec(f.password),
    options,
    secretOptions,
    poll: durationOf(f.poll),
    unhealthyAfter: int(f.unhealthyAfter),
    units: f.units.map((u) => ({
      index: int(u.index),
      model: u.model,
      mac: u.macAuto ? "auto" : u.mac.trim(),
      serial: u.serialAuto ? "auto" : u.serial.trim(),
      ports: u.accessPoint ? undefined : portSpec(u.ports),
      gate: {
        enabled: u.gate.enabled,
        maxPorts: int(u.gate.maxPorts),
        autoApprove: u.gate.autoApprove,
      },
    })),
  });
}

/** True when a save would send something else than the loaded form. */
export function isChanged(initial: TargetForm, now: TargetForm): boolean {
  // Two rows can have the same name or no name yet, then they are one entry of the spec.
  return (
    initial.options.length !== now.options.length ||
    !equals(TargetSpecSchema, toSpec(initial), toSpec(now))
  );
}

/** A copy of the form without the values that the user typed for secrets. */
export function withoutSecrets(f: TargetForm): TargetForm {
  const clean = (s: SecretForm): SecretForm => ({ ...s, value: "" });
  return {
    ...f,
    password: clean(f.password),
    options: f.options.map((o) => ({ ...o, secretValue: clean(o.secretValue) })),
  };
}
