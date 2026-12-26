// SPDX-License-Identifier: BSD-2-Clause
import { cn } from "@/lib/utils";

/**
 * A network name. Any text is possible: spaces stay, a long name wraps, and right-to-left
 * characters do not change the text around it.
 */
export function Ssid({ value, className }: { value: string; className?: string }) {
  if (value === "") {
    return <span className="text-muted-foreground italic">(empty name)</span>;
  }
  return <bdi className={cn("break-all whitespace-pre-wrap", className)}>{value}</bdi>;
}
