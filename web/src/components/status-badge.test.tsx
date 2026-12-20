// SPDX-License-Identifier: BSD-2-Clause
import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { StatusBadge, type StatusKind } from "@/components/status-badge";

const cases: [StatusKind, string, string][] = [
  ["healthy", "Healthy", "success"],
  ["unhealthy", "Unhealthy", "danger"],
  ["starting", "Starting", "primary"],
  ["connected", "Connected", "success"],
  ["adopting", "Adopting", "primary"],
  ["pending", "Pending adoption", "warning"],
  ["paused", "Paused", "warning"],
  ["held", "Held", "warning"],
  ["applied", "Applied", "success"],
  ["failed", "Failed", "danger"],
  ["superseded", "Superseded", "muted"],
  ["auto-applied", "Auto-applied", "primary"],
];

describe("StatusBadge", () => {
  it.each(cases)("renders %s", (status, label, tone) => {
    render(<StatusBadge status={status} />);
    const el = screen.getByText(label);
    expect(el).toHaveAttribute("data-status", status);
    expect(el).toHaveAttribute("data-tone", tone);
  });
});
