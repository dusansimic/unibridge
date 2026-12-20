// SPDX-License-Identifier: BSD-2-Clause
import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { VlanMatrix } from "@/components/vlan-matrix";
import { us8Unit } from "@/demo/fixtures";

describe("VlanMatrix", () => {
  it("marks untagged, tagged, excluded and PVID", () => {
    render(<VlanMatrix ports={us8Unit.membership} vlans={us8Unit.vlans} />);
    const c = (p: number, v: number) => screen.getByTestId(`cell-${p}-${v}`);
    expect(c(3, 10)).toHaveAttribute("data-membership", "U");
    expect(c(3, 10)).toHaveAttribute("data-pvid", "true");
    expect(c(3, 20)).toHaveAttribute("data-membership", "T");
    expect(c(3, 30)).toHaveAttribute("data-membership", "-");
    expect(c(3, 10).textContent).toContain("\u2605");
  });
});
