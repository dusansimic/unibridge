// SPDX-License-Identifier: BSD-2-Clause
import { describe, expect, it } from "vitest";
import { errorPath, serverErrors, validateForm } from "./config-errors";
import { blankForm, emptyOption } from "./config-form";

describe("errorPath", () => {
  it.each([
    ["units[0].ports.uplink: port 9 is not a port of US8 (1 to 8)", "units[0].ports.uplink"],
    ['units[1].mac "x" must be "auto" or a MAC address', "units[1].mac"],
    ["units[0].gate.max_ports must be at least 1", "units[0].gate.max_ports"],
    ['name "A" must match ^[a-z0-9][a-z0-9_-]*$', "name"],
    ["driver is required", "driver"],
    ['driver: unknown driver "x"', "driver"],
    ["poll must be at least 1s", "poll"],
    ["units must not be empty", "units"],
    ["username_env: environment variable X is not set", "username"],
    ["password.env: environment variable X is not set", "password"],
    ["environment variable X is not set (credentials.password_env)", "password"],
    ["there is no stored value, enter it again (address)", "address"],
    ["address: must not have a user name or password", "address"],
    ["options.token: this looks like a secret, mark it as a secret", "options.token"],
    ["secret_options.api.key.env: environment variable X is not set", "options.api.key"],
    ["environment variable X is not set (secret_options.token)", "options.token"],
    ["internal error", undefined],
  ])("%s", (line, path) => {
    expect(errorPath(line)).toBe(path);
  });

  it("splits one line for each problem", () => {
    const e = serverErrors("driver is required\nunits must not be empty");
    expect(e.lines).toHaveLength(2);
    expect(e.fields).toEqual({
      driver: "driver is required",
      units: "units must not be empty",
    });
  });
});

describe("validateForm", () => {
  const check = (change: (f: ReturnType<typeof blankForm>) => void) => {
    const form = blankForm("sim");
    form.name = "lab";
    change(form);
    return validateForm(form, {
      create: true,
      initial: blankForm(),
      portCounts: new Map([["US8", 8]]),
    });
  };

  it("accepts a new target with the defaults", () => {
    expect(check(() => {})).toEqual({});
  });

  it("checks the fields of the device and of a unit", () => {
    const errors = check((f) => {
      f.name = "Lab";
      f.poll = "0.5";
      f.units[0]!.macAuto = false;
      f.units[0]!.mac = "nope";
      f.units[0]!.serialAuto = false;
      f.units[0]!.serial = "1234567890123";
      f.units[0]!.ports.protected = [1, 9];
    });
    expect(Object.keys(errors).sort()).toEqual([
      "name",
      "poll",
      "units[0].mac",
      "units[0].ports.protected",
      "units[0].serial",
    ]);
  });

  it("asks for a typed secret and for two different option names", () => {
    const errors = check((f) => {
      f.password = { ...f.password, mode: "stored" };
      f.options = [
        { ...emptyOption(), name: "a" },
        { ...emptyOption(), name: "a" },
      ];
    });
    expect(errors).toEqual({
      password: "Enter the password",
      "options.a": "The option a is there two times",
    });
  });

  it("refuses numbers that the API cannot carry", () => {
    const big = "3000000000";
    const errors = check((f) => {
      f.poll = big;
      f.unhealthyAfter = big;
      f.units[0]!.index = big;
      f.units[0]!.gate.maxPorts = big;
      f.units[0]!.ports = { uplink: 1, protected: [1], mapOn: true, map: { 1: big } };
    });
    expect(errors).toEqual({
      poll: "The number is too large",
      unhealthy_after: "The number is too large",
      "units[0].index": "The number is too large",
      "units[0].gate.max_ports": "The number is too large",
      "units[0].ports.map": "Port 1: the number is too large",
    });
  });
});
