// SPDX-License-Identifier: BSD-2-Clause
import type { QueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { useAuthStore } from "@/stores/auth";

let expiring = false;

/** Handles a session that the server no longer accepts: clear state, tell the user once. */
export function handleSessionExpired(queryClient: QueryClient) {
  const { status, setUser } = useAuthStore.getState();
  if (status !== "authenticated" || expiring) return;
  expiring = true;
  setUser(null);
  queryClient.clear();
  toast.error("Your session expired. Sign in again.", { id: "session-expired" });
  setTimeout(() => {
    expiring = false;
  }, 500);
}
