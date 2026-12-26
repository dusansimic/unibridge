// SPDX-License-Identifier: BSD-2-Clause
import { render, screen, within } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { describe, expect, it } from "vitest";
import { ClientTable } from "@/components/client-table";
import { RadioCards, RadioSummary } from "@/components/radios";
import { UnitCard } from "@/components/unit-card";
import { WlanTable } from "@/components/wlan-table";
import { fmtDuration, fmtRate, signalQuality } from "@/lib/format";
import { mapUnit } from "@/lib/map";
import { accessPointMsg } from "@/test/access-point";

const unit = mapUnit(accessPointMsg());
const wifi = unit.wireless!;

describe("RadioCards", () => {
  it("shows state, auto and a dash, never 0", () => {
    render(<RadioCards radios={wifi.radios} />);
    const first = screen.getByTestId("radio-1");
    expect(first).toHaveTextContent("2.4 GHz");
    expect(first).toHaveTextContent("6 (auto)");
    expect(first).toHaveTextContent("20 dBm (auto)");
    expect(first).toHaveTextContent("0 %"); // a measured utilization of 0
    const second = screen.getByTestId("radio-2");
    expect(second).toHaveTextContent("Down");
    const values = within(second)
      .getAllByRole("definition")
      .map((d) => d.textContent);
    expect(values).toEqual(["\u2014", "\u2014", "\u2014", "\u2014", "\u2014"]);
  });

  it("says auto when the state has no channel and the config is automatic", () => {
    render(<RadioSummary radios={[{ ...wifi.radios[0]!, channel: 0, up: null, band: "" }]} />);
    const line = screen.getByRole("listitem");
    expect(line).toHaveTextContent("Radio 1");
    expect(line).toHaveTextContent("Channel auto");
    expect(line).toHaveTextContent("Unknown");
  });

  it("has an empty message", () => {
    render(<RadioCards radios={[]} />);
    expect(screen.getByText("No radio data yet.")).toBeInTheDocument();
  });
});

describe("WlanTable", () => {
  it("shows security, VLAN, options, radios and the WLAN of somebody else", () => {
    render(<WlanTable wlans={wifi.wlans} counters={wifi.counters} />);
    const [home, odd, open, sae, foreign] = screen.getAllByTestId("wlan-row");
    expect(home).toHaveTextContent("Untagged");
    expect(within(home!).getAllByTestId("wlan-radio")).toHaveLength(2);
    expect(home).toHaveTextContent("2.0 KB");
    expect(odd).toHaveTextContent("Unknown");
    expect(odd).not.toHaveTextContent("Open");
    // The driver could not read it, and it has no state: nothing is known, so no 0 and no "Untagged".
    expect(odd).not.toHaveTextContent("Untagged");
    expect(odd).not.toHaveTextContent("0");
    expect(odd).toHaveTextContent("Hidden");
    expect(odd).toHaveTextContent("Client isolation");
    expect(within(open!).getByText("Open")).toHaveClass("text-warning");
    expect(sae).toHaveTextContent("WPA3");
    expect(sae).toHaveTextContent("20");
    expect(foreign).toHaveTextContent("Not managed by unibridge");
    expect(foreign!.querySelector("[data-security]")).toBeNull();
    expect(screen.getByText("Passwords are never shown here.")).toBeInTheDocument();
  });

  it("shows any name as text", () => {
    const base = wifi.wlans[0]!;
    const long = "x".repeat(300);
    const names = ["", "  two  spaces  ", long, "<b>bold</b> \u05e9\u05dc\u05d5\u05dd"];
    render(<WlanTable wlans={names.map((ssid, i) => ({ ...base, key: `${i}`, ssid }))} counters />);
    expect(screen.getByText("(empty name)")).toBeInTheDocument();
    expect(screen.getByText(long)).toHaveClass("break-all", "whitespace-pre-wrap");
    const rows = screen.getAllByTestId("wlan-row");
    expect(rows[1]!.querySelector("bdi")?.textContent).toBe("  two  spaces  ");
    expect(rows[3]!.querySelector("b")).toBeNull();
    expect(rows[3]).toHaveTextContent("<b>bold</b>");
  });

  it("shows no traffic for a device without counters", () => {
    const zero = wifi.wlans.filter((w) => w.ssid === "Odd");
    render(<WlanTable wlans={zero} counters={false} />);
    expect(screen.getByTestId("wlan-row")).not.toHaveTextContent("0 B");
  });

  it("has an empty message", () => {
    render(<WlanTable wlans={[]} counters />);
    expect(screen.getByText("No WLANs")).toBeInTheDocument();
  });
});

describe("ClientTable", () => {
  it("shows signal with a word, rates and time", () => {
    render(<ClientTable clients={wifi.clients} counters />);
    const [unknown, good, weak] = screen.getAllByTestId("client-row");
    expect(unknown).toHaveTextContent("\u2014");
    expect(unknown).not.toHaveTextContent("dBm");
    expect(good).toHaveTextContent("-50 dBmExcellent");
    expect(good).toHaveTextContent("433.3 Mbps");
    expect(good).toHaveTextContent("1 h 1 min");
    expect(weak).toHaveTextContent("Weak");
  });

  it("shows no traffic and time that the device does not know", () => {
    const zero = wifi.clients.filter((c) => c.connectedSeconds === 0).slice(0, 1);
    render(<ClientTable clients={zero} counters={false} />);
    expect(screen.getByTestId("client-row")).not.toHaveTextContent(/0 B|min/);
  });

  it("names a client on a WLAN of somebody else by its BSSID", () => {
    const view = mapUnit(
      accessPointMsg({
        wlans: [
          { radio: 1, ssid: "first", bssid: "02:00:00:00:01:01", up: true },
          { radio: 1, ssid: "second", bssid: "02:00:00:00:01:02", up: true },
        ],
        clients: [
          { mac: "02:00:00:00:00:01", radio: 1, bssid: "02:00:00:00:01:01" },
          { mac: "02:00:00:00:00:02", radio: 1 },
        ],
      }),
    );
    expect(view.wireless!.clients.map((c) => c.ssid)).toEqual([null, "first"]);
    render(<ClientTable clients={view.wireless!.clients} counters />);
    expect(screen.queryByText("(empty name)")).not.toBeInTheDocument();
  });

  it("has an empty message", () => {
    render(<ClientTable clients={[]} counters />);
    expect(screen.getByText("No clients")).toBeInTheDocument();
  });

  it("formats numbers", () => {
    expect([0, 1000, 866_700, 1_200_000].map(fmtRate)).toEqual([
      "\u2014",
      "1 Mbps",
      "866.7 Mbps",
      "1.2 Gbps",
    ]);
    expect([0, 59, 60, 3600, 90_000].map(fmtDuration)).toEqual([
      "\u2014",
      "< 1 min",
      "1 min",
      "1 h 0 min",
      "1 d 1 h",
    ]);
    expect([-55, -67, -75, -76].map(signalQuality)).toEqual(["Excellent", "Good", "Fair", "Weak"]);
  });
});

describe("UnitCard of an access point", () => {
  const card = (u = unit) =>
    render(
      <MemoryRouter>
        <UnitCard unit={u} />
      </MemoryRouter>,
    );

  it("shows radios and counts, not ports", () => {
    card();
    expect(screen.queryByTestId("port-strip")).not.toBeInTheDocument();
    // "Split" has other settings on each radio: two rows, one WLAN.
    expect(screen.getByTestId("wireless-summary")).toHaveTextContent(
      "3 WLANs \u00b7 1 not managed \u00b7 3 clients",
    );
    expect(screen.getAllByRole("listitem")).toHaveLength(2);
  });

  it("copes with no data", () => {
    const msg = accessPointMsg();
    msg.wireless = undefined; // unibridge started, but the device does not answer
    card(mapUnit(msg));
    const summary = screen.getByTestId("wireless-summary");
    expect(summary).toHaveTextContent("WLANs and clients not known yet");
    expect(summary).not.toHaveTextContent("0");
  });

  it("counts nothing when the device has nothing", () => {
    card(mapUnit(accessPointMsg({ radios: [] })));
    expect(screen.getByTestId("wireless-summary")).toHaveTextContent("0 WLANs \u00b7 0 clients");
  });
});
