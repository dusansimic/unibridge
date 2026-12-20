// SPDX-License-Identifier: BSD-2-Clause
import { Check } from "lucide-react";
import { toast } from "sonner";
import { useApprovePlan } from "@/api/hooks";
import { gateReasonText } from "@/components/plan-diff";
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
import type { PlanView } from "@/lib/types";

export function ApprovePlanDialog({
  plan,
  open,
  onOpenChange,
}: {
  plan: PlanView;
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const approve = useApprovePlan();
  const n = plan.changes.length;

  function onConfirm() {
    approve.mutate(
      { id: BigInt(plan.id) },
      {
        onSuccess: () => {
          toast.success(`Plan #${plan.id} approved. The changes are being applied.`);
          onOpenChange(false);
        },
        onError: (e) => toast.error(`Could not approve plan #${plan.id}: ${errorMessage(e)}`),
      },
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
