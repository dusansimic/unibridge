// SPDX-License-Identifier: BSD-2-Clause
// The targets and their units, and the connection to the UniFi controller, for admins.
import { AlertCircle, Pencil, Plus, Settings2, Trash2, TriangleAlert } from "lucide-react";
import { useState } from "react";
import { Link } from "react-router";
import { useTargets } from "@/api/hooks";
import { AdminsOnly } from "@/components/config/admins-only";
import { ControllerCard } from "@/components/config/controller-card";
import { DeleteTargetDialog, type DeleteRequest } from "@/components/config/delete-target-dialog";
import { EmptyState } from "@/components/empty-state";
import { ErrorAlert } from "@/components/error-alert";
import { PageHeader } from "@/components/page-header";
import { RelativeTime } from "@/components/relative-time";
import { CardGridSkeleton } from "@/components/table-skeleton";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardFooter, CardHeader, CardTitle } from "@/components/ui/card";
import { FileTargets } from "@/gen/unibridge/admin/v1/admin_pb";
import { useDocumentTitle } from "@/hooks/use-document-title";
import { configPath } from "@/lib/config-paths";
import type { TargetUnitView, TargetView } from "@/lib/types";
import { useAuthStore } from "@/stores/auth";

function FileBanner({ file }: { file: FileTargets }) {
  if (file === FileTargets.IGNORED) {
    return (
      <Alert className="mb-4" data-testid="file-banner">
        <AlertCircle />
        <AlertDescription>
          unibridge.yaml still has a targets block. unibridge does not use it any more. Remove the
          block from the file.
        </AlertDescription>
      </Alert>
    );
  }
  if (file === FileTargets.IGNORED_CHANGED) {
    return (
      <Alert className="mb-4 border-warning/40 bg-warning/12" data-testid="file-banner">
        <TriangleAlert className="text-warning" />
        <AlertDescription className="text-warning">
          The targets block in unibridge.yaml changed after the import. The change has no effect.
          Make the change here, then remove the block from the file.
        </AlertDescription>
      </Alert>
    );
  }
  return null;
}

function unitSummary(u: TargetUnitView): string {
  if (u.accessPoint) return `Access point (experimental) · gate ${u.gateEnabled ? "on" : "off"}`;
  const protectedPorts = `${u.protected.length === 1 ? "protected port" : "protected ports"} ${u.protected.join(", ")}`;
  const gate = u.gateEnabled ? `gate on, max ${u.maxPorts} ports` : "gate off";
  return `Uplink ${u.uplink} · ${protectedPorts} · ${gate}`;
}

function TargetCard({
  target,
  onDelete,
}: {
  target: TargetView;
  onDelete: (t: DeleteRequest) => void;
}) {
  return (
    <Card data-testid={`target-${target.name}`} className="gap-3">
      <CardHeader>
        <CardTitle className="flex flex-wrap items-center gap-2">
          <h2 className="break-all">{target.name}</h2>
          <Badge variant="secondary">{target.driver || "no driver"}</Badge>
        </CardTitle>
        <p className="font-mono text-xs break-all text-muted-foreground">
          {target.address || "No address"}
        </p>
      </CardHeader>
      <CardContent className="space-y-3">
        {target.problem && (
          <Alert variant="destructive" data-testid="target-problem">
            <AlertCircle />
            <AlertTitle>The target cannot start</AlertTitle>
            <AlertDescription className="break-words whitespace-pre-line">
              {target.problem}
            </AlertDescription>
          </Alert>
        )}
        <ul className="divide-y rounded-lg border" aria-label={`Units of ${target.name}`}>
          {target.units.map((u) => (
            <li key={u.index} className="px-3 py-2">
              <p className="font-medium">
                Unit {u.index} <span className="font-mono text-xs">{u.model}</span>
              </p>
              <p className="text-xs text-muted-foreground">{unitSummary(u)}</p>
            </li>
          ))}
          {target.units.length === 0 && (
            <li className="px-3 py-2 text-xs text-muted-foreground">No units</li>
          )}
        </ul>
      </CardContent>
      <CardFooter className="mt-auto flex-wrap justify-between gap-2">
        <p className="text-xs text-muted-foreground">
          {target.updatedBy ? `Changed by ${target.updatedBy}` : "Changed"},{" "}
          <RelativeTime date={target.updatedAt} />
        </p>
        <div className="flex gap-2">
          <Button asChild variant="outline" size="sm">
            <Link to={configPath(target.name)} aria-label={`Edit ${target.name}`}>
              <Pencil /> Edit
            </Link>
          </Button>
          <Button
            variant="destructive"
            size="sm"
            aria-label={`Delete ${target.name}`}
            onClick={() => onDelete({ name: target.name, etag: target.etag })}
          >
            <Trash2 /> Delete
          </Button>
        </div>
      </CardFooter>
    </Card>
  );
}

function AddTarget() {
  return (
    <Button asChild size="sm">
      <Link to="/config/new">
        <Plus /> Add target
      </Link>
    </Button>
  );
}

export function ConfigPage() {
  useDocumentTitle("Configuration");
  const admin = useAuthStore((s) => s.user?.isAdmin ?? false);
  const q = useTargets(admin);
  const [toDelete, setToDelete] = useState<DeleteRequest | null>(null);

  if (!admin) return <AdminsOnly />;

  return (
    <>
      <PageHeader
        title="Configuration"
        description="The targets and their units."
        actions={q.data && q.data.targets.length > 0 ? <AddTarget /> : undefined}
      />
      {q.data && <FileBanner file={q.data.fileTargets} />}
      {q.isPending ? (
        <CardGridSkeleton count={2} />
      ) : !q.data ? (
        <ErrorAlert error={q.error} onRetry={() => void q.refetch()} retrying={q.isFetching} />
      ) : q.data.targets.length === 0 ? (
        <EmptyState
          icon={Settings2}
          title="No targets"
          description="A target is a switch that unibridge shows to the controller."
          action={<AddTarget />}
        />
      ) : (
        <div className="grid gap-4 lg:grid-cols-2">
          {q.data.targets.map((t) => (
            <TargetCard key={t.name} target={t} onDelete={setToDelete} />
          ))}
        </div>
      )}
      <ControllerCard />
      {toDelete && (
        <DeleteTargetDialog
          target={toDelete}
          onClose={() => setToDelete(null)}
          onFailed={() => void q.refetch()}
        />
      )}
    </>
  );
}
