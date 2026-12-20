// SPDX-License-Identifier: BSD-2-Clause
import { Badge } from "@/components/ui/badge";
import type { InformState, PlanStatus, UnitHealth } from "@/lib/types";
import { cn } from "@/lib/utils";

export type StatusKind = UnitHealth | InformState | PlanStatus;

export type Tone = "success" | "danger" | "warning" | "primary" | "muted";

const STATUS: Record<StatusKind, { label: string; tone: Tone }> = {
  healthy: { label: "Healthy", tone: "success" },
  unhealthy: { label: "Unhealthy", tone: "danger" },
  starting: { label: "Starting", tone: "primary" },
  connected: { label: "Connected", tone: "success" },
  adopting: { label: "Adopting", tone: "primary" },
  pending: { label: "Pending adoption", tone: "warning" },
  paused: { label: "Paused", tone: "warning" },
  held: { label: "Held", tone: "warning" },
  applied: { label: "Applied", tone: "success" },
  failed: { label: "Failed", tone: "danger" },
  superseded: { label: "Superseded", tone: "muted" },
  "auto-applied": { label: "Auto-applied", tone: "primary" },
};

export const TONE_CLASS: Record<Tone, { badge: string; dot: string }> = {
  success: {
    badge: "bg-success/12 text-success border-success/30",
    dot: "bg-success",
  },
  danger: {
    badge: "bg-danger/12 text-danger border-danger/30",
    dot: "bg-danger",
  },
  warning: {
    badge: "bg-warning/12 text-warning border-warning/30",
    dot: "bg-warning",
  },
  primary: {
    badge: "bg-primary/12 text-accent-foreground border-primary/30",
    dot: "bg-primary",
  },
  muted: {
    badge: "bg-muted text-muted-foreground border-border",
    dot: "bg-muted-foreground",
  },
};

export function StatusBadge({ status, className }: { status: StatusKind; className?: string }) {
  const def = STATUS[status];
  const tone = TONE_CLASS[def.tone];
  return (
    <Badge
      variant="outline"
      data-status={status}
      data-tone={def.tone}
      className={cn("gap-1.5 font-medium", tone.badge, className)}
    >
      <span aria-hidden className={cn("size-1.5 rounded-full", tone.dot)} />
      {def.label}
    </Badge>
  );
}
