// SPDX-License-Identifier: BSD-2-Clause
import { createRouterTransport } from "@connectrpc/connect";
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { ApprovePlanDialog } from "@/components/approve-plan-dialog";
import { PlanService } from "@/gen/unibridge/admin/v1/admin_pb";
import { heldPlan } from "@/demo/fixtures";
import { mapUnit } from "@/lib/map";
import { accessPointMsg } from "@/test/access-point";
import { renderWithApp } from "@/test/render";

describe("ApprovePlanDialog", () => {
  it("lists change count and reasons, and calls ApprovePlan on confirm", async () => {
    const approve = vi.fn(() => ({}));
    const transport = createRouterTransport(({ service }) => {
      service(PlanService, { approvePlan: approve });
    });
    const onOpenChange = vi.fn();
    renderWithApp(<ApprovePlanDialog plan={heldPlan} open onOpenChange={onOpenChange} />, {
      transport,
    });

    expect(screen.getByText("Approve plan #41?")).toBeInTheDocument();
    expect(screen.getByText(/writes 4 changes/)).toBeInTheDocument();
    expect(screen.getByText("First config from the controller after adoption")).toBeInTheDocument();
    expect(screen.getByText(/removes a VLAN that a port still uses/i)).toBeInTheDocument();
    expect(approve).not.toHaveBeenCalled();

    await userEvent.click(screen.getByRole("button", { name: /approve and apply/i }));
    await waitFor(() => expect(approve).toHaveBeenCalledTimes(1));
    expect((approve.mock.calls[0] as unknown[])[0]).toMatchObject({ id: 41n });
    await waitFor(() => expect(onOpenChange).toHaveBeenCalledWith(false));
  });

  it("stays open when the server refuses", async () => {
    const transport = createRouterTransport(({ service }) => {
      service(PlanService, {
        approvePlan: () => {
          throw new Error("plan is not held");
        },
      });
    });
    const onOpenChange = vi.fn();
    renderWithApp(<ApprovePlanDialog plan={heldPlan} open onOpenChange={onOpenChange} />, {
      transport,
    });
    await userEvent.click(screen.getByRole("button", { name: /approve and apply/i }));
    await waitFor(() =>
      expect(screen.getByRole("button", { name: /approve and apply/i })).toBeEnabled(),
    );
    expect(onOpenChange).not.toHaveBeenCalledWith(false);
  });

  it.each([
    ["an open network", "open-wlan", mapUnit(accessPointMsg()).wireless],
    ["a network that is not known", "unknown-wlan", undefined],
  ])("warns when %s moves to another VLAN", (_, mark, wireless) => {
    const change = {
      kind: "WLAN_VLAN" as const,
      port: 0,
      radio: 1,
      wlan: "split",
      vlan: 0,
      field: "vlan",
      oldValue: "20",
      newValue: "untagged",
      tags: [],
    };
    renderWithApp(
      <ApprovePlanDialog
        plan={{ ...heldPlan, changes: [change] }}
        wireless={wireless}
        open
        onOpenChange={() => {}}
      />,
      { transport: createRouterTransport(() => {}) },
    );
    expect(screen.getByTestId(mark)).toBeInTheDocument();
  });

  it("cancel closes without calling the API", async () => {
    const approve = vi.fn(() => ({}));
    const transport = createRouterTransport(({ service }) => {
      service(PlanService, { approvePlan: approve });
    });
    const onOpenChange = vi.fn();
    renderWithApp(<ApprovePlanDialog plan={heldPlan} open onOpenChange={onOpenChange} />, {
      transport,
    });
    await userEvent.click(screen.getByRole("button", { name: "Cancel" }));
    expect(onOpenChange).toHaveBeenCalledWith(false);
    expect(approve).not.toHaveBeenCalled();
  });
});
