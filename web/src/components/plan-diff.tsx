// SPDX-License-Identifier: BSD-2-Clause
import { ArrowRight, LockOpen, ShieldAlert } from "lucide-react";
import { Fragment } from "react";
import { Ssid } from "@/components/ssid";
import { Badge } from "@/components/ui/badge";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import type {
  ChangeKind,
  ChangeResultView,
  ChangeView,
  GateRule,
  WirelessView,
  WlanSecurityView,
} from "@/lib/types";
import { cn } from "@/lib/utils";

const KIND_LABEL: Record<Exclude<ChangeKind, "UNKNOWN">, string> = {
  VLAN_CREATE: "VLAN create",
  VLAN_DELETE: "VLAN delete",
  PORT_PVID: "PVID",
  PORT_MEMBERSHIP: "Membership",
  PORT_ENABLE: "Enable",
  PORT_SPEED: "Speed",
  MIRROR: "Mirror",
  LAG: "LAG",
  SYSTEM_MGMT_VLAN: "Mgmt VLAN",
  SYSTEM_OTHER: "System",
  PORT_NAME: "Name",
  WLAN_CREATE: "New WLAN",
  WLAN_DELETE: "Remove WLAN",
  WLAN_SSID: "WLAN name",
  WLAN_SECURITY: "Security",
  WLAN_PASSPHRASE: "Password",
  WLAN_VLAN: "WLAN VLAN",
  WLAN_OPTION: "WLAN option",
  RADIO_ENABLE: "Radio on/off",
  RADIO_CHANNEL: "Channel",
  RADIO_WIDTH: "Channel width",
  RADIO_TX_POWER: "TX power",
  WIFI_COUNTRY: "Country",
};

export function kindLabel(c: ChangeView): string {
  return c.kind === "UNKNOWN" ? `Unknown change (kind ${c.kindNumber ?? "?"})` : KIND_LABEL[c.kind];
}

/** True when the change makes a network that anybody can join. */
export function opensNetwork(c: ChangeView): boolean {
  if (c.kind === "WLAN_SECURITY") return c.newValue === "open";
  // The value of a new WLAN is the quoted SSID, the security and the options.
  return c.kind === "WLAN_CREATE" && /^"(?:[^"\\]|\\.)*" open(?:,|$)/.test(c.newValue);
}

export const GATE_REASON_TEXT: Record<string, string> = {
  "first-push": "First config from the controller after adoption",
  "wide-change": "Changes more ports than the auto-apply limit",
  "mgmt-path": "Can cut the management path of the device",
  "vlan-removal": "Removes a VLAN that a port still uses",
  "vlan-mode": "Switches the device to 802.1Q VLAN mode \u2014 this resets its VLAN table",
  country: "Changes the Wi-Fi country \u2014 this changes the allowed channels and TX power",
};

/**
 * Whether the change is about a network that anybody can join. "unknown": the device did not say
 * how its networks are protected. wireless is the unit of a plan that waits for its approval: for
 * an old plan the unit says nothing, so only opensNetwork is right there.
 */
export function openNetwork(
  c: ChangeView,
  changes: ChangeView[],
  wireless?: WirelessView,
): "open" | "unknown" | undefined {
  if (opensNetwork(c)) return "open";
  // The plan can change or remove a WLAN: that counts, not how the WLAN is now.
  const after = (id: string, now?: WlanSecurityView) => {
    const of = changes.filter((o) => o.radio === c.radio && o.wlan === id);
    if (of.some((o) => o.kind === "WLAN_DELETE")) return undefined;
    const change = of.find((o) => o.kind === "WLAN_SECURITY");
    if (change) return opensNetwork(change) ? "open" : undefined;
    if (now === "open") return "open";
    return now === undefined || now === "unknown" ? "unknown" : undefined;
  };
  switch (c.kind) {
    case "WLAN_VLAN":
    case "WLAN_SSID":
    case "WLAN_OPTION":
      return after(c.wlan ?? "", findWlan(c, wireless)?.security);
    case "RADIO_ENABLE": {
      if (c.newValue === "disabled") return undefined;
      if (!wireless?.known) return "unknown";
      const all = wireless.wlans
        .filter((w) => w.radios.some((r) => r.radio === c.radio))
        .map((w) => after(w.id, w.security));
      return all.find((v) => v === "open") ?? all.find((v) => v === "unknown");
    }
  }
  return undefined;
}

/** The WLAN of a change on its radio, when the unit reports it. */
function findWlan(c: ChangeView, wireless?: WirelessView) {
  return wireless?.wlans.find((w) => w.id === c.wlan && w.radios.some((r) => r.radio === c.radio));
}

/** Plain-language text for a gate reason, or undefined when the reason is not known. */
export function gateReasonText(reason: GateRule): string | undefined {
  return Object.hasOwn(GATE_REASON_TEXT, reason) ? GATE_REASON_TEXT[reason] : undefined;
}

/** A gate reason chip. Known reasons are amber; unknown ones are neutral and show the raw id. */
export function GateReasonBadge({ reason, className }: { reason: GateRule; className?: string }) {
  const text = gateReasonText(reason);
  return (
    <Badge
      variant="outline"
      title={text ?? reason}
      data-known={text ? "true" : "false"}
      className={cn(
        "gap-1 text-[11px]",
        text
          ? "border-warning/40 bg-warning/12 text-warning"
          : "border-border bg-muted text-muted-foreground",
        className,
      )}
    >
      {text && <ShieldAlert className="size-3" aria-hidden />}
      {reason}
    </Badge>
  );
}

const WARN_TAGS = new Set(["protected-port", "vlan-in-use", "mgmt-path"]);

export interface ChangeGroup {
  key: string;
  label: string;
  changes: ChangeView[];
}

/** Changes by port, else by radio, else global. Ports come first, then radios, then global. */
export function groupChanges(changes: ChangeView[], wireless?: WirelessView): ChangeGroup[] {
  const groups = new Map<string, ChangeGroup & { order: [number, number] }>();
  for (const c of changes) {
    const radio = c.radio ?? 0;
    const [rank, n] = c.port > 0 ? [0, c.port] : radio > 0 ? [1, radio] : [2, 0];
    const key = `${rank}-${n}`;
    let group = groups.get(key);
    if (!group) {
      const band = wireless?.radios.find((r) => r.index === radio)?.band;
      const label =
        rank === 0
          ? `Port ${n}`
          : rank === 1
            ? `Radio ${n}${band ? ` \u00b7 ${band}` : ""}`
            : "Global";
      group = { key, label, changes: [], order: [rank, n] };
      groups.set(key, group);
    }
    group.changes.push(c);
  }
  return [...groups.values()].sort((a, b) => a.order[0] - b.order[0] || a.order[1] - b.order[1]);
}

export function GateReasonChips({ reasons }: { reasons: GateRule[] }) {
  if (reasons.length === 0) return null;
  return (
    <ul className="flex flex-wrap gap-2" aria-label="Gate reasons">
      {reasons.map((r) => (
        <li key={r}>
          <GateReasonBadge reason={r} />
        </li>
      ))}
    </ul>
  );
}

function ResultCell({ result }: { result?: ChangeResultView }) {
  if (!result) return <span className="text-muted-foreground">-</span>;
  if (result.ok) return <span className="font-medium text-success">OK</span>;
  return <span className="font-medium text-danger">{result.error || "Failed"}</span>;
}

/**
 * The SSID of a WLAN change when the unit reports it, else the id. The value of a new or removed
 * WLAN has its SSID, so there the id is left out.
 */
function WlanName({ change, wireless }: { change: ChangeView; wireless?: WirelessView }) {
  const ssid = findWlan(change, wireless)?.ssid;
  const named =
    (change.kind === "WLAN_CREATE" && change.newValue !== "") ||
    (change.kind === "WLAN_DELETE" && change.oldValue !== "");
  if (ssid === undefined && named) return null;
  return (
    <div className="w-max max-w-48 min-w-20 font-sans whitespace-normal">
      <span className="text-muted-foreground">WLAN </span>
      {ssid === undefined ? (
        <span className="font-mono break-all">{change.wlan}</span>
      ) : (
        <Ssid value={ssid} className="font-medium" />
      )}
    </div>
  );
}

const OLD_CLASS = "rounded bg-danger/10 px-1.5 py-0.5 text-danger";
const NEW_CLASS = "rounded bg-success/10 px-1.5 py-0.5 text-success";

function Value({ value, className }: { value: string; className: string }) {
  return (
    <span className={cn("max-w-64 min-w-0 wrap-anywhere whitespace-pre-wrap", className)}>
      <bdi>{value || "\u2014"}</bdi>
    </span>
  );
}

function ChangeValues({ change: c }: { change: ChangeView }) {
  // Never show the values of a password: they are empty or a mask.
  if (c.kind === "WLAN_PASSPHRASE") return <span>Password changed</span>;
  if (c.oldValue === "" && c.newValue === "") return <span>Changed</span>;
  if (c.kind === "WLAN_CREATE") return <Value value={c.newValue} className={NEW_CLASS} />;
  if (c.kind === "WLAN_DELETE") {
    return <Value value={c.oldValue} className={cn(OLD_CLASS, "line-through decoration-1")} />;
  }
  return (
    <span className="flex items-center gap-1.5">
      <Value value={c.oldValue} className={cn(OLD_CLASS, "line-through decoration-1")} />
      <ArrowRight className="size-3 shrink-0 text-muted-foreground" aria-label="changes to" />
      <Value value={c.newValue} className={NEW_CLASS} />
    </span>
  );
}

export function OpenNetworkBadge({
  state,
  className,
}: {
  state: "open" | "unknown" | false | undefined;
  className?: string;
}) {
  if (!state) return null;
  return (
    <Badge
      variant="outline"
      data-testid={state === "open" ? "open-wlan" : "unknown-wlan"}
      className={cn("gap-1 border-warning/40 bg-warning/12 text-[11px] text-warning", className)}
    >
      <LockOpen className="size-3" aria-hidden />
      {state === "open" ? "Open: no password" : "Security not known"}
    </Badge>
  );
}

export interface PlanDiffProps {
  changes: ChangeView[];
  gateReasons?: GateRule[];
  /** Apply results; when given, a Result column is shown. */
  results?: ChangeResultView[];
  /** The unit of the plan, for band and SSID names, and for the marks of a held plan. */
  wireless?: WirelessView;
  /** The plan waits for its approval, so the unit still has the config from before the plan. */
  held?: boolean;
  className?: string;
}

export function PlanDiff({
  changes,
  gateReasons = [],
  results,
  wireless,
  held = false,
  className,
}: PlanDiffProps) {
  const groups = groupChanges(changes, wireless);
  const showResults = !!results && results.length > 0;
  const cols = showResults ? 5 : 4;
  return (
    <div className={cn("space-y-3", className)}>
      <GateReasonChips reasons={gateReasons} />
      {changes.length === 0 ? (
        <p className="text-sm text-muted-foreground">No changes.</p>
      ) : (
        <div className="overflow-x-auto rounded-lg border">
          <Table>
            {/* On a phone each change is a block, so that the new value is not off screen. */}
            <TableHeader className="max-sm:sr-only">
              <TableRow>
                <TableHead>Kind</TableHead>
                <TableHead>Field</TableHead>
                <TableHead>Change</TableHead>
                <TableHead>Tags</TableHead>
                {showResults && <TableHead>Result</TableHead>}
              </TableRow>
            </TableHeader>
            <TableBody>
              {groups.map((group) => (
                <Fragment key={group.key}>
                  <TableRow
                    className="bg-muted/50 hover:bg-muted/50 max-sm:block"
                    data-testid="plan-diff-group"
                  >
                    <TableCell
                      colSpan={cols}
                      className="py-1 text-xs font-semibold text-muted-foreground max-sm:block"
                    >
                      {group.label}
                    </TableCell>
                  </TableRow>
                  {group.changes.map((c, i) => (
                    <TableRow
                      key={`${group.key}-${i}`}
                      data-testid="plan-diff-row"
                      className="max-sm:flex max-sm:flex-col max-sm:py-1.5"
                    >
                      <TableCell className="whitespace-nowrap max-sm:py-0.5 max-sm:font-medium">
                        {kindLabel(c)}
                      </TableCell>
                      <TableCell className="font-mono text-xs max-sm:py-0.5">
                        {c.wlan && <WlanName change={c} wireless={wireless} />}
                        {c.field}
                        {c.vlan > 0 && (
                          <span className="text-muted-foreground"> · VLAN {c.vlan}</span>
                        )}
                      </TableCell>
                      <TableCell className="max-sm:py-0.5 max-sm:whitespace-normal">
                        <div className="flex w-max max-w-full flex-col items-start gap-1 font-mono text-xs">
                          <ChangeValues change={c} />
                          <OpenNetworkBadge
                            state={
                              held ? openNetwork(c, changes, wireless) : opensNetwork(c) && "open"
                            }
                            className="font-sans"
                          />
                        </div>
                      </TableCell>
                      <TableCell
                        className={cn("max-sm:py-0.5", c.tags.length === 0 && "max-sm:hidden")}
                      >
                        <span className="flex flex-wrap gap-1">
                          {c.tags.map((t) => (
                            <Badge
                              key={t}
                              variant="outline"
                              className={cn(
                                "text-[11px]",
                                WARN_TAGS.has(t) && "border-danger/40 bg-danger/10 text-danger",
                              )}
                            >
                              {t}
                            </Badge>
                          ))}
                        </span>
                      </TableCell>
                      {showResults && (
                        <TableCell
                          className="text-xs max-sm:py-0.5 max-sm:whitespace-normal max-sm:before:content-['Result:_']"
                          data-testid="plan-diff-result"
                        >
                          <ResultCell result={results?.find((r) => r.changeIndex === c.index)} />
                        </TableCell>
                      )}
                    </TableRow>
                  ))}
                </Fragment>
              ))}
            </TableBody>
          </Table>
        </div>
      )}
    </div>
  );
}
