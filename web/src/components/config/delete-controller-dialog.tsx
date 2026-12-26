// SPDX-License-Identifier: BSD-2-Clause
import { Code, ConnectError } from "@connectrpc/connect";
import { Trash2 } from "lucide-react";
import { useState } from "react";
import { toast } from "sonner";
import { useDeleteController } from "@/api/hooks";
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

function deleteError(e: unknown): string {
  switch (ConnectError.from(e).code) {
    case Code.Aborted:
      return "Someone else changed the connection. Close this dialog and check it again.";
    case Code.NotFound:
      return "The connection does not exist any more.";
    case Code.Unavailable:
    case Code.Unknown: // for example an error page of a proxy
      return "The server did not answer. The connection can be removed already: check the card.";
    default:
      return errorMessage(e);
  }
}

export function DeleteControllerDialog({
  etag,
  onClose,
  onFailed,
}: {
  /** The etag of the card that the user looked at. */
  etag: string;
  onClose: () => void;
  /** The card can be out of date after a failed remove. */
  onFailed: () => void;
}) {
  const del = useDeleteController();
  const [error, setError] = useState<string | null>(null);

  function confirm() {
    setError(null);
    del.mutate(
      { etag },
      {
        onSuccess: () => {
          toast.success("Controller API connection removed.");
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
          <DialogTitle className="pr-8 leading-snug">Remove the Controller API?</DialogTitle>
          <DialogDescription>
            unibridge deletes the address, the certificate pin and a stored API key. The key stays
            valid on the console until you delete it there.
          </DialogDescription>
        </DialogHeader>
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
            <Trash2 /> {del.isPending ? "Removing..." : "Remove"}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
