// SPDX-License-Identifier: BSD-2-Clause
import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";
import {
  SafetyChangeKind,
  SafetyChangeSchema,
  TargetSpecSchema,
} from "@/gen/unibridge/admin/v1/admin_pb";
import { safetyText } from "./safety-text";

const change = (
  kind: SafetyChangeKind,
  unitIndex: number,
  field: string,
  before = "",
  after = "",
) => create(SafetyChangeSchema, { kind, unitIndex, field, before, after });

interface UnitOptions {
  ports?: number[];
  map?: Record<number, number>;
  gate?: boolean;
  autoApprove?: string[];
}

/** A target with one unit for each argument, with the numbers from 1. */
const spec = (...units: UnitOptions[]) =>
  create(TargetSpecSchema, {
    name: "lab",
    units: units.map((u, i) => ({
      index: i + 1,
      model: "US8",
      ports: { uplink: 1, protected: u.ports ?? [1], map: u.map ?? {} },
      gate: { enabled: u.gate ?? true, maxPorts: 2, autoApprove: u.autoApprove ?? [] },
    })),
  });

describe("safety text", () => {
  it("warns about the ports that lose the protection", () => {
    const t = safetyText(
      [change(SafetyChangeKind.PROTECTED_PORTS, 1, "ports.protected", "1, 3", "1")],
      spec({}),
      spec({ ports: [1, 3] }),
    );
    expect(t.groups[0]).toMatchObject({
      title: "Protected ports",
      lines: ["Unit 1: protected ports 1, 3 → 1"],
    });
    expect(t.warnings).toEqual([
      "Unit 1: port 3 is no longer protected. UniFi can change it. If this port carries the management network, you can lose access to the switch.",
    ]);
    expect(t.destructive).toBe(true);
    expect(t.consequences).toContain("waits for your approval");
  });

  it("names more lost ports together", () => {
    const t = safetyText(
      [change(SafetyChangeKind.PROTECTED_PORTS, 2, "ports.protected", "1, 3, 4", "1")],
      spec({}, {}),
      spec({}, { ports: [1, 3, 4] }),
    );
    expect(t.warnings[0]).toContain("ports 3 and 4 are no longer protected");
  });

  it("is not destructive when only protection is added", () => {
    const t = safetyText(
      [change(SafetyChangeKind.PROTECTED_PORTS, 1, "ports.protected", "1", "1, 3")],
      spec({ ports: [1, 3] }),
      spec({}),
    );
    expect(t.warnings).toEqual([]);
    expect(t.destructive).toBe(false);
  });

  it("groups by kind and describes each change", () => {
    const t = safetyText(
      [
        change(SafetyChangeKind.DEVICE, 0, "secret_options.token"),
        change(SafetyChangeKind.DEVICE, 0, "options.ports", "", "8"),
        change(SafetyChangeKind.UPLINK, 1, "ports.uplink", "1", "3"),
        change(SafetyChangeKind.IDENTITY, 1, "model", "US8", "USMINI"),
      ],
      spec({}),
      spec({}),
    );
    expect(t.groups.map((g) => g.title)).toEqual(["Uplink", "Device", "Identity"]);
    expect(t.groups[1]!.lines).toEqual([
      "Secret option token changed",
      "Option ports (not set) → 8",
    ]);
    expect(t.groups[1]!.note).toContain("you must adopt it again");
    expect(t.groups[2]!.lines).toEqual(["Unit 1: model US8 → USMINI"]);
    // The unit can need a new adoption, so the dialog must not promise the old one.
    expect(t.consequences).not.toContain("adoption");
  });

  it("does not say that the next push waits for a gate change or a removed unit", () => {
    const t = safetyText(
      [
        change(SafetyChangeKind.GATE, 1, "gate.enabled", "true", "false"),
        change(SafetyChangeKind.GATE, 1, "gate.auto_approve", "", "first-push"),
        change(SafetyChangeKind.UNIT_REMOVED, 2, "units", "US8"),
      ],
      spec({ gate: false }),
      spec({}, {}),
    );
    expect(t.consequences).not.toContain("approval");
    expect(t.destructive).toBe(true);
    expect(t.groups[0]!.lines).toEqual([
      "Unit 1: safety gate on → off",
      "Unit 1: auto approve (none) → first-push",
    ]);
    expect(t.groups[1]!.lines).toEqual(["Unit 2: removed (US8)"]);
  });

  it("names a new unit without a gate in an update", () => {
    const t = safetyText(
      [change(SafetyChangeKind.GATE, 3, "gate.enabled", "", "false")],
      spec({}, {}, { gate: false }),
      spec({}, {}),
    );
    expect(t.groups[0]!.lines).toEqual(["Unit 3: new unit, safety gate off"]);
    expect(t.destructive).toBe(true);
  });

  it("describes the open gate of a new target without old values", () => {
    const t = safetyText(
      [
        change(SafetyChangeKind.GATE, 1, "gate.enabled", "", "false"),
        change(SafetyChangeKind.GATE, 2, "gate.auto_approve", "", "first-push"),
      ],
      spec({ gate: false }, { autoApprove: ["first-push"] }),
    );
    expect(t.groups[0]!.lines).toEqual([
      "Unit 1: safety gate off",
      "Unit 2: auto approve first-push",
    ]);
    expect(t.groups[0]!.note).toBeUndefined();
    expect(t.consequences).toContain("does not hold the first config push");
    expect(t.destructive).toBe(true);
  });

  describe("the next push", () => {
    const unprotect = (unit: number) =>
      change(SafetyChangeKind.PROTECTED_PORTS, unit, "ports.protected", "1", "1, 3");
    const OPEN =
      "The safety gate does not hold the next config push from the controller. That push can change the switch without your approval.";

    it.each<[string, UnitOptions]>([
      ["the gate is off", { gate: false }],
      ["first-push is approved automatically", { autoApprove: ["wide-change", "first-push"] }],
    ])("does not wait when %s", (_, unit) => {
      const t = safetyText([unprotect(1)], spec({ ...unit, ports: [1, 3] }), spec(unit));
      expect(t.consequences).not.toContain("approval");
      expect(t.warnings).toEqual([OPEN]);
      expect(t.destructive).toBe(true);
    });

    it("waits when only other rules are approved automatically", () => {
      const unit = { autoApprove: ["wide-change"] };
      const t = safetyText([unprotect(1)], spec({ ...unit, ports: [1, 3] }), spec(unit));
      expect(t.consequences).toContain("waits for your approval");
      expect(t.warnings).toEqual([]);
    });

    it("follows the gate of the request, not the old one", () => {
      const t = safetyText(
        [unprotect(1), change(SafetyChangeKind.GATE, 1, "gate.enabled", "true", "false")],
        spec({ ports: [1, 3], gate: false }),
        spec({}),
      );
      expect(t.warnings).toEqual([OPEN]);
    });

    it("names the units when their gates are different", () => {
      const t = safetyText(
        [change(SafetyChangeKind.DEVICE, 0, "address", "a", "b")],
        spec({}, { gate: false }, {}),
        spec({}, { gate: false }, {}),
      );
      expect(t.consequences).toContain("push of units 1 and 3 waits for your approval");
      expect(t.warnings[0]).toContain("does not hold the next config push of unit 2.");
    });

    it("counts a new unit", () => {
      const t = safetyText(
        [unprotect(1), change(SafetyChangeKind.GATE, 2, "gate.enabled", "", "false")],
        spec({ ports: [1, 3] }, { gate: false }),
        spec({}),
      );
      expect(t.consequences).toContain("push of unit 1 waits for your approval");
      expect(t.warnings[0]).toContain("next config push of unit 2.");
    });
  });

  it("does not promise the adoption for another device", () => {
    const address = change(SafetyChangeKind.DEVICE, 0, "address", "a", "b");
    expect(safetyText([address], spec({}), spec({})).consequences).not.toContain("adoption");
    const uplink = change(SafetyChangeKind.UPLINK, 1, "ports.uplink", "1", "2");
    expect(safetyText([uplink], spec({}), spec({})).consequences).toContain("The adoption stays.");
  });

  describe("a port map", () => {
    const map = change(SafetyChangeKind.PORT_MAP, 1, "ports.map", "1:1, 3:3", "1:1, 3:5");

    it("warns when the protection moves to another device port", () => {
      const t = safetyText(
        [map],
        spec({ ports: [1, 3], map: { 1: 1, 3: 5 } }),
        spec({ ports: [1, 3], map: { 1: 1, 3: 3 } }),
      );
      expect(t.warnings).toEqual([
        "Device port 3 is no longer protected. If this port carries the management network, you can lose access to the switch.",
      ]);
      expect(t.destructive).toBe(true);
    });

    it("does not warn when the same device ports stay protected", () => {
      const t = safetyText(
        [map],
        spec({ ports: [1, 3], map: { 1: 1, 3: 3, 4: 4 } }),
        spec({ ports: [1, 3] }),
      );
      expect(t.warnings).toEqual([]);
    });

    it("does not name a lost port two times", () => {
      const t = safetyText(
        [change(SafetyChangeKind.PROTECTED_PORTS, 1, "ports.protected", "1, 3", "1")],
        spec({ map: { 1: 1, 3: 5 } }),
        spec({ ports: [1, 3], map: { 1: 1, 3: 5 } }),
      );
      expect(t.warnings).toHaveLength(1);
    });
  });
});
