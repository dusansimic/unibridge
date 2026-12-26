// SPDX-License-Identifier: BSD-2-Clause
import { Activity, Clock, Cpu, ExternalLink, Network, Settings2 } from "lucide-react";
import { useState } from "react";
import { Link, useParams, useSearchParams } from "react-router";
import { useUnit } from "@/api/hooks";
import { ClientTable } from "@/components/client-table";
import { EmptyState } from "@/components/empty-state";
import { ErrorAlert } from "@/components/error-alert";
import { PageHeader } from "@/components/page-header";
import { PortLegend, PortStrip, portDescription } from "@/components/port-strip";
import { RadioCards } from "@/components/radios";
import { RelativeTime } from "@/components/relative-time";
import { SeedCard } from "@/components/seed/seed-card";
import { StatCard } from "@/components/stat-card";
import { StatusBadge } from "@/components/status-badge";
import { Skeleton } from "@/components/ui/skeleton";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { VlanMatrix } from "@/components/vlan-matrix";
import { WlanTable } from "@/components/wlan-table";
import { useDocumentTitle } from "@/hooks/use-document-title";
import { configPath } from "@/lib/config-paths";
import { DASH, fmtBytes, fmtCount } from "@/lib/format";
import { ConnectError, Code } from "@connectrpc/connect";
import type { PortStatsView, UnitView } from "@/lib/types";
import { cn } from "@/lib/utils";
import { useAuthStore } from "@/stores/auth";

// The first tab of each list is the default. A tab of the other kind in the URL falls back to it.
const TABS = {
  switch: ["ports", "vlans", "caps", "raw"],
  wireless: ["wlans", "clients", "caps", "raw"],
} as const;

function fmtSpeed(p: PortStatsView): string {
  if (!p.linkUp) return "down";
  return p.speedMbps >= 1000 ? `${p.speedMbps / 1000} Gbps` : `${p.speedMbps} Mbps`;
}

function vlanList(v: number[]): string {
  return v.length === 0 ? "-" : v.join(", ");
}

function PortsTable({ unit }: { unit: UnitView }) {
  const stats = unit.portStats ?? [];
  const bytes = unit.capabilities["byte_counters"] === true;
  if (stats.length === 0) {
    return <EmptyState title="No port data yet" description="The unit has not reported ports." />;
  }
  return (
    <Card className="overflow-x-auto p-0">
      <Table data-testid="ports-table">
        <TableHeader>
          <TableRow>
            <TableHead>Port</TableHead>
            <TableHead>Link</TableHead>
            <TableHead>Speed</TableHead>
            <TableHead>Duplex</TableHead>
            <TableHead>Enabled</TableHead>
            <TableHead className="text-right">PVID</TableHead>
            <TableHead>Untagged</TableHead>
            <TableHead>Tagged</TableHead>
            <TableHead className="text-right">RX pkts</TableHead>
            <TableHead className="text-right">TX pkts</TableHead>
            <TableHead className="text-right">RX bytes</TableHead>
            <TableHead className="text-right">TX bytes</TableHead>
            <TableHead className="text-right">Errors</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {stats.map((p) => (
            <TableRow key={p.index} data-testid={`port-row-${p.index}`}>
              <TableCell className="font-medium tabular-nums">
                {p.index}
                {p.name && <span className="ml-1.5 text-xs text-muted-foreground">{p.name}</span>}
              </TableCell>
              <TableCell>
                <span
                  className={cn(
                    "flex items-center gap-1.5 text-xs",
                    p.linkUp ? "text-success" : "text-muted-foreground",
                  )}
                >
                  <span
                    aria-hidden
                    className={cn(
                      "size-1.5 rounded-full",
                      p.linkUp ? "bg-success" : "bg-muted-foreground",
                    )}
                  />
                  {p.linkUp ? "Up" : "Down"}
                </span>
              </TableCell>
              <TableCell className="whitespace-nowrap tabular-nums">
                {p.linkUp ? fmtSpeed(p) : DASH}
              </TableCell>
              <TableCell>{p.linkUp ? (p.fullDuplex ? "Full" : "Half") : DASH}</TableCell>
              <TableCell>
                {p.enabled ? (
                  "Yes"
                ) : (
                  <Badge variant="outline" className="text-muted-foreground">
                    Disabled
                  </Badge>
                )}
              </TableCell>
              <TableCell className="text-right tabular-nums">{p.pvid || DASH}</TableCell>
              <TableCell className="tabular-nums">{vlanList(p.untagged)}</TableCell>
              <TableCell className="tabular-nums">{vlanList(p.tagged)}</TableCell>
              <TableCell className="text-right tabular-nums">{fmtCount(p.rxPackets)}</TableCell>
              <TableCell className="text-right tabular-nums">{fmtCount(p.txPackets)}</TableCell>
              <TableCell
                className="text-right whitespace-nowrap tabular-nums"
                data-testid={`rx-bytes-${p.index}`}
              >
                {bytes ? fmtBytes(p.rxBytes) : DASH}
              </TableCell>
              <TableCell
                className="text-right whitespace-nowrap tabular-nums"
                data-testid={`tx-bytes-${p.index}`}
              >
                {bytes ? fmtBytes(p.txBytes) : DASH}
              </TableCell>
              <TableCell
                className={cn(
                  "text-right tabular-nums",
                  p.rxErrors + p.txErrors > 0 && "font-medium text-danger",
                )}
              >
                {fmtCount(p.rxErrors)} / {fmtCount(p.txErrors)}
              </TableCell>
            </TableRow>
          ))}
        </TableBody>
      </Table>
    </Card>
  );
}

function CapabilityChips({ caps }: { caps: UnitView["capabilities"] }) {
  const entries = Object.entries(caps);
  if (entries.length === 0) {
    return (
      <EmptyState title="No capabilities" description="The unit has not described its device." />
    );
  }
  return (
    <ul
      className="grid gap-2 sm:grid-cols-2 lg:grid-cols-3"
      aria-label="Capabilities"
      data-testid="capabilities"
    >
      {entries.map(([k, v]) => {
        const on = typeof v === "number" ? v > 0 : typeof v === "string" ? v !== "not known" : v;
        return (
          <li
            key={k}
            data-capability={k}
            data-on={on}
            className="flex items-center justify-between gap-2 rounded-lg border bg-card px-3 py-1.5"
          >
            <span className="font-mono text-xs">{k}</span>
            {typeof v !== "boolean" ? (
              <span className="text-right text-xs font-semibold break-words tabular-nums">{v}</span>
            ) : (
              <Badge
                variant="outline"
                className={cn(
                  "text-[11px]",
                  v
                    ? "border-success/40 bg-success/10 text-success"
                    : "border-border text-muted-foreground",
                )}
              >
                {v ? "on" : "off"}
              </Badge>
            )}
          </li>
        );
      })}
    </ul>
  );
}

const NOT_READ = "unibridge has not read this device yet.";

function RawTab({ unit }: { unit: UnitView }) {
  const wifi = unit.wireless;
  const raw = {
    id: unit.id,
    kind: unit.kind,
    target: unit.target,
    driver: unit.driver,
    model: unit.model,
    mac: unit.mac,
    serial: unit.serial,
    adopted: unit.adopted,
    inform_state: unit.informState,
    health: unit.health,
    last_inform: unit.lastInform?.toISOString() ?? null,
    last_collect: unit.lastCollect?.toISOString() ?? null,
    snapshot_at: unit.snapshotAt?.toISOString() ?? null,
    held_plan_id: unit.heldPlanId || null,
    ...(wifi
      ? {
          country: wifi.country || null,
          radios: wifi.radios.map((r) => ({ index: r.index, name: r.name, band: r.band })),
          wlans: wifi.known ? wifi.wlans.length : null,
          clients: wifi.known ? wifi.clients.length : null,
        }
      : { port_map: unit.portMap ?? null }),
    controller_url: unit.controllerUrl ?? null,
    last_error: unit.lastError || null,
  };
  return (
    <pre
      className="max-w-full overflow-x-auto rounded-lg border bg-muted/50 p-3 font-mono text-xs"
      data-testid="raw"
    >
      {JSON.stringify(raw, null, 2)}
    </pre>
  );
}

function DetailSkeleton() {
  return (
    <div className="space-y-4" data-testid="loading" aria-busy="true">
      <Skeleton className="h-8 w-64" />
      <div className="grid grid-cols-2 gap-3 lg:grid-cols-4">
        {Array.from({ length: 4 }, (_, i) => (
          <Skeleton key={i} className="h-20" />
        ))}
      </div>
      <Skeleton className="h-32" />
      <Skeleton className="h-48" />
    </div>
  );
}

export function UnitDetailPage() {
  const { id = "" } = useParams();
  const q = useUnit(id);
  const unit = q.data;
  const [selected, setSelected] = useState<number | undefined>();
  const [params, setParams] = useSearchParams();
  const rawTab = params.get("tab");
  const admin = useAuthStore((s) => s.user?.isAdmin ?? false);

  useDocumentTitle(unit?.name ?? "Unit");

  if (q.isPending) return <DetailSkeleton />;
  const notFound = q.isError && ConnectError.from(q.error).code === Code.NotFound;
  if (notFound || (q.isSuccess && !unit)) {
    return (
      <EmptyState
        title="Unit not found"
        description={`No unit with id "${id}".`}
        action={
          <Button asChild variant="outline" size="sm">
            <Link to="/units">Back to units</Link>
          </Button>
        }
      />
    );
  }
  if (q.isError || !unit) {
    return <ErrorAlert error={q.error} onRetry={() => void q.refetch()} retrying={q.isFetching} />;
  }
  const sel = unit.ports.find((p) => p.index === selected);
  const wifi = unit.wireless;
  const tabs = TABS[unit.kind];
  const tab = tabs.find((t) => t === rawTab) ?? tabs[0];

  return (
    <>
      <PageHeader
        title={unit.name}
        description={
          <>
            {unit.modelDisplay} <span className="font-mono text-xs">({unit.model})</span>
            {" · "}
            {unit.target} · {unit.driver}
          </>
        }
        actions={
          <>
            <StatusBadge status={unit.health} />
            <StatusBadge status={unit.informState} />
            {admin && (
              <Button asChild variant="link" size="sm" className="px-1">
                <Link to={configPath(unit.target)}>
                  <Settings2 /> Edit config
                </Link>
              </Button>
            )}
          </>
        }
      />
      {unit.heldPlanId > 0 && (
        <Alert className="mb-4 border-warning/40" data-testid="held-plan-alert">
          <AlertTitle>Plan {unit.heldPlanId} is waiting for approval</AlertTitle>
          <AlertDescription>
            <Link className="text-link hover:underline" to={`/plans/${unit.heldPlanId}`}>
              Review the plan
            </Link>
          </AlertDescription>
        </Alert>
      )}
      <SeedCard unit={unit} className="mb-4" />
      {unit.lastError && (
        <Alert variant="destructive" className="mb-4">
          <AlertTitle>Last error</AlertTitle>
          <AlertDescription className="font-mono text-xs break-all">
            {unit.lastError}
          </AlertDescription>
        </Alert>
      )}
      <div className="mb-4 grid grid-cols-2 gap-3 lg:grid-cols-4">
        <StatCard
          label="Last inform"
          value={<RelativeTime date={unit.lastInform} />}
          hint={
            unit.controllerUrl ? (
              <a
                href={unit.controllerUrl}
                target="_blank"
                rel="noreferrer"
                className="inline-flex items-center gap-1 break-all text-link hover:underline"
              >
                Controller <ExternalLink className="size-3" aria-hidden />
              </a>
            ) : (
              "No controller URL yet"
            )
          }
          icon={Clock}
        />
        <StatCard
          label="Last collect"
          value={<RelativeTime date={unit.lastCollect} />}
          icon={Activity}
        />
        <StatCard
          label="MAC"
          value={<span className="font-mono text-base">{unit.mac}</span>}
          icon={Network}
        />
        <StatCard
          label="Serial"
          value={<span className="font-mono text-base">{unit.serial}</span>}
          icon={Cpu}
        />
      </div>
      {wifi ? (
        <Card className="mb-4 gap-3 py-4">
          <CardHeader className="px-4">
            <CardTitle className="text-sm">
              Radios
              {wifi.country && (
                <span className="ml-2 font-normal text-muted-foreground">
                  Country {wifi.country}
                </span>
              )}
            </CardTitle>
          </CardHeader>
          <CardContent className="px-4">
            <RadioCards radios={wifi.radios} />
          </CardContent>
        </Card>
      ) : (
        <Card className="mb-4 gap-3 py-4">
          <CardHeader className="px-4">
            <CardTitle className="text-sm">Front panel</CardTitle>
          </CardHeader>
          <CardContent className="space-y-3 px-4">
            {unit.ports.length === 0 ? (
              <p className="text-sm text-muted-foreground">No port data yet.</p>
            ) : (
              <PortStrip
                ports={unit.ports}
                stats={unit.portStats}
                onSelect={(p) => setSelected(p.index)}
                selected={selected}
              />
            )}
            <PortLegend />
            <p className="min-h-5 text-sm text-muted-foreground" aria-live="polite">
              {sel ? portDescription(sel) : "Select a port to see details."}
            </p>
          </CardContent>
        </Card>
      )}
      <Tabs
        value={tab}
        onValueChange={(v) => setParams(v === tabs[0] ? {} : { tab: v }, { replace: true })}
      >
        <TabsList className="max-w-full overflow-x-auto">
          {wifi ? (
            <>
              <TabsTrigger value="wlans">WLANs</TabsTrigger>
              <TabsTrigger value="clients">Clients</TabsTrigger>
            </>
          ) : (
            <>
              <TabsTrigger value="ports">Ports</TabsTrigger>
              <TabsTrigger value="vlans">VLANs</TabsTrigger>
            </>
          )}
          <TabsTrigger value="caps">Capabilities</TabsTrigger>
          <TabsTrigger value="raw">Raw</TabsTrigger>
        </TabsList>
        {wifi ? (
          <>
            <TabsContent value="wlans" className="mt-3">
              {wifi.known ? (
                <WlanTable wlans={wifi.wlans} counters={wifi.counters} />
              ) : (
                <EmptyState title="No WLAN data yet" description={NOT_READ} />
              )}
            </TabsContent>
            <TabsContent value="clients" className="mt-3">
              {wifi.known ? (
                <ClientTable clients={wifi.clients} counters={wifi.counters} />
              ) : (
                <EmptyState title="No client data yet" description={NOT_READ} />
              )}
            </TabsContent>
          </>
        ) : (
          <>
            <TabsContent value="ports" className="mt-3">
              <PortsTable unit={unit} />
            </TabsContent>
            <TabsContent value="vlans" className="mt-3">
              {unit.vlans.length === 0 ? (
                <EmptyState title="No VLAN data" description="The device has not reported VLANs." />
              ) : (
                <VlanMatrix ports={unit.membership} vlans={unit.vlans} />
              )}
            </TabsContent>
          </>
        )}
        <TabsContent value="caps" className="mt-3">
          <CapabilityChips caps={unit.capabilities} />
        </TabsContent>
        <TabsContent value="raw" className="mt-3">
          <RawTab unit={unit} />
        </TabsContent>
      </Tabs>
    </>
  );
}
