// SPDX-License-Identifier: BSD-2-Clause
// The ControllerService of the mock API. It follows the server for the cases of the tests: the
// etag, the stored key rule, environment variables and the certificate check of a test.
import type { ConfigReply } from "./mock-config";

type Json = Record<string, unknown>;

export const FINGERPRINT = "3f9a1c07".repeat(8);
export const WRONG_KEY = "wrong-api-key";

/** Environment variables that the "server" has. */
const ENV = new Set(["UNIFI_API_KEY"]);

export interface MockController {
  url: string;
  site: string;
  fingerprint: string;
  /** Name of the variable of the key; empty for a stored key. */
  env: string;
  etag: string;
  updatedBy: string;
  updatedAt: string;
  problem: string;
}

export function makeController(now: number): MockController {
  return {
    url: "https://192.0.2.1",
    site: "default",
    fingerprint: FINGERPRINT,
    env: "",
    etag: "controller-1",
    updatedBy: "admin",
    updatedAt: new Date(now - 300_000).toISOString(),
    problem: "",
  };
}

const fail = (status: number, code: string, message: string): ConfigReply => ({
  status,
  code,
  message,
});

function toJson(c: MockController): Json {
  return {
    api: {
      url: c.url,
      site: c.site,
      fingerprint: c.fingerprint,
      apiKey: c.env ? { env: c.env } : { stored: true },
    },
    etag: c.etag,
    updatedBy: c.updatedBy,
    updatedAt: c.updatedAt,
    problem: c.problem,
  };
}

interface Api {
  url?: string;
  site?: string;
  fingerprint?: string;
  apiKey?: { env?: string; stored?: boolean; value?: string };
}

/** The normalized values of a request, or the answer that refuses it. */
function prepare(api: Api, old: MockController | null) {
  const url = (api.url ?? "").replace(/\/$/, "");
  const site = api.site || "default";
  const fingerprint = (api.fingerprint ?? "").replaceAll(":", "").toLowerCase();
  const { env = "", stored, value = "" } = api.apiKey ?? {};
  const invalid = (message: string) => ({ reply: fail(400, "invalid_argument", message) });
  if (!url.startsWith("https://")) return invalid("url: the address must start with https://");
  if (env && !ENV.has(env)) {
    return invalid(`api_key.env: environment variable ${env} is not set`);
  }
  if (stored) {
    if (!old || old.env) return invalid("api_key: there is no stored value, enter the API key");
    if (url !== old.url || fingerprint !== old.fingerprint) {
      return invalid("api_key: enter the API key again: the address or the certificate changed");
    }
  }
  return { url, site, fingerprint, env, value };
}

export function controllerCall(
  state: { controller: MockController | null },
  method: string,
  body: Json,
  user: string,
): ConfigReply {
  const old = state.controller;
  const api = (body["api"] ?? {}) as Api;
  const etag = String(body["etag"] ?? "");
  const stale = (): ConfigReply | undefined => {
    if (!old) return etag ? fail(404, "not_found", "there is no connection") : undefined;
    return old.etag === etag
      ? undefined
      : fail(409, "aborted", "someone else changed the connection, load it again");
  };
  const event = (kind: string, did: string) => ({
    kind,
    message: `connection to the controller API ${did} by ${user}`,
  });
  switch (method) {
    case "GetController":
      return { ok: old ? { controller: toJson(old) } : {} };
    case "SaveController": {
      const refused = stale();
      if (refused) return refused;
      const p = prepare(api, old);
      if ("reply" in p) return p.reply!;
      state.controller = {
        url: p.url,
        site: p.site,
        fingerprint: p.fingerprint,
        env: p.env,
        etag: `${old?.etag ?? "controller-0"}+`,
        updatedBy: user,
        updatedAt: new Date().toISOString(),
        problem: "",
      };
      return {
        ok: { controller: toJson(state.controller) },
        event: event("controller.saved", "saved"),
      };
    }
    case "DeleteController": {
      const refused = stale();
      if (refused) return refused;
      state.controller = null;
      return { ok: {}, event: event("controller.deleted", "removed") };
    }
    case "TestController": {
      const p = prepare(api, old);
      if ("reply" in p) return p.reply!;
      const console = (message: string) => fail(400, "failed_precondition", message);
      if (!p.fingerprint) {
        return console("the certificate of the console is not trusted and no fingerprint is set");
      }
      if (p.fingerprint !== FINGERPRINT) {
        return console("the certificate of the console does not have the configured fingerprint");
      }
      if (p.value === WRONG_KEY) return console("the console refused the API key");
      return { ok: { version: "11.1.61", siteName: "Default" } };
    }
    case "GetControllerCertificate":
      return {
        ok: {
          fingerprint: FINGERPRINT,
          subject: "CN=unifi.local,O=Ubiquiti Inc.",
          issuer: "CN=unifi.local,O=Ubiquiti Inc.",
          notBefore: "2025-03-01T00:00:00Z",
          notAfter: "2027-06-01T12:00:00Z",
          trusted: false,
        },
      };
    default:
      return fail(404, "unimplemented", `ControllerService.${method} is not mocked`);
  }
}
