// SPDX-License-Identifier: BSD-2-Clause
import { create, equals, type MessageInitShape } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";
import { TargetSpecSchema } from "@/gen/unibridge/admin/v1/admin_pb";
import { blankForm, formFromSpec, isChanged, nextIndex, toSpec } from "./config-form";

const spec = (init: MessageInitShape<typeof TargetSpecSchema>) => create(TargetSpecSchema, init);

// As the server gives it: every default is filled in.
const full = spec({
  name: "lab",
  driver: "remote",
  address: "unix:/run/driver.sock",
  usernameEnv: "LAB_USER",
  password: { stored: true },
  options: { zeta: "1", alpha: "" },
  secretOptions: { token: { stored: true }, key: { env: "LAB_KEY" } },
  poll: { seconds: 1n, nanos: 500_000_000 },
  unhealthyAfter: 4,
  units: [
    {
      index: 2,
      model: "US8",
      mac: "02:3a:5e:01:c4:9d",
      serial: "auto",
      ports: { uplink: 3, protected: [1, 3], map: { 1: 2, 3: 1 } },
      gate: { enabled: false, maxPorts: 4, autoApprove: ["wide-change", "first-push"] },
    },
    {
      index: 1,
      model: "USMINI",
      mac: "auto",
      serial: "ABC",
      ports: { uplink: 1, protected: [1] },
      gate: { enabled: true, maxPorts: 2 },
    },
  ],
});

describe("form and spec", () => {
  it("gives an equal spec for a load and a save without edits", () => {
    const form = formFromSpec(full);
    expect(equals(TargetSpecSchema, toSpec(form), full)).toBe(true);
    expect(isChanged(form, formFromSpec(full))).toBe(false);
  });

  it("has no ports for an access point", () => {
    const ap = spec({
      name: "wifi",
      driver: "sim",
      poll: { seconds: 15n },
      unhealthyAfter: 3,
      units: [
        {
          index: 1,
          model: "UAL6",
          mac: "auto",
          serial: "auto",
          gate: { enabled: true, maxPorts: 2 },
        },
      ],
    });
    const form = formFromSpec(ap);
    expect(form.units[0]?.accessPoint).toBe(true);
    expect(equals(TargetSpecSchema, toSpec(form), ap)).toBe(true);
  });

  it("keeps a stored secret without a value", () => {
    const out = toSpec(formFromSpec(full));
    expect(out.password).toMatchObject({ stored: true, value: "", env: "" });
    expect(out.secretOptions["token"]).toMatchObject({ stored: true, value: "", env: "" });
    expect(out.secretOptions["key"]).toMatchObject({ stored: false, value: "", env: "LAB_KEY" });
  });

  it("sends a new value, a variable or no secret", () => {
    const form = formFromSpec(full);
    form.password = { ...form.password, replacing: true, value: "next" };
    expect(toSpec(form).password).toMatchObject({ value: "next", stored: false });
    form.password = { ...form.password, mode: "env", env: "PASS" };
    expect(toSpec(form).password).toMatchObject({ env: "PASS", value: "", stored: false });
    form.password = { ...form.password, mode: "none" };
    expect(toSpec(form).password).toBeUndefined();
  });

  it("sees a change only when the request changes", () => {
    const initial = formFromSpec(full);
    const form = formFromSpec(full);
    // A typed text in a field that is not in use.
    form.username = "unused";
    expect(isChanged(initial, form)).toBe(false);
    form.password = { ...form.password, replacing: true };
    expect(isChanged(initial, form)).toBe(true);
  });

  it("sends no empty map entries", () => {
    const form = formFromSpec(full);
    form.units[0]!.ports.map = { 1: "2", 2: "  ", 3: "1" };
    expect(toSpec(form).units[0]!.ports!.map).toEqual({ 1: 2, 3: 1 });
    form.units[0]!.ports.mapOn = false;
    expect(toSpec(form).units[0]!.ports!.map).toEqual({});
  });

  it("starts a new target with one unit and counts the index up", () => {
    const form = blankForm();
    expect(toSpec(form).units[0]).toMatchObject({
      index: 1,
      model: "US8",
      mac: "auto",
      serial: "auto",
    });
    expect(nextIndex(form.units)).toBe(2);
  });
});
