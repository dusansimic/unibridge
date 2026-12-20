// SPDX-License-Identifier: BSD-2-Clause
import { render, screen, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { PlanDiff, groupByPort } from "@/components/plan-diff";
import { heldPlan } from "@/demo/fixtures";

describe("groupByPort", () => {
  it("sorts ports ascending and global changes last", () => {
    const groups = groupByPort(heldPlan.changes);
    expect(groups.map(([p]) => p)).toEqual([1, 3, 0]);
    expect(groups[1]?.[1]).toHaveLength(2);
  });
});

describe("PlanDiff", () => {
  it("renders rows, tags and gate reasons", () => {
    render(<PlanDiff changes={heldPlan.changes} gateReasons={heldPlan.gateReasons} />);
    expect(screen.getAllByTestId("plan-diff-row")).toHaveLength(4);
    expect(screen.getAllByTestId("plan-diff-group").map((g) => g.textContent)).toEqual([
      "Port 1",
      "Port 3",
      "Global",
    ]);
    const reasons = within(screen.getByRole("list", { name: "Gate reasons" }));
    expect(reasons.getByText("first-push")).toBeInTheDocument();
    expect(reasons.getByText("vlan-removal")).toBeInTheDocument();
    expect(screen.getByText("protected-port")).toBeInTheDocument();
    expect(screen.getByText("vlan-in-use")).toBeInTheDocument();
  });

  it("shows an empty message", () => {
    render(<PlanDiff changes={[]} />);
    expect(screen.getByText("No changes.")).toBeInTheDocument();
  });
});
