// SPDX-License-Identifier: BSD-2-Clause
import { render, screen, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import {
  GateReasonBadge,
  PlanDiff,
  gateReasonText,
  groupChanges,
  kindLabel,
  openNetwork,
  opensNetwork,
} from "@/components/plan-diff";
import { heldPlan } from "@/demo/fixtures";
import { mapUnit } from "@/lib/map";
import type { ChangeKind, ChangeView } from "@/lib/types";
import { accessPointMsg } from "@/test/access-point";

describe("groupChanges", () => {
  it("sorts ports ascending and global changes last", () => {
    const groups = groupChanges(heldPlan.changes);
    expect(groups.map((g) => g.label)).toEqual(["Port 1", "Port 3", "Global"]);
    expect(groups[1]?.changes).toHaveLength(2);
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

describe("GateReasonBadge", () => {
  it("shows plain text for known reasons", () => {
    render(<GateReasonBadge reason="vlan-mode" />);
    const chip = screen.getByText("vlan-mode");
    expect(chip).toHaveAttribute("data-known", "true");
    expect(chip).toHaveAttribute("title", expect.stringContaining("802.1Q VLAN mode"));
    expect(gateReasonText("first-push")).toBe("First config from the controller after adoption");
  });
  it("renders unknown reasons as a neutral chip with the raw id", () => {
    render(<GateReasonBadge reason="brand-new-rule" />);
    expect(screen.getByText("brand-new-rule")).toHaveAttribute("data-known", "false");
    expect(gateReasonText("constructor")).toBeUndefined();
  });
});

function wifi(kind: ChangeKind, extra: Partial<ChangeView> = {}): ChangeView {
  return {
    kind,
    port: 0,
    radio: 1,
    wlan: "home",
    vlan: 0,
    field: "",
    oldValue: "",
    newValue: "",
    tags: [],
    ...extra,
  };
}

const rows = () => screen.getAllByTestId("plan-diff-row");

describe("PlanDiff with Wi-Fi changes", () => {
  const wireless = mapUnit(accessPointMsg()).wireless;

  it("groups by port, then radio with its band, then global", () => {
    const changes = [
      wifi("WIFI_COUNTRY", { radio: 0, wlan: "", oldValue: "US", newValue: "DE" }),
      wifi("RADIO_CHANNEL", { radio: 2, wlan: "", oldValue: "auto", newValue: "36" }),
      wifi("RADIO_CHANNEL", { radio: 7, wlan: "", oldValue: "1", newValue: "6" }),
      wifi("PORT_ENABLE", { radio: 0, wlan: "", port: 3 }),
    ];
    expect(groupChanges(changes, wireless).map((g) => g.label)).toEqual([
      "Port 3",
      "Radio 2 \u00b7 5 GHz",
      "Radio 7",
      "Global",
    ]);
    expect(groupChanges(changes)[1]?.label).toBe("Radio 2");
  });

  it("has a clear label for every kind, and shows an unknown one with its number", () => {
    const changes = [
      wifi("WLAN_CREATE"),
      wifi("WLAN_DELETE"),
      wifi("WLAN_SSID"),
      wifi("WLAN_SECURITY"),
      wifi("WLAN_PASSPHRASE"),
      wifi("WLAN_VLAN"),
      wifi("WLAN_OPTION"),
      wifi("RADIO_ENABLE"),
      wifi("RADIO_CHANNEL"),
      wifi("RADIO_WIDTH"),
      wifi("RADIO_TX_POWER"),
      wifi("WIFI_COUNTRY"),
      wifi("UNKNOWN", { kindNumber: 99 }),
    ];
    const labels = changes.map(kindLabel);
    expect(new Set(labels).size).toBe(changes.length);
    expect(labels.at(-1)).toBe("Unknown change (kind 99)");
    render(<PlanDiff changes={changes} />);
    expect(screen.queryByText("System")).not.toBeInTheDocument();
  });

  it("says that a password changed, and never shows a value of it", () => {
    render(
      <PlanDiff
        changes={[
          wifi("WLAN_PASSPHRASE", { field: "passphrase" }),
          wifi("WLAN_PASSPHRASE", { oldValue: "***", newValue: "***" }),
        ]}
        wireless={wireless}
      />,
    );
    for (const row of rows()) {
      expect(row).toHaveTextContent("Password changed");
      expect(row).toHaveTextContent("WLAN Home");
      expect(row).not.toHaveTextContent("***");
      expect(within(row).queryByLabelText("changes to")).not.toBeInTheDocument();
    }
  });

  it("shows one value for a new or a removed WLAN, and the id when nothing names it", () => {
    render(
      <PlanDiff
        changes={[
          wifi("WLAN_CREATE", { wlan: "new-id", newValue: '"Lobby" WPA2' }),
          wifi("WLAN_DELETE", { wlan: "gone-id", oldValue: '"Old" WPA3' }),
          wifi("WLAN_OPTION"),
          wifi("RADIO_WIDTH", { newValue: "80" }),
          wifi("WLAN_CREATE", { wlan: "no-value" }),
        ]}
      />,
    );
    const [created, removed, empty, width, noValue] = rows();
    expect(created).toHaveTextContent('"Lobby" WPA2');
    expect(created).not.toHaveTextContent("new-id"); // the value names the WLAN
    expect(empty).toHaveTextContent("WLAN home");
    expect(noValue).toHaveTextContent("WLAN no-value");
    expect(removed).toHaveTextContent('"Old" WPA3');
    expect(within(removed!).queryByLabelText("changes to")).not.toBeInTheDocument();
    expect(empty).toHaveTextContent("Changed");
    expect(width).toHaveTextContent("\u2014");
  });

  it("marks a WLAN that becomes open", () => {
    const open = [
      wifi("WLAN_CREATE", { newValue: '"Free" open' }),
      wifi("WLAN_CREATE", { newValue: '"a \\"b\\" c" open, VLAN 20' }),
      wifi("WLAN_SECURITY", { oldValue: "WPA2", newValue: "open" }),
    ];
    const closed = [
      wifi("WLAN_CREATE", { newValue: '"open" WPA2' }),
      wifi("WLAN_CREATE", { newValue: '"x\\" open" WPA2' }),
      wifi("WLAN_SECURITY", { oldValue: "open", newValue: "WPA2" }),
      wifi("WLAN_SECURITY", { oldValue: "WPA2", newValue: "unknown" }),
      wifi("WLAN_DELETE", { oldValue: '"Free" open' }),
    ];
    expect(open.map(opensNetwork)).toEqual([true, true, true]);
    expect(closed.map(opensNetwork)).toEqual([false, false, false, false, false]);
    render(<PlanDiff changes={[...open, ...closed]} />);
    expect(screen.getAllByTestId("open-wlan")).toHaveLength(3);
  });

  it("marks the changes of an open WLAN in a held plan", () => {
    const vlan = (radio: number, wlan: string) =>
      wifi("WLAN_VLAN", { radio, wlan, oldValue: "20", newValue: "untagged" });
    const security = (radio: number, newValue: string) =>
      wifi("WLAN_SECURITY", { radio, wlan: "split", newValue });
    const on = (radio: number) =>
      wifi("RADIO_ENABLE", { radio, wlan: "", oldValue: "disabled", newValue: "enabled" });
    const off = wifi("RADIO_ENABLE", { wlan: "", oldValue: "enabled", newValue: "disabled" });
    const first = (...changes: ChangeView[]) => openNetwork(changes[0]!, changes, wireless);
    // "split" is open on radio 1 and WPA3 on radio 2, "odd" is on radio 1 and its security is not known.
    expect(first(vlan(1, "split"))).toBe("open");
    expect(first(vlan(2, "split"))).toBeUndefined();
    expect(first(vlan(1, "home"))).toBeUndefined();
    expect(first(vlan(1, "odd"))).toBe("unknown");
    expect(first(vlan(1, "split"), security(1, "WPA2"))).toBeUndefined();
    expect(first(vlan(2, "split"), security(2, "open"))).toBe("open");
    expect(first(wifi("WLAN_SSID", { wlan: "split", newValue: "New" }))).toBe("open");
    expect(first(on(1))).toBe("open");
    expect(first(on(1), security(1, "WPA2"))).toBe("unknown");
    expect(first(on(1), wifi("WLAN_DELETE", { wlan: "split" }))).toBe("unknown");
    expect(first(on(2))).toBeUndefined();
    expect(first(off)).toBeUndefined();
    for (const unknown of [undefined, { ...wireless!, known: false, wlans: [] }]) {
      expect(openNetwork(vlan(1, "split"), [], unknown)).toBe("unknown");
      expect(openNetwork(on(2), [], unknown)).toBe("unknown");
    }

    const changes = [vlan(1, "split"), vlan(2, "split"), vlan(1, "odd")];
    const { rerender } = render(<PlanDiff changes={changes} wireless={wireless} held />);
    expect(screen.getAllByTestId("open-wlan")).toHaveLength(1);
    expect(screen.getAllByTestId("unknown-wlan")).toHaveLength(1);
    // After the apply, the unit does not say how the WLAN was at that time.
    rerender(<PlanDiff changes={changes} wireless={wireless} />);
    expect(screen.queryByTestId("open-wlan")).not.toBeInTheDocument();
    expect(screen.queryByTestId("unknown-wlan")).not.toBeInTheDocument();
  });

  it("gives mgmt-path the warning style", () => {
    render(<PlanDiff changes={[wifi("RADIO_ENABLE", { tags: ["mgmt-path", "other"] })]} />);
    expect(screen.getByText("mgmt-path")).toHaveClass("text-danger");
    expect(screen.getByText("other")).not.toHaveClass("text-danger");
  });
});
