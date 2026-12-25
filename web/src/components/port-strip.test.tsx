// SPDX-License-Identifier: BSD-2-Clause
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { PortStrip, PortTip, portState } from "@/components/port-strip";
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

  it("shows hidden marker icons only on marked ports", () => {
    render(<PortStrip ports={us8Unit.ports} />);
    const icons = screen.getByTestId("port-1").querySelectorAll("svg");
    expect(icons).toHaveLength(2);
    for (const icon of icons) expect(icon).toHaveAttribute("aria-hidden", "true");
    expect(screen.getByTestId("port-2").querySelector("svg")).toBeNull();
  });

  it("calls onSelect with the port", async () => {
    const onSelect = vi.fn();
    render(<PortStrip ports={us8Unit.ports} onSelect={onSelect} />);
    await userEvent.click(screen.getByTestId("port-5"));
    expect(onSelect).toHaveBeenCalledWith(expect.objectContaining({ index: 5 }));
  });
});

describe("PortTip", () => {
  it("shows speed, duplex, PVID, VLANs and markers", () => {
    const port = us8Unit.ports[0]!;
    render(
      <PortTip
        port={port}
        stats={{
          index: port.index,
          name: "",
          linkUp: true,
          speedMbps: 1000,
          fullDuplex: true,
          enabled: true,
          pvid: port.pvid,
          untagged: [1],
          tagged: [10, 20],
          rxPackets: 0,
          txPackets: 0,
          rxBytes: 0,
          txBytes: 0,
          rxErrors: 0,
          txErrors: 0,
        }}
      />,
    );
    const tip = screen.getByTestId("port-tip");
    expect(tip).toHaveTextContent("Port 1");
    expect(tip).toHaveTextContent("uplink");
    expect(tip).toHaveTextContent("protected");
    expect(tip).toHaveTextContent("Duplexfull".replace("full", "Full"));
    expect(tip).toHaveTextContent("Tagged10, 20");
  });
});
