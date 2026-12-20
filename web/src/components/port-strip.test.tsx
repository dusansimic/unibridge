// SPDX-License-Identifier: BSD-2-Clause
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { PortStrip, portState } from "@/components/port-strip";
import { us8Unit } from "@/demo/fixtures";

describe("portState", () => {
  it("maps link state", () => {
    expect(portState({ enabled: true, linkUp: true, speedMbps: 1000 })).toBe("up-1g");
    expect(portState({ enabled: true, linkUp: true, speedMbps: 100 })).toBe("up-slow");
    expect(portState({ enabled: true, linkUp: false, speedMbps: 0 })).toBe("down");
    expect(portState({ enabled: false, linkUp: true, speedMbps: 1000 })).toBe("disabled");
  });
});

describe("PortStrip", () => {
  it("renders one element per port with state", () => {
    render(<PortStrip ports={us8Unit.ports} />);
    expect(screen.getByTestId("port-strip").children).toHaveLength(8);
    expect(screen.getByTestId("port-2")).toHaveAttribute("data-state", "up-1g");
    expect(screen.getByTestId("port-3")).toHaveAttribute("data-state", "up-slow");
    expect(screen.getByTestId("port-4")).toHaveAttribute("data-state", "down");
    expect(screen.getByTestId("port-6")).toHaveAttribute("data-state", "disabled");
  });

  it("describes uplink and protected ports", () => {
    render(<PortStrip ports={us8Unit.ports} />);
    expect(screen.getByTestId("port-1")).toHaveAccessibleName(/uplink, protected/);
  });

  it("calls onSelect with the port", async () => {
    const onSelect = vi.fn();
    render(<PortStrip ports={us8Unit.ports} onSelect={onSelect} />);
    await userEvent.click(screen.getByTestId("port-5"));
    expect(onSelect).toHaveBeenCalledWith(expect.objectContaining({ index: 5 }));
  });
});
