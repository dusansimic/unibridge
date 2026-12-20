// SPDX-License-Identifier: BSD-2-Clause
import { cn } from "@/lib/utils";

/** Original logomark: two nodes linked by a bridge arc. */
export function LogoMark({ className }: { className?: string }) {
  return (
    <svg
      viewBox="0 0 32 32"
      className={cn("size-8", className)}
      role="img"
      aria-label="unibridge logo"
    >
      <rect width="32" height="32" rx="8" className="fill-primary" />
      <path
        d="M8 21C8 9 24 9 24 21"
        fill="none"
        strokeWidth="2.5"
        strokeLinecap="round"
        className="stroke-primary-foreground"
      />
      <circle cx="8" cy="21" r="3" className="fill-primary-foreground" />
      <circle cx="24" cy="21" r="3" className="fill-primary-foreground" />
    </svg>
  );
}

export function Brand({ className }: { className?: string }) {
  return (
    <span className={cn("flex items-center gap-2", className)}>
      <LogoMark className="size-7" />
      <span className="text-base font-semibold tracking-tight">unibridge</span>
    </span>
  );
}
