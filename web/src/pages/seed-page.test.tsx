// SPDX-License-Identifier: BSD-2-Clause
import { Code, ConnectError, createRouterTransport } from "@connectrpc/connect";
import { TransportProvider } from "@connectrpc/connect-query";
import { QueryClientProvider } from "@tanstack/react-query";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { StrictMode } from "react";
import { createMemoryRouter } from "react-router";
import { RouterProvider } from "react-router/dom";
import { beforeEach, describe, expect, it } from "vitest";
import {
  ControllerService,
  SeedService,
  UnitKind,
  UnitService,
  type ApplySeedRequest,
  type PlanSeedRequest,
} from "@/gen/unibridge/admin/v1/admin_pb";
import { createQueryClient } from "@/lib/query-client";
import { useAuthStore } from "@/stores/auth";
import { SeedPage } from "./seed-page";

beforeEach(() => {
  useAuthStore.getState().setUser({ id: "1", username: "admin", isAdmin: true });
});

/** The answers to PlanSeed wait until the test lets them go, in any order. */
function setup(kind = UnitKind.SWITCH) {
  const plans: { request: PlanSeedRequest; answer: () => void }[] = [];
  const applies: ApplySeedRequest[] = [];
  const transport = createRouterTransport(({ service }) => {
    service(UnitService, {
      getUnit: () => ({ unit: { id: "lab/0", name: "lab", kind, adopted: true } }),
    });
    service(ControllerService, {
      getController: () => ({ controller: { api: { url: "https://192.0.2.1" }, etag: "1" } }),
    });
    service(SeedService, {
      listSeeds: () => ({ seeds: [] }),
      planSeed: (request) =>
        new Promise((resolve) => {
          const vlans = request.createVlans;
          plans.push({
            request,
            answer: () =>
              resolve({
                plan: {
                  unitId: "lab/0",
                  digest: `digest-${vlans.join("-")}`,
                  site: "default",
                  missingVlans: [20, 30].map((vlan) => ({ vlan, name: `VLAN ${vlan}` })),
                  writes: [...vlans.map((vlan) => ({ vlan })), { port: 2, unifiPort: 2 }],
                },
              }),
          });
        }),
      applySeed: (request) => {
        applies.push(request);
        throw new ConnectError("gone", Code.Unavailable);
      },
    });
  });
  const router = createMemoryRouter([{ path: "/units/:id/seed", element: <SeedPage /> }], {
    initialEntries: ["/units/lab%2F0/seed"],
  });
  render(
    <StrictMode>
      <TransportProvider transport={transport}>
        <QueryClientProvider client={createQueryClient()}>
          <RouterProvider router={router} />
        </QueryClientProvider>
      </TransportProvider>
    </StrictMode>,
  );
  return { plans, applies };
}

const writeButton = () => screen.getByRole("button", { name: "Write to UniFi..." });
/** The newest request for these VLANs. */
const planFor = (plans: ReturnType<typeof setup>["plans"], vlans: number[]) =>
  plans.findLast((p) => p.request.createVlans.join() === vlans.join())!;

describe("SeedPage", () => {
  it("offers no copy for an access point", async () => {
    const { plans } = setup(UnitKind.ACCESS_POINT);
    expect(await screen.findByText("Not possible for an access point")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Write to UniFi..." })).toBeNull();
    expect(plans).toHaveLength(0);
  });

  it("writes only the plan of the selection on the screen", async () => {
    const { plans, applies } = setup();
    await waitFor(() => expect(plans.length).toBeGreaterThan(0));
    planFor(plans, []).answer();
    await waitFor(() => expect(writeButton()).toBeEnabled());

    await userEvent.click(screen.getByRole("checkbox", { name: /VLAN 20/ }));
    expect(writeButton()).toBeDisabled();
    await userEvent.click(screen.getByRole("checkbox", { name: /VLAN 30/ }));
    await waitFor(() => expect(planFor(plans, [20, 30])).toBeDefined());

    // The answer to an older selection comes late: it changes nothing.
    planFor(plans, [20]).answer();
    await new Promise((resolve) => setTimeout(resolve, 20));
    expect(writeButton()).toBeDisabled();

    planFor(plans, [20, 30]).answer();
    await waitFor(() => expect(writeButton()).toBeEnabled());
    await userEvent.click(writeButton());
    const dialog = screen.getByRole("dialog", { name: "Write to UniFi?" });
    await userEvent.click(within(dialog).getByRole("button", { name: "Write to UniFi" }));

    expect(await screen.findByText("No answer from unibridge")).toBeInTheDocument();
    expect(applies).toHaveLength(1);
    expect(applies[0]).toMatchObject({
      unitId: "lab/0",
      createVlans: [20, 30],
      digest: "digest-20-30",
    });
  });
});
