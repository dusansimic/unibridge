// SPDX-License-Identifier: BSD-2-Clause
import { describe, expect, it } from "vitest";
import {
  blankController,
  controllerChanged,
  controllerErrors,
  controllerForm,
  displayFingerprint,
  storedKeyBound,
  toApi,
  validateController,
  withoutKey,
  type ControllerForm,
} from "@/lib/controller-form";
import type { ControllerView } from "@/lib/types";

const FP = "ab".repeat(32);

const view: ControllerView = {
  url: "https://192.0.2.1",
  site: "default",
  fingerprint: FP,
  keyEnv: "",
  keyStored: true,
  etag: "1",
  updatedBy: "admin",
  updatedAt: null,
  problem: "",
};
const loaded = controllerForm(view);

const check = (change: Partial<ControllerForm>, initial = loaded) =>
  validateController({ ...initial, ...change }, initial);

describe("toApi", () => {
  it("keeps the stored key", () => {
    expect(toApi(loaded).apiKey).toMatchObject({ stored: true, value: "", env: "" });
  });
  it("sends a new key or a variable name", () => {
    const typed = {
      ...loaded,
      apiKey: { ...loaded.apiKey, replacing: true, value: "k".repeat(9) },
    };
    expect(toApi(typed).apiKey).toMatchObject({ stored: false, value: "kkkkkkkkk" });
    expect(toApi(withoutKey(typed)).apiKey?.value).toBe("");
    const env = controllerForm({ ...view, keyEnv: "UNIFI_KEY", keyStored: false });
    expect(toApi(env).apiKey).toMatchObject({ env: "UNIFI_KEY", stored: false });
  });
  it("sees a change", () => {
    expect(controllerChanged(loaded, { ...loaded })).toBe(false);
    expect(controllerChanged(loaded, { ...loaded, site: "lab" })).toBe(true);
  });
});

describe("the stored key", () => {
  it("is bound to the address and the fingerprint", () => {
    expect(storedKeyBound(loaded, { ...loaded, site: "other" })).toBe(false);
    expect(storedKeyBound(loaded, { ...loaded, url: "HTTPS://192.0.2.1/" })).toBe(false);
    expect(storedKeyBound(loaded, { ...loaded, url: "https://192.0.2.2" })).toBe(true);
    const colons = displayFingerprint(FP);
    expect(storedKeyBound(loaded, { ...loaded, fingerprint: colons })).toBe(false);
    expect(storedKeyBound(loaded, { ...loaded, fingerprint: "" })).toBe(true);
  });
  it("asks for the key again", () => {
    expect(check({})).toEqual({});
    expect(check({ url: "https://192.0.2.2" })["api_key"]).toBe("Enter the API key");
  });
  it("accepts a typed key or a variable for a new address", () => {
    const url = "https://192.0.2.2";
    const apiKey = { ...loaded.apiKey, replacing: true, value: "new-key-value" };
    expect(check({ url, apiKey })).toEqual({});
    expect(check({ url, apiKey: { ...loaded.apiKey, mode: "env", env: "UNIFI_KEY" } })).toEqual({});
  });
  it("is not there for a variable or a new connection", () => {
    expect(storedKeyBound(blankController(), loaded)).toBe(false);
  });
});

describe("validateController", () => {
  it("needs an address and a key", () => {
    expect(Object.keys(validateController(blankController(), blankController()))).toEqual([
      "url",
      "api_key",
    ]);
  });
  it.each([
    ["http://192.0.2.1", "https://"],
    ["192.0.2.1", "https://"],
    ["https:192.0.2.1", "https://"],
    ["https://user:pw@192.0.2.1", "user name"],
    ["https://192.0.2.1/network", "path"],
    ["https://192.0.2.1?a=1", "path"],
  ])("refuses the address %s", (url, message) => {
    expect(check({ url })["url"]).toContain(message);
  });
  it("accepts an address with a port and one slash", () => {
    expect(check({ url: "https://console.example:8443/" })["url"]).toBeUndefined();
  });
  it("checks the site and the fingerprint", () => {
    expect(check({ site: "a b" })["site"]).toBeDefined();
    expect(check({ fingerprint: "abcd" })["fingerprint"]).toBeDefined();
    expect(check({ fingerprint: displayFingerprint(FP) })["fingerprint"]).toBeUndefined();
    expect(check({ site: "", fingerprint: "" })["site"]).toBeUndefined();
  });
  it("checks the variable name", () => {
    const env = (name: string) => check({ apiKey: { ...loaded.apiKey, mode: "env", env: name } });
    expect(env("")["api_key"]).toBeDefined();
    expect(env("lower case")["api_key"]).toBe("Use A-Z, 0-9 and _");
    expect(env("UNIFI_KEY")).toEqual({});
  });
});

describe("controllerErrors", () => {
  it("finds the fields of the server lines", () => {
    expect(
      controllerErrors("url: the address needs a host name\napi_key.env: variable X is not set"),
    ).toEqual({ url: "The address needs a host name", api_key: "Variable X is not set" });
    expect(controllerErrors("cannot connect to the console")).toEqual({});
  });
});
