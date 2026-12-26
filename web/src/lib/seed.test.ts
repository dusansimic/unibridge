// SPDX-License-Identifier: BSD-2-Clause
import { Code, ConnectError } from "@connectrpc/connect";
import { describe, expect, it } from "vitest";
import {
  applyFailure,
  planMatches,
  selectVlan,
  statusSummary,
  writeCounts,
  writeSummary,
} from "@/lib/seed";
import type { SeedPlanView, SeedWriteStatus, SeedWriteView } from "@/lib/types";

function write(
  port: number,
  vlan: number,
  status: SeedWriteStatus = "planned",
  fields: SeedWriteView["fields"] = [],
): SeedWriteView {
  return { unifiPort: port, port, vlan, fields, status, error: "" };
}

const plan: SeedPlanView = {
  unitId: "lab/0",
  digest: "d",
  controllerUrl: "https://192.0.2.1",
  site: "default",
  deviceName: "Lab",
  missingVlans: [],
  changes: [],
  writes: [write(0, 30), write(0, 20), write(3, 0)],
  skipped: [],
  notes: [],
  firstPushHeld: true,
};

describe("selectVlan", () => {
  it("adds and removes, sorted and without doubles", () => {
    expect(selectVlan([30], 20, true)).toEqual([20, 30]);
    expect(selectVlan([20, 30], 20, true)).toEqual([20, 30]);
    expect(selectVlan([20, 30], 30, false)).toEqual([20]);
  });
});

describe("planMatches", () => {
  it("needs the same unit and exactly the selected networks", () => {
    expect(planMatches(plan, "lab/0", [20, 30])).toBe(true);
    expect(planMatches(plan, "lab/0", [20])).toBe(false);
    expect(planMatches(plan, "lab/0", [20, 30, 40])).toBe(false);
    expect(planMatches(plan, "other/0", [20, 30])).toBe(false);
    expect(planMatches({ ...plan, writes: [] }, "lab/0", [])).toBe(true);
  });
});

describe("write texts", () => {
  it("counts networks and ports", () => {
    expect(writeCounts(plan.writes)).toBe("2 new networks and 1 port");
  });

  it("shows before and after, and the value alone for a new network", () => {
    const fields = [
      { name: "forward", before: "all", after: "native" },
      { name: "speed", before: "100", after: "" },
    ];
    expect(writeSummary(write(2, 0, "planned", fields))).toBe(
      "forward: all → native; speed: 100 → not set",
    );
    expect(writeSummary(write(0, 20, "planned", [{ name: "vlan", before: "", after: "20" }]))).toBe(
      "vlan: 20",
    );
  });

  it("counts the results", () => {
    const writes = [
      write(0, 20, "done"),
      write(2, 0, "unknown"),
      write(3, 0, "skipped"),
      write(4, 0, "skipped"),
    ];
    expect(statusSummary(writes)).toBe("1 done, 1 unknown, 2 not sent");
  });
});

describe("applyFailure", () => {
  it.each([
    [Code.Aborted, "stale"],
    [Code.FailedPrecondition, "refused"],
    [Code.PermissionDenied, "refused"],
    [Code.Unavailable, "unsure"],
    [Code.Unknown, "unsure"],
    [Code.Internal, "unsure"],
    [Code.DeadlineExceeded, "unsure"],
    [Code.Canceled, "unsure"],
  ])("code %s is %s", (code, kind) => {
    expect(applyFailure(new ConnectError("x", code)).kind).toBe(kind);
  });

  it("is unsure about an error without a code", () => {
    expect(applyFailure(new Error("boom")).kind).toBe("unsure");
  });
});
