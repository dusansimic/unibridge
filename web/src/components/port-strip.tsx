// SPDX-License-Identifier: BSD-2-Clause
import { ArrowUpToLine, Lock } from "lucide-react";
import { Tooltip, TooltipContent, TooltipProvider, TooltipTrigger } from "@/components/ui/tooltip";
import type { PortStatsView, PortView } from "@/lib/types";
import { cn } from "@/lib/utils";

export type PortState = "up-1g" | "up-slow" | "down" | "disabled";

export function portState(p: Pick<PortView, "enabled" | "linkUp" | "speedMbps">): PortState {
  if (!p.enabled) return "disabled";
  if (!p.linkUp) return "down";
  return p.speedMbps >= 1000 ? "up-1g" : "up-slow";
}

const STATE_CLASS: Record<PortState, string> = {
  "up-1g": "bg-port-up border-port-up text-white dark:text-black",
  "up-slow": "bg-warning border-warning text-warning-foreground",
  down: "bg-port-down/60 border-port-down text-secondary-foreground",
  disabled: "port-disabled-stripes border-dashed border-port-disabled text-muted-foreground",
};

function speedText(p: PortView): string {
  if (!p.enabled) return "disabled";
  if (!p.linkUp) return "link down";
  return p.speedMbps >= 1000 ? `${p.speedMbps / 1000} Gbps` : `${p.speedMbps} Mbps`;
}

/** A port label that adds nothing to "Port N" is dropped. */
function usefulLabel(p: Pick<PortView, "index" | "label">): string {
  return /^port\s*\d+$/i.test(p.label.trim()) ? "" : p.label;
}

export function portDescription(p: PortView): string {
  const flags = [p.isUplink && "uplink", p.isProtected && "protected"].filter(Boolean).join(", ");
  return `Port ${p.index}${usefulLabel(p) ? ` (${usefulLabel(p)})` : ""}: ${speedText(p)}, PVID ${p.pvid || "none"}${flags ? `, ${flags}` : ""}`;
}

function vlans(v: number[]): string {
  return v.length === 0 ? "none" : v.join(", ");
}

/** Hover and focus details of a port: speed, duplex, PVID and VLAN membership when known. */
export function PortTip({ port, stats }: { port: PortView; stats?: PortStatsView }) {
  const linkUp = port.enabled && port.linkUp;
  const rows: [string, string][] = [
    ["Link", speedText(port)],
    ...(stats && linkUp
      ? ([["Duplex", stats.fullDuplex ? "Full" : "Half"]] as [string, string][])
      : []),
    ["PVID", String(port.pvid || "none")],
    ...(stats
      ? ([
          ["Untagged", vlans(stats.untagged)],
          ["Tagged", vlans(stats.tagged)],
        ] as [string, string][])
      : []),
  ];
  return (
    <div className="space-y-1" data-testid="port-tip">
      <p className="flex items-center gap-1.5 font-semibold">
        Port {port.index}
        {usefulLabel(port) && <span className="font-normal opacity-80">{usefulLabel(port)}</span>}
        {port.isUplink && (
          <span className="inline-flex items-center gap-0.5 font-normal">
            <ArrowUpToLine className="size-3" aria-hidden /> uplink
          </span>
        )}
        {port.isProtected && (
          <span className="inline-flex items-center gap-0.5 font-normal">
            <Lock className="size-3" aria-hidden /> protected
          </span>
        )}
      </p>
      <dl className="grid grid-cols-[auto_1fr] gap-x-3 gap-y-0.5">
        {rows.map(([k, v]) => (
          <div key={k} className="contents">
            <dt className="opacity-70">{k}</dt>
            <dd className="tabular-nums">{v}</dd>
          </div>
        ))}
      </dl>
    </div>
  );
}

function hasMarker(p: PortView): boolean {
  return p.isUplink || p.isProtected;
}

export interface PortStripProps {
  ports: PortView[];
  /** Per-port details for the tooltip. */
  stats?: PortStatsView[];
  onSelect?: (port: PortView) => void;
  selected?: number;
  className?: string;
  size?: "sm" | "md";
}

/** A row of switch ports, like the front panel of a switch. */
export function PortStrip({
  ports,
  stats,
  onSelect,
  selected,
  className,
  size = "md",
}: PortStripProps) {
  return (
    <TooltipProvider delayDuration={150}>
      <div
        data-testid="port-strip"
        role="group"
        aria-label="Switch ports"
        className={cn(
          "inline-flex flex-wrap items-end gap-2 rounded-lg border bg-muted/60 p-2.5",
          // Room for the markers below each line of ports.
          ports.some(hasMarker) && "gap-y-5.5 pb-5.5",
          className,
        )}
      >
        {ports.map((p) => {
          const state = portState(p);
          const box = cn(
            "relative flex flex-col items-center justify-center rounded-[5px] border-2 text-[11px] font-semibold tabular-nums",
            size === "md" ? "size-9" : "size-7",
            STATE_CLASS[state],
            selected === p.index && "ring-2 ring-ring ring-offset-1 ring-offset-background",
          );
          const inner = (
            <>
              <span>{p.index}</span>
              {hasMarker(p) && (
                // Below the box and not wider than it, so the markers stay clear of the other ports.
                <span className="absolute top-full left-1/2 mt-1.5 flex -translate-x-1/2 gap-0.5">
                  {p.isUplink && <ArrowUpToLine aria-hidden className="size-3 text-link" />}
                  {p.isProtected && <Lock aria-hidden className="size-3 text-foreground" />}
                </span>
              )}
            </>
          );
          const common = {
            "data-testid": `port-${p.index}`,
            "data-state": state,
            "aria-label": portDescription(p),
          };
          const el = onSelect ? (
            <button
              type="button"
              {...common}
              aria-pressed={selected === p.index}
              onClick={() => onSelect(p)}
              className={cn(
                box,
                "cursor-pointer outline-none focus-visible:ring-2 focus-visible:ring-ring",
              )}
            >
              {inner}
            </button>
          ) : (
            <div role="img" {...common} className={box}>
              {inner}
            </div>
          );
          return (
            <Tooltip key={p.index}>
              <TooltipTrigger asChild>{el}</TooltipTrigger>
              <TooltipContent side="top">
                <PortTip port={p} stats={stats?.find((x) => x.index === p.index)} />
              </TooltipContent>
            </Tooltip>
          );
        })}
      </div>
    </TooltipProvider>
  );
}

export function PortLegend({ className }: { className?: string }) {
  const items: { state: PortState; label: string }[] = [
    { state: "up-1g", label: "1 Gbps" },
    { state: "up-slow", label: "10/100 Mbps" },
    { state: "down", label: "Link down" },
    { state: "disabled", label: "Disabled" },
  ];
  return (
    <ul className={cn("flex flex-wrap gap-x-4 gap-y-1 text-xs text-muted-foreground", className)}>
      {items.map((i) => (
        <li key={i.state} className="flex items-center gap-1.5">
          <span
            className={cn("inline-block size-3 rounded-[3px] border-2", STATE_CLASS[i.state])}
          />
          {i.label}
        </li>
      ))}
      <li className="flex items-center gap-1.5">
        <ArrowUpToLine className="size-3.5 text-link" aria-hidden /> Uplink
      </li>
      <li className="flex items-center gap-1.5">
        <Lock className="size-3.5" aria-hidden /> Protected
      </li>
    </ul>
  );
}
