// SPDX-License-Identifier: BSD-2-Clause
// Field errors of the target form: the client checks, and the field of a server message. A field
// is named as in the server messages, for example "units[0].ports.uplink" or "options.token".
import { ENV_PATTERN, NAME_PATTERN, type SecretForm, type TargetForm } from "@/lib/config-form";
import { MAX_INT, portMapProblem } from "@/lib/port-rules";

export type FieldErrors = Record<string, string>;

const UNIT_PATH =
  /^units\[\d+\](?:\.(?:ports\.(?:uplink|protected|map)|gate\.(?:enabled|max_ports|auto_approve)|index|model|mac|serial))?(?=[:\s]|$)/;
const OPTION_PATH = /^(?:secret_options|options)\.(.+?)(?:\.env)?:\s/;
const TOP_PATH =
  /^(name|driver|address|username_env|username|password|poll|unhealthy_after|units|options|secret_options)(?:\.env)?(?=[:\s]|$)/;
/** toConfig puts the field last: "environment variable X is not set (password.env)". */
const SUFFIX_PATH = /\((?:credentials\.)?([a-z_]+(?:\.[^()\s]+)?)\)$/;

function normalize(path: string): string {
  const p = path.replace(/\.env$/, "").replace(/^secret_options\b/, "options");
  if (p === "username_env" || p === "password_env") return p.replace("_env", "");
  return p;
}

/** The field of one line of a server message, or undefined when the line names none. */
export function errorPath(line: string): string | undefined {
  const unit = UNIT_PATH.exec(line);
  if (unit) return unit[0];
  const option = OPTION_PATH.exec(line);
  if (option) return `options.${option[1]}`;
  const top = TOP_PATH.exec(line);
  if (top) return normalize(top[1]!);
  if (line.startsWith("driver: unknown driver")) return "driver";
  const suffix = SUFFIX_PATH.exec(line);
  if (suffix) return normalize(suffix[1]!);
  return undefined;
}

/** Splits a server message (one line for each problem) into lines and field errors. */
export function serverErrors(message: string): { lines: string[]; fields: FieldErrors } {
  const lines = message.split("\n").filter((l) => l.trim() !== "");
  const fields: FieldErrors = {};
  for (const line of lines) {
    const path = errorPath(line);
    if (!path) continue;
    fields[path] = fields[path] ? `${fields[path]}\n${line}` : line;
  }
  return { lines, fields };
}

const MAC_PATTERN =
  /^(?:[0-9a-f]{2}([:-])(?:[0-9a-f]{2}\1){4}[0-9a-f]{2}|[0-9a-f]{4}\.[0-9a-f]{4}\.[0-9a-f]{4})$/i;

/** The problem of a number field, or undefined. */
function countError(text: string): string | undefined {
  const n = Number(text);
  if (text.trim() === "" || !Number.isInteger(n) || n < 1) return "Enter 1 or more";
  return n > MAX_INT ? "The number is too large" : undefined;
}

export interface ValidateContext {
  create: boolean;
  /** The loaded form: the server accepts an old variable name that did not change. */
  initial: TargetForm;
  /** Model -> port count. */
  portCounts: Map<string, number>;
}

function envError(name: string, before: string): string | undefined {
  if (name.trim() === "") return "Enter the name of an environment variable";
  if (name !== before && !ENV_PATTERN.test(name.trim())) return "Use A-Z, 0-9 and _";
  return undefined;
}

function secretError(s: SecretForm, before: string, what: string): string | undefined {
  if (s.mode === "env") return envError(s.env, before);
  if (s.mode === "stored" && (!s.hasStored || s.replacing) && s.value === "") {
    return `Enter the ${what}`;
  }
  return undefined;
}

/** Fast checks for the form. The server makes the decision. */
export function validateForm(f: TargetForm, ctx: ValidateContext): FieldErrors {
  const out: FieldErrors = {};
  const set = (path: string, message: string | undefined) => {
    if (message && !out[path]) out[path] = message;
  };

  if (ctx.create) {
    if (f.name === "") set("name", "Enter a name");
    else if (!NAME_PATTERN.test(f.name)) {
      set("name", "Use a-z, 0-9, _ and -. Start with a letter or a digit");
    }
  }
  if (f.driver === "") set("driver", "Select a driver");
  if (f.usernameMode === "env") {
    set("username", envError(f.usernameEnv, ctx.initial.usernameEnv));
  }
  set("password", secretError(f.password, ctx.initial.password.env, "password"));

  const names = new Set<string>();
  for (const o of f.options) {
    const name = o.name.trim();
    const path = `options.${name}`;
    if (name === "") set("options.", "Enter the option name");
    else if (names.has(name)) set(path, `The option ${name} is there two times`);
    names.add(name);
    if (o.secret) {
      const before = ctx.initial.options.find((x) => x.name === name)?.secretValue.env ?? "";
      set(path, secretError(o.secretValue, before, "value"));
    }
  }

  const poll = Number(f.poll);
  if (f.poll.trim() === "" || !(poll >= 1)) set("poll", "Enter 1 second or more");
  else if (poll > MAX_INT) set("poll", "The number is too large");
  set("unhealthy_after", countError(f.unhealthyAfter));

  if (f.units.length === 0) set("units", "Add at least one unit");
  const indexes = new Set<string>();
  f.units.forEach((u, i) => {
    const path = `units[${i}]`;
    set(`${path}.index`, countError(u.index));
    if (indexes.has(u.index)) set(`${path}.index`, "Two units have this index");
    indexes.add(u.index);
    if (u.model === "") set(`${path}.model`, "Select a model");
    if (!u.macAuto && !MAC_PATTERN.test(u.mac.trim())) {
      set(`${path}.mac`, "Enter a MAC address, for example 02:3a:5e:01:c4:9d");
    }
    if (!u.serialAuto) {
      const length = new TextEncoder().encode(u.serial.trim()).length;
      if (length < 1 || length > 12) set(`${path}.serial`, "Enter 1 to 12 characters");
    }
    const count = u.accessPoint ? undefined : ctx.portCounts.get(u.model);
    if (count !== undefined) {
      if (u.ports.uplink > count) set(`${path}.ports.uplink`, `Select a port from 1 to ${count}`);
      const beyond = u.ports.protected.filter((p) => p > count && p !== u.ports.uplink);
      if (beyond.length > 0) {
        set(
          `${path}.ports.protected`,
          `Not on this model: port ${beyond.join(", ")}. Select it to remove the protection`,
        );
      }
    }
    if (!u.accessPoint) set(`${path}.ports.map`, portMapProblem(u.ports)?.message);
    set(`${path}.gate.max_ports`, countError(u.gate.maxPorts));
  });
  return out;
}
