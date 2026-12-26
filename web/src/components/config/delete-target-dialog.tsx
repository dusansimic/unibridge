// SPDX-License-Identifier: BSD-2-Clause
import { Code, ConnectError } from "@connectrpc/connect";
import { Trash2 } from "lucide-react";
import { useState } from "react";
import { toast } from "sonner";
import { useDeleteTarget } from "@/api/hooks";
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
import { errorMessage } from "@/lib/errors";

export interface DeleteRequest {
  name: string;
  /** The etag of the card that the user looked at. */
  etag: string;
}

function deleteError(e: unknown): string {
  switch (ConnectError.from(e).code) {
    case Code.Aborted:
      return "Someone else changed this target. Close this dialog and check it again.";
    case Code.NotFound:
      return "The target does not exist any more.";
    case Code.Unavailable:
    case Code.Unknown: // for example an error page of a proxy
      return "The server did not answer. The target can be deleted already: check the list.";
    default:
      return errorMessage(e);
  }
}

export function DeleteTargetDialog({
  target,
  onClose,
  onFailed,
}: {
  target: DeleteRequest;
  onClose: () => void;
  /** The list can be out of date after a failed delete. */
  onFailed: () => void;
}) {
  const del = useDeleteTarget();
  const [error, setError] = useState<string | null>(null);

  function confirm() {
    setError(null);
    del.mutate(
      // This dialog is the confirmation that the server asks for.
      { name: target.name, etag: target.etag, confirmed: true },
      {
        onSuccess: () => {
          toast.success(`Target ${target.name} deleted.`);
          onClose();
        },
        onError: (e) => {
          setError(deleteError(e));
          onFailed();
        },
      },
    );
  }

  return (
    <Dialog open onOpenChange={(o) => !o && !del.isPending && onClose()}>
      <DialogContent showCloseButton={!del.isPending}>
        <DialogHeader>
          <DialogTitle className="pr-8 leading-snug">Delete {target.name}?</DialogTitle>
          <DialogDescription>This removes the target and its config.</DialogDescription>
        </DialogHeader>
        <ul className="list-disc space-y-1 pl-5">
          <li>The units stop.</li>
          <li>The controller shows them as disconnected.</li>
          <li>Held plans are dropped.</li>
          <li>The stored password is deleted.</li>
          <li>The adoption data stays. A target with the same name comes back adopted.</li>
        </ul>
        {error && (
          <p role="alert" className="text-destructive">
            {error}
          </p>
        )}
        <DialogFooter className="sm:items-center">
          <SlowNote pending={del.isPending} className="sm:mr-auto" />
          <Button variant="outline" onClick={onClose} disabled={del.isPending}>
            Cancel
          </Button>
          <Button variant="destructive" onClick={confirm} disabled={del.isPending}>
            <Trash2 /> {del.isPending ? "Deleting..." : "Delete"}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
