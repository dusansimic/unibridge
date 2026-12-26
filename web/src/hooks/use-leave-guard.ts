// SPDX-License-Identifier: BSD-2-Clause
import { useCallback, useEffect } from "react";
import { useBlocker } from "react-router";
import { useAuthStore } from "@/stores/auth";
import { useUnsavedStore } from "@/stores/unsaved";

/**
 * Asks before the user leaves a form with edits or with a save that runs. Give the result to a
 * LeaveDialog. `saved` is true when the save worked.
 */
export function useLeaveGuard(dirty: boolean, pending: boolean, saved: React.RefObject<boolean>) {
  // A session that ended must not be held here.
  const blocker = useBlocker(
    useCallback(
      ({ currentLocation, nextLocation }) =>
        (dirty || pending) &&
        !saved.current &&
        useAuthStore.getState().status === "authenticated" &&
        currentLocation.pathname + currentLocation.search !==
          nextLocation.pathname + nextLocation.search,
      [dirty, pending, saved],
    ),
  );
  const unsaved = pending ? "saving" : dirty ? "edits" : null;
  const setUnsaved = useUnsavedStore((s) => s.setUnsaved);
  useEffect(() => {
    setUnsaved(unsaved);
    return () => setUnsaved(null);
  }, [unsaved, setUnsaved]);
  useEffect(() => {
    if (!unsaved) return;
    const warn = (e: BeforeUnloadEvent) => {
      if (!saved.current) e.preventDefault();
    };
    window.addEventListener("beforeunload", warn);
    return () => window.removeEventListener("beforeunload", warn);
  }, [unsaved, saved]);
  return blocker;
}
