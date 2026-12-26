// SPDX-License-Identifier: BSD-2-Clause
import { create } from "@bufbuild/protobuf";
import { createRouterTransport } from "@connectrpc/connect";
import { TransportProvider } from "@connectrpc/connect-query";
import { QueryClientProvider } from "@tanstack/react-query";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createMemoryRouter } from "react-router";
import { RouterProvider } from "react-router/dom";
import { beforeEach, describe, expect, it } from "vitest";
import {
  ConfigService,
  TargetSchema,
  type UpdateTargetRequest,
} from "@/gen/unibridge/admin/v1/admin_pb";
import { createQueryClient } from "@/lib/query-client";
import { useAuthStore } from "@/stores/auth";
import { ConfigEditPage } from "./config-edit-page";

beforeEach(() => {
  useAuthStore.getState().setUser({ id: "1", username: "admin", isAdmin: true });
});

function setup() {
  const updates: UpdateTargetRequest[] = [];
  let version = 1;
  const target = () =>
    create(TargetSchema, {
      etag: `etag-${version}`,
      spec: {
        name: "lab",
        driver: "sim",
        address: `host-${version}`,
        password: { stored: true },
        poll: { seconds: 15n },
        unhealthyAfter: 3,
        units: [{ index: 1, model: "US8", mac: "auto", serial: "auto" }],
      },
    });
  const transport = createRouterTransport(({ service }) => {
    service(ConfigService, {
      listTargets: () => ({ targets: [target()] }),
      getConfigOptions: () => ({
        drivers: [{ name: "sim", description: "Simulated" }],
        models: [{ model: "US8", display: "UniFi Switch 8", portCount: 8 }],
        gateRules: ["first-push"],
      }),
      updateTarget: (req) => {
        updates.push(req);
        return { target: target() };
      },
    });
  });
  const queryClient = createQueryClient();
  const router = createMemoryRouter(
    [
      { path: "/config/:name", element: <ConfigEditPage /> },
      { path: "/config", element: <p>the list</p> },
    ],
    { initialEntries: ["/config/lab"] },
  );
  render(
    <TransportProvider transport={transport}>
      <QueryClientProvider client={queryClient}>
        <RouterProvider router={router} />
      </QueryClientProvider>
    </TransportProvider>,
  );
  return { queryClient, updates, change: () => version++ };
}

describe("ConfigEditPage", () => {
  it("keeps the typed values and the etag when the data is fetched again", async () => {
    const { queryClient, updates, change } = setup();
    const address = await screen.findByLabelText("Address");
    await userEvent.clear(address);
    await userEvent.type(address, "typed");

    change();
    await queryClient.invalidateQueries();

    expect(screen.getByLabelText("Address")).toHaveValue("typed");
    await userEvent.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(updates).toHaveLength(1));
    expect(updates[0]!.etag).toBe("etag-1");
    expect(updates[0]!.spec!.password).toMatchObject({ stored: true, value: "" });
  });

  it("leaves no typed secret in the caches after a save", async () => {
    const { queryClient, updates } = setup();
    await userEvent.click(await screen.findByRole("button", { name: /^Replace the password/ }));
    await userEvent.type(screen.getByLabelText("Password: new value"), "typed-secret");
    await userEvent.click(screen.getByRole("button", { name: "Save" }));
    await screen.findByText("the list");

    expect(updates[0]!.spec!.password!.value).toBe("typed-secret");
    const cached = () =>
      JSON.stringify(
        [
          queryClient
            .getMutationCache()
            .getAll()
            .map((m) => m.state),
          queryClient
            .getQueryCache()
            .getAll()
            .map((q) => [q.queryKey, q.state.data]),
        ],
        (_, v: unknown) => (typeof v === "bigint" ? String(v) : v),
      );
    await waitFor(() => expect(cached()).not.toContain("typed-secret"));
  });
});
