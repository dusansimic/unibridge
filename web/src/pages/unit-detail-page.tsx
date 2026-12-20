// SPDX-License-Identifier: BSD-2-Clause
import { Activity, Clock, Cpu, Network } from "lucide-react";
import { useState } from "react";
import { Link, useParams } from "react-router";
import { EmptyState } from "@/components/empty-state";
import { PageHeader } from "@/components/page-header";
import { PortLegend, PortStrip, portDescription } from "@/components/port-strip";
import { RelativeTime } from "@/components/relative-time";
import { StatCard } from "@/components/stat-card";
import { StatusBadge } from "@/components/status-badge";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { VlanMatrix } from "@/components/vlan-matrix";
import { findUnit } from "@/demo/fixtures";

export function UnitDetailPage() {
  const { id = "" } = useParams();
  const unit = findUnit(id);
  const [selected, setSelected] = useState<number | undefined>();

  if (!unit) {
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
  const sel = unit.ports.find((p) => p.index === selected);

  return (
    <>
      <PageHeader
        title={unit.name}
        description={`${unit.modelDisplay} · ${unit.target} · ${unit.driver}`}
        actions={<StatusBadge status={unit.health} />}
      />
      {unit.lastError && (
        <Alert variant="destructive" className="mb-4">
          <AlertTitle>Last error</AlertTitle>
          <AlertDescription className="font-mono text-xs">{unit.lastError}</AlertDescription>
        </Alert>
      )}
      <div className="mb-4 grid grid-cols-2 gap-3 lg:grid-cols-4">
        <StatCard
          label="Inform"
          value={<StatusBadge status={unit.informState} />}
          icon={Activity}
        />
        <StatCard
          label="Last inform"
          value={<RelativeTime date={unit.lastInform} />}
          icon={Clock}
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
      <Card className="mb-4 gap-3 py-4">
        <CardHeader className="px-4">
          <CardTitle className="text-sm">Ports</CardTitle>
        </CardHeader>
        <CardContent className="space-y-3 px-4">
          <PortStrip
            ports={unit.ports}
            onSelect={(p) => setSelected(p.index)}
            selected={selected}
          />
          <PortLegend />
          <p className="min-h-5 text-sm text-muted-foreground" aria-live="polite">
            {sel ? portDescription(sel) : "Select a port to see details."}
          </p>
        </CardContent>
      </Card>
      <Tabs defaultValue="vlans">
        <TabsList>
          <TabsTrigger value="vlans">VLAN membership</TabsTrigger>
          <TabsTrigger value="caps">Capabilities</TabsTrigger>
          <TabsTrigger value="inform">Last inform</TabsTrigger>
        </TabsList>
        <TabsContent value="vlans" className="mt-3">
          <VlanMatrix ports={unit.membership} vlans={unit.vlans} />
        </TabsContent>
        <TabsContent value="caps" className="mt-3">
          <Card className="py-4">
            <CardContent className="grid gap-x-6 gap-y-1.5 px-4 text-sm sm:grid-cols-2 lg:grid-cols-3">
              {Object.entries(unit.capabilities).map(([k, v]) => (
                <div key={k} className="flex justify-between gap-2 border-b py-1 last:border-0">
                  <span className="font-mono text-xs text-muted-foreground">{k}</span>
                  <span className="text-xs font-medium">
                    {typeof v === "boolean" ? (v ? "yes" : "no") : v}
                  </span>
                </div>
              ))}
            </CardContent>
          </Card>
        </TabsContent>
        <TabsContent value="inform" className="mt-3">
          <pre className="overflow-x-auto rounded-lg border bg-muted/50 p-3 font-mono text-xs">
            {JSON.stringify(
              {
                mac: unit.mac,
                model: unit.model,
                authkey: "[redacted]",
                num_port: unit.ports.length,
              },
              null,
              2,
            )}
          </pre>
        </TabsContent>
      </Tabs>
    </>
  );
}
