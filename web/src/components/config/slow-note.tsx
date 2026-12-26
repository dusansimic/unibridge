// SPDX-License-Identifier: BSD-2-Clause
import { useEffect, useState } from "react";
import { cn } from "@/lib/utils";

/** A write waits for a running apply, so it can take up to a minute. */
export const SLOW_AFTER_MS = 5_000;

function Waiting() {
  const [slow, setSlow] = useState(false);
  useEffect(() => {
    const id = setTimeout(() => setSlow(true), SLOW_AFTER_MS);
    return () => clearTimeout(id);
  }, []);
  return slow ? "Waiting for a running change to finish" : null;
}

/** After a few seconds of a pending write, says why it takes so long. */
export function SlowNote({ pending, className }: { pending: boolean; className?: string }) {
  return (
    <p role="status" className={cn("text-xs text-muted-foreground empty:sr-only", className)}>
      {pending && <Waiting />}
    </p>
  );
}
