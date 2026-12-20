// SPDX-License-Identifier: BSD-2-Clause
import { ChevronDown } from "lucide-react";
import { cn } from "@/lib/utils";

/** A styled native select: accessible by default and works well on phones. */
export function NativeSelect({ className, children, ...props }: React.ComponentProps<"select">) {
  return (
    <span className={cn("relative inline-block", className)}>
      <select
        {...props}
        className="h-8 w-full appearance-none rounded-lg border border-input bg-background py-0 pr-8 pl-2.5 text-sm outline-none focus-visible:border-ring focus-visible:ring-3 focus-visible:ring-ring/50 disabled:opacity-50 dark:bg-input/30"
      >
        {children}
      </select>
      <ChevronDown
        aria-hidden
        className="pointer-events-none absolute top-1/2 right-2 size-4 -translate-y-1/2 text-muted-foreground"
      />
    </span>
  );
}
