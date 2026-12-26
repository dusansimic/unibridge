// SPDX-License-Identifier: BSD-2-Clause
// Confirmation of the safety changes of a create or an update.
import { TriangleAlert } from "lucide-react";
import { SlowNote } from "@/components/config/slow-note";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import type { SafetyChange } from "@/gen/unibridge/admin/v1/admin_pb";
import { safetyText } from "@/lib/safety-text";

export function ConfirmChangesDialog({
  target,
  changes,
  create,
  pending,
  onCancel,
  onConfirm,
}: {
  target: string;
  /** Null: the dialog is closed. */
  changes: SafetyChange[] | null;
  /** The target does not exist yet. */
  create: boolean;
  pending: boolean;
  onCancel: () => void;
  onConfirm: () => void;
}) {
  const text = safetyText(changes ?? [], create);
  return (
    <Dialog open={changes !== null} onOpenChange={(o) => !o && !pending && onCancel()}>
      <DialogContent
        className="max-h-[calc(100svh-2rem)] grid-rows-[auto_minmax(0,1fr)_auto] sm:max-w-lg"
        showCloseButton={!pending}
      >
        <DialogHeader>
          <DialogTitle className="pr-8 leading-snug">
            {create ? `Add ${target} with these settings?` : `Apply these changes to ${target}?`}
          </DialogTitle>
          <DialogDescription>{text.consequences}</DialogDescription>
        </DialogHeader>
        <div className="-mx-4 space-y-3 overflow-y-auto px-4" data-testid="safety-changes">
          {text.lostProtection.map((warning) => (
            <p
              key={warning}
              className="flex gap-2 rounded-lg border border-warning/40 bg-warning/12 p-2.5 text-warning"
              data-testid="lost-protection"
            >
              <TriangleAlert className="mt-0.5 size-4 shrink-0" aria-hidden />
              <span>{warning}</span>
            </p>
          ))}
          {text.groups.map((g) => (
            <section key={g.kind} aria-label={g.title} className="space-y-1">
              <h3 className="font-semibold">{g.title}</h3>
              <ul className="list-disc space-y-0.5 pl-5 break-words">
                {g.lines.map((l) => (
                  <li key={l}>{l}</li>
                ))}
              </ul>
              {g.note && <p className="text-muted-foreground">{g.note}</p>}
            </section>
          ))}
        </div>
        <DialogFooter className="sm:items-center">
          <SlowNote pending={pending} className="sm:mr-auto" />
          <Button variant="outline" onClick={onCancel} disabled={pending}>
            Cancel
          </Button>
          <Button
            variant={text.destructive ? "destructive" : "default"}
            onClick={onConfirm}
            disabled={pending}
          >
            {create
              ? pending
                ? "Adding..."
                : "Add target"
              : pending
                ? "Applying..."
                : "Apply changes"}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
