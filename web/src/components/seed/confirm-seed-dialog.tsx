// SPDX-License-Identifier: BSD-2-Clause
import { CopyPlus, TriangleAlert } from "lucide-react";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { splitWrites, writeCounts, writeSummary, writeTitle } from "@/lib/seed";
import type { SeedPlanView } from "@/lib/types";

export function ConfirmSeedDialog({
  plan,
  pending,
  onConfirm,
  onClose,
}: {
  /** The plan that was on the screen when the user asked to write. */
  plan: SeedPlanView;
  pending: boolean;
  onConfirm: () => void;
  onClose: () => void;
}) {
  const { networks } = splitWrites(plan.writes);
  return (
    <Dialog open onOpenChange={(o) => !o && !pending && onClose()}>
      <DialogContent
        className="max-h-[calc(100svh-2rem)] grid-cols-[minmax(0,1fr)] overflow-y-auto sm:max-w-xl"
        showCloseButton={!pending}
      >
        <DialogHeader>
          <DialogTitle className="pr-8 leading-snug">Write to UniFi?</DialogTitle>
          <DialogDescription className="[overflow-wrap:anywhere]">
            unibridge writes {writeCounts(plan.writes)} to site {plan.site} at {plan.controllerUrl}{" "}
            now.
          </DialogDescription>
        </DialogHeader>
        <ul
          className="max-h-[40svh] divide-y overflow-y-auto rounded-lg border text-xs"
          aria-label="Writes"
          tabIndex={0}
          data-testid="confirm-writes"
        >
          {plan.writes.map((w) => (
            <li
              key={w.port === 0 ? `vlan-${w.vlan}` : `port-${w.port}`}
              className="px-3 py-1.5 [overflow-wrap:anywhere]"
            >
              <span className="font-semibold">{writeTitle(w)}</span>
              <span className="block font-mono text-muted-foreground">{writeSummary(w)}</span>
            </li>
          ))}
        </ul>
        {networks.length > 0 && (
          <p className="flex gap-2 text-warning">
            <TriangleAlert className="mt-0.5 size-4 shrink-0" aria-hidden />
            <span>
              &quot;Allow All&quot; ports of all UniFi devices in this site carry the new networks,
              too.
            </span>
          </p>
        )}
        {!plan.firstPushHeld && (
          <p className="flex gap-2 text-warning" data-testid="not-held">
            <TriangleAlert className="mt-0.5 size-4 shrink-0" aria-hidden />
            <span>
              The safety gate of this switch does not hold the first push. The switch gets the next
              push from UniFi without your approval.
            </span>
          </p>
        )}
        <p className="text-muted-foreground">
          {plan.firstPushHeld && "The first push stays held, so the switch does not change. "}
          Nothing is rolled back if a write fails.
        </p>
        <p role="status" className="text-xs text-muted-foreground empty:sr-only">
          {pending && "Writing. This can take up to a minute."}
        </p>
        <DialogFooter>
          <Button variant="outline" onClick={onClose} disabled={pending}>
            Cancel
          </Button>
          <Button onClick={onConfirm} disabled={pending}>
            <CopyPlus /> {pending ? "Writing..." : "Write to UniFi"}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
