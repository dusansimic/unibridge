// SPDX-License-Identifier: BSD-2-Clause
import type { LucideIcon } from "lucide-react";
import { Card, CardContent } from "@/components/ui/card";
import { cn } from "@/lib/utils";

export function StatCard({
  label,
  value,
  hint,
  icon: Icon,
  tone,
  className,
  ...rest
}: {
  label: string;
  value: React.ReactNode;
  hint?: React.ReactNode;
  icon?: LucideIcon;
  /** Highlights the card when the value needs attention. */
  tone?: "warning" | "danger";
  className?: string;
  "data-testid"?: string;
}) {
  return (
    <Card
      className={cn(
        "gap-0 py-0",
        tone === "warning" && "border-warning/50 bg-warning/5",
        tone === "danger" && "border-danger/50 bg-danger/5",
        className,
      )}
      {...rest}
    >
      <CardContent className="flex items-start justify-between gap-3 p-4">
        <div className="min-w-0">
          <p className="text-xs font-medium text-muted-foreground">{label}</p>
          <p className="mt-1 truncate text-xl font-semibold tracking-tight">{value}</p>
          {hint && <p className="mt-0.5 text-xs text-muted-foreground">{hint}</p>}
        </div>
        {Icon && (
          <Icon
            className={cn(
              "size-4 shrink-0 text-muted-foreground",
              tone === "warning" && "text-warning",
              tone === "danger" && "text-danger",
            )}
            aria-hidden
          />
        )}
      </CardContent>
    </Card>
  );
}
