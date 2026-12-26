// SPDX-License-Identifier: BSD-2-Clause
import { Check } from "lucide-react";
import { toast } from "sonner";
import { useApprovePlan } from "@/api/hooks";
import { gateReasonText, OpenNetworkBadge, openNetwork } from "@/components/plan-diff";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { errorMessage } from "@/lib/errors";
import type { PlanView, WirelessView } from "@/lib/types";

export function ApprovePlanDialog({
  plan,
  wireless,
  open,
  onOpenChange,
}: {
  plan: PlanView;
  /** The unit of the plan: it says which WLANs are open now. */
  wireless?: WirelessView;
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const approve = useApprovePlan();
  const n = plan.changes.length;
  const networks = new Set(plan.changes.map((c) => openNetwork(c, plan.changes, wireless)));

  function onConfirm() {
    // Not the callbacks of mutate: React Query drops them when this dialog goes away first, and it
    // does, because the approval refetches the plan.
    approve.mutateAsync({ id: BigInt(plan.id) }).then(
      () => {
        toast.success(`Plan #${plan.id} approved. The changes are being applied.`);
        onOpenChange(false);
      },
      (e: unknown) => toast.error(`Could not approve plan #${plan.id}: ${errorMessage(e)}`),
    );
  }

  return (
    <Dialog open={open} onOpenChange={(o) => !approve.isPending && onOpenChange(o)}>
      <DialogContent className="sm:max-w-md">
        <DialogHeader>
          <DialogTitle>Approve plan #{plan.id}?</DialogTitle>
          <DialogDescription>
            This writes {n} {n === 1 ? "change" : "changes"} to the real device now.
          </DialogDescription>
        </DialogHeader>
        {networks.has("open") && (
          <p className="flex flex-wrap items-center gap-2 text-sm">
            <OpenNetworkBadge state="open" />
            Anybody in range can join a network of this plan.
          </p>
        )}
        {networks.has("unknown") && (
          <p className="flex flex-wrap items-center gap-2 text-sm">
            <OpenNetworkBadge state="unknown" />
            The device did not say whether a network of this plan has a password.
          </p>
        )}
        {plan.gateReasons.length > 0 && (
          <div className="space-y-1.5 text-sm">
            <p className="font-medium">Why this plan was held</p>
            <ul className="list-disc space-y-1 pl-5 text-muted-foreground">
              {plan.gateReasons.map((r) => (
                <li key={r}>{gateReasonText(r) ?? r}</li>
              ))}
            </ul>
          </div>
        )}
        <DialogFooter>
          <Button
            variant="outline"
            onClick={() => onOpenChange(false)}
            disabled={approve.isPending}
          >
            Cancel
          </Button>
          <Button onClick={onConfirm} disabled={approve.isPending}>
            <Check /> {approve.isPending ? "Approving..." : "Approve and apply"}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
