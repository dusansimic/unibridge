// SPDX-License-Identifier: BSD-2-Clause
import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";
import { SafetyChangeKind, SafetyChangeSchema } from "@/gen/unibridge/admin/v1/admin_pb";
import { safetyText } from "./safety-text";

const change = (
  kind: SafetyChangeKind,
  unitIndex: number,
  field: string,
  before = "",
  after = "",
) => create(SafetyChangeSchema, { kind, unitIndex, field, before, after });

describe("safety text", () => {
  it("warns about the ports that lose the protection", () => {
    const t = safetyText([
      change(SafetyChangeKind.PROTECTED_PORTS, 1, "ports.protected", "1, 3", "1"),
    ]);
    expect(t.groups[0]).toMatchObject({
      title: "Protected ports",
      lines: ["Unit 1: protected ports 1, 3 → 1"],
    });
    expect(t.lostProtection).toEqual([
      "Unit 1: port 3 is no longer protected. UniFi can change it. If this port carries the management network, you can lose access to the switch.",
    ]);
    expect(t.destructive).toBe(true);
    expect(t.consequences).toContain("waits for your approval");
  });

  it("names more lost ports together", () => {
    const t = safetyText([
      change(SafetyChangeKind.PROTECTED_PORTS, 2, "ports.protected", "1, 3, 4", "1"),
    ]);
    expect(t.lostProtection[0]).toContain("ports 3 and 4 are no longer protected");
  });

  it("is not destructive when only protection is added", () => {
    const t = safetyText([
      change(SafetyChangeKind.PROTECTED_PORTS, 1, "ports.protected", "1", "1, 3"),
    ]);
    expect(t.lostProtection).toEqual([]);
    expect(t.destructive).toBe(false);
  });

  it("groups by kind and describes each change", () => {
    const t = safetyText([
      change(SafetyChangeKind.DEVICE, 0, "secret_options.token"),
      change(SafetyChangeKind.DEVICE, 0, "options.ports", "", "8"),
      change(SafetyChangeKind.UPLINK, 1, "ports.uplink", "1", "3"),
      change(SafetyChangeKind.IDENTITY, 1, "model", "US8", "USMINI"),
    ]);
    expect(t.groups.map((g) => g.title)).toEqual(["Uplink", "Device", "Identity"]);
    expect(t.groups[1]!.lines).toEqual([
      "Secret option token changed",
      "Option ports (not set) → 8",
    ]);
    expect(t.groups[1]!.note).toBe("The target can be another device now.");
    expect(t.groups[2]!.lines).toEqual(["Unit 1: model US8 → USMINI"]);
    // The unit can need a new adoption, so the dialog must not promise the old one.
    expect(t.consequences).not.toContain("adoption");
  });

  it("does not say that the next push waits for a gate change or a removed unit", () => {
    const t = safetyText([
      change(SafetyChangeKind.GATE, 1, "gate.enabled", "true", "false"),
      change(SafetyChangeKind.GATE, 1, "gate.auto_approve", "", "first-push"),
      change(SafetyChangeKind.UNIT_REMOVED, 2, "units", "US8"),
    ]);
    expect(t.consequences).not.toContain("approval");
    expect(t.destructive).toBe(true);
    expect(t.groups[0]!.lines).toEqual([
      "Unit 1: safety gate on → off",
      "Unit 1: auto approve (none) → first-push",
    ]);
    expect(t.groups[1]!.lines).toEqual(["Unit 2: removed (US8)"]);
  });

  it("names a new unit without a gate in an update", () => {
    const t = safetyText([change(SafetyChangeKind.GATE, 3, "gate.enabled", "", "false")]);
    expect(t.groups[0]!.lines).toEqual(["Unit 3: new unit, safety gate off"]);
    expect(t.destructive).toBe(true);
  });

  it("describes the open gate of a new target without old values", () => {
    const t = safetyText(
      [
        change(SafetyChangeKind.GATE, 1, "gate.enabled", "", "false"),
        change(SafetyChangeKind.GATE, 2, "gate.auto_approve", "", "first-push"),
      ],
      true,
    );
    expect(t.groups[0]!.lines).toEqual([
      "Unit 1: safety gate off",
      "Unit 2: auto approve first-push",
    ]);
    expect(t.groups[0]!.note).toBeUndefined();
    expect(t.consequences).toContain("does not hold the first config push");
    expect(t.destructive).toBe(true);
  });
});
