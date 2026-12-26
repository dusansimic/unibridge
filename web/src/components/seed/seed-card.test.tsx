// SPDX-License-Identifier: BSD-2-Clause
import { render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { beforeEach, expect, it } from "vitest";
import type { UnitView } from "@/lib/types";
import { useAuthStore } from "@/stores/auth";
import { SeedCard } from "./seed-card";

beforeEach(() => {
  useAuthStore.getState().setUser({ id: "1", username: "admin", isAdmin: true });
});

const portMap = { uplink: 1, protected: [1], profilePortCount: 8 };

it.each([
  ["an adopted switch", {}, true],
  ["a switch that is not adopted", { adopted: false }, false],
  ["a switch after its first push", { firstPushDone: true }, false],
  ["an access point", { portMap: { uplink: 0, protected: [], profilePortCount: 0 } }, false],
  ["an access point without ports", { kind: "wireless", portMap: undefined }, false],
])("%s", (_, change, shown) => {
  const unit = { id: "lab/0", adopted: true, firstPushDone: false, portMap, ...change } as UnitView;
  render(<SeedCard unit={unit} />, { wrapper: MemoryRouter });
  expect(screen.queryByTestId("seed-card") !== null).toBe(shown);
});
