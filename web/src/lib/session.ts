// SPDX-License-Identifier: BSD-2-Clause
import type { QueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { useAuthStore } from "@/stores/auth";
import { useUnsavedStore } from "@/stores/unsaved";

let expiring = false;

/** Handles a session that the server no longer accepts: clear state, tell the user once. */
export function handleSessionExpired(queryClient: QueryClient) {
  const { status, setUser } = useAuthStore.getState();
  if (status !== "authenticated" || expiring) return;
  expiring = true;
  // A save that runs shows its own result.
  const edits = useUnsavedStore.getState().unsaved === "edits";
  setUser(null);
  queryClient.clear();
  toast.error(
    edits
      ? "Your session expired and your changes were not saved. Sign in again."
      : "Your session expired. Sign in again.",
    { id: "session-expired", duration: edits ? 15_000 : undefined },
  );
  setTimeout(() => {
    expiring = false;
  }, 500);
}
