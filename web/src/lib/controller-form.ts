// SPDX-License-Identifier: BSD-2-Clause
// The state of the Controller API form, its checks and its protobuf message. A key that the user
// types lives only in this state.
import { create, equals } from "@bufbuild/protobuf";
import { ControllerApiSchema, type ControllerApi } from "@/gen/unibridge/admin/v1/admin_pb";
import type { FieldErrors } from "@/lib/config-errors";
import { emptySecret, ENV_PATTERN, secretSpec, type SecretForm } from "@/lib/config-form";
import type { ControllerView } from "@/lib/types";

export interface ControllerForm {
  url: string;
  site: string;
  fingerprint: string;
  apiKey: SecretForm;
}

export function blankController(): ControllerForm {
  return { url: "", site: "", fingerprint: "", apiKey: { ...emptySecret(), mode: "stored" } };
}

export function controllerForm(c: ControllerView): ControllerForm {
  const apiKey: SecretForm = c.keyEnv
    ? { ...emptySecret(), mode: "env", env: c.keyEnv }
    : { ...emptySecret(), mode: "stored", hasStored: c.keyStored };
  return { url: c.url, site: c.site, fingerprint: c.fingerprint, apiKey };
}

export function toApi(f: ControllerForm): ControllerApi {
  return create(ControllerApiSchema, {
    url: f.url.trim(),
    site: f.site.trim(),
    fingerprint: f.fingerprint.trim(),
    apiKey: secretSpec(f.apiKey),
  });
}

/** True when a save would send something else than the loaded form. */
export function controllerChanged(initial: ControllerForm, now: ControllerForm): boolean {
  return !equals(ControllerApiSchema, toApi(initial), toApi(now));
}

/** A copy of the form without the typed key. */
export function withoutKey(f: ControllerForm): ControllerForm {
  return { ...f, apiKey: { ...f.apiKey, value: "" } };
}

/** The address as the server stores it, as far as the form must know it. */
export function normalizeUrl(url: string): string {
  return url
    .trim()
    .replace(/^https:/i, "https:")
    .replace(/\/$/, "");
}

export function normalizeFingerprint(fingerprint: string): string {
  return fingerprint.trim().replaceAll(":", "").toLowerCase();
}

/** A fingerprint in the form that browsers and openssl show: "AB:CD:...". */
export function displayFingerprint(fingerprint: string): string {
  return normalizeFingerprint(fingerprint)
    .toUpperCase()
    .replace(/(..)(?=.)/g, "$1:");
}

/**
 * True when the server does not use the stored key for these values: it goes only to the saved
 * address with the saved certificate check.
 */
export function storedKeyBound(initial: ControllerForm, now: ControllerForm): boolean {
  return (
    initial.apiKey.hasStored &&
    (normalizeUrl(now.url) !== normalizeUrl(initial.url) ||
      normalizeFingerprint(now.fingerprint) !== normalizeFingerprint(initial.fingerprint))
  );
}

function urlError(url: string): string | undefined {
  if (url.trim() === "") return "Enter the address of the console";
  let parsed: URL;
  try {
    parsed = new URL(url.trim());
  } catch {
    parsed = new URL("invalid:");
  }
  if (parsed.protocol !== "https:" || !/^https:\/\//i.test(url.trim())) {
    return "Use an address that starts with https://, for example https://192.0.2.1";
  }
  if (parsed.username || parsed.password) return "Remove the user name and password";
  if (parsed.pathname !== "/" || /[?#]/.test(url)) return "Remove the path after the host name";
  return undefined;
}

/**
 * Fast checks for the form, by the field names of the server messages. The server makes the
 * decision.
 */
export function validateController(f: ControllerForm, initial: ControllerForm): FieldErrors {
  const out: FieldErrors = {};
  const url = urlError(f.url);
  if (url) out["url"] = url;
  if (f.site.trim() !== "" && !/^[A-Za-z0-9_-]+$/.test(f.site.trim())) {
    out["site"] = "Use letters, digits, _ and -";
  }
  const fingerprint = normalizeFingerprint(f.fingerprint);
  if (f.fingerprint.trim() !== "" && !/^[0-9a-f]{64}$/.test(fingerprint)) {
    out["fingerprint"] = "Enter 64 hex characters, or leave the field empty";
  }
  const key = f.apiKey;
  if (key.mode === "env") {
    const name = key.env.trim();
    if (name === "") out["api_key"] = "Enter the name of an environment variable";
    else if (key.env !== initial.apiKey.env && !ENV_PATTERN.test(name)) {
      out["api_key"] = "Use A-Z, 0-9 and _";
    }
  } else if (key.hasStored && !key.replacing) {
    // The field says why the key is needed again.
    if (storedKeyBound(initial, f)) out["api_key"] = "Enter the API key";
  } else if (key.value === "") {
    out["api_key"] = "Enter the API key";
  }
  return out;
}

export function capitalize(text: string): string {
  return text.charAt(0).toUpperCase() + text.slice(1);
}

const FIELD_LINE = /^(url|site|fingerprint|api_key)(?:\.env)?: (.*)$/;

/** The field messages of a server message: one line for each problem, "url: ...". */
export function controllerErrors(message: string): FieldErrors {
  const out: FieldErrors = {};
  for (const line of message.split("\n")) {
    const [, path, text] = FIELD_LINE.exec(line) ?? [];
    if (path && text) out[path] = capitalize(text);
  }
  return out;
}
