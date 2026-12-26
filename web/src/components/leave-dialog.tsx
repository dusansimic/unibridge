// SPDX-License-Identifier: BSD-2-Clause
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";

/** Asks before the user leaves a form with edits or with a save that runs. */
export function LeaveDialog({
  open,
  saving,
  action,
  onStay,
  onLeave,
}: {
  open: boolean;
  /** A save runs: it does not stop when the user leaves. */
  saving: boolean;
  /** The button and the start of the title. */
  action: "Leave" | "Log out";
  onStay: () => void;
  onLeave: () => void;
}) {
  return (
    <Dialog open={open} onOpenChange={(o) => !o && onStay()}>
      <DialogContent showCloseButton={false}>
        <DialogHeader>
          <DialogTitle>
            {saving ? `${action} during the save?` : `${action} without saving?`}
          </DialogTitle>
          <DialogDescription>
            {saving
              ? "The save does not stop when you leave. Look at the target again to see the result."
              : "Your changes to this target are not saved."}
          </DialogDescription>
        </DialogHeader>
        <DialogFooter>
          <Button type="button" variant="outline" onClick={onStay}>
            Stay
          </Button>
          <Button type="button" variant="destructive" onClick={onLeave}>
            {action}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
