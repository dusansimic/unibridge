// SPDX-License-Identifier: BSD-2-Clause
// The connection to the UniFi controller on the config page. It loads on its own: its failure does
// not hide the targets.
import { AlertCircle, Pencil, ShieldCheck, Trash2 } from "lucide-react";
import { useState } from "react";
import { Link } from "react-router";
import { useController } from "@/api/hooks";
import { DeleteControllerDialog } from "@/components/config/delete-controller-dialog";
import { ErrorAlert } from "@/components/error-alert";
import { RelativeTime } from "@/components/relative-time";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardFooter, CardHeader, CardTitle } from "@/components/ui/card";
import { Skeleton } from "@/components/ui/skeleton";
import { CONTROLLER_PATH } from "@/lib/config-paths";
import type { ControllerView } from "@/lib/types";

function Item({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <div className="min-w-0">
      <dt className="text-xs text-muted-foreground">{label}</dt>
      <dd className="break-all">{children}</dd>
    </div>
  );
}

function Connection({ c, onRemove }: { c: ControllerView; onRemove: (etag: string) => void }) {
  return (
    <>
      <CardContent className="space-y-3">
        {c.problem && (
          <Alert variant="destructive" data-testid="controller-problem">
            <AlertCircle />
            <AlertTitle>The connection cannot be used</AlertTitle>
            <AlertDescription className="break-words whitespace-pre-line">
              {c.problem}
            </AlertDescription>
          </Alert>
        )}
        <dl className="grid gap-x-4 gap-y-2 sm:grid-cols-2">
          <Item label="Address">
            <span className="font-mono text-xs">{c.url}</span>
          </Item>
          <Item label="Site">
            <span className="font-mono text-xs">{c.site || "default"}</span>
          </Item>
          <Item label="Certificate">
            {c.fingerprint ? (
              <span className="flex items-center gap-1.5">
                <ShieldCheck className="size-4 shrink-0 text-success" aria-hidden />
                Certificate pinned
              </span>
            ) : (
              "Certificate checked by the system CAs"
            )}
          </Item>
          <Item label="API key">
            {c.keyEnv ? (
              <>
                Variable <span className="font-mono text-xs">{c.keyEnv}</span>
              </>
            ) : c.keyStored ? (
              "Stored"
            ) : (
              "Missing"
            )}
          </Item>
        </dl>
      </CardContent>
      <CardFooter className="flex-wrap justify-between gap-2">
        <p className="text-xs text-muted-foreground">
          {c.updatedBy ? `Changed by ${c.updatedBy}` : "Changed"},{" "}
          <RelativeTime date={c.updatedAt} />
        </p>
        <div className="flex gap-2">
          <Button asChild variant="outline" size="sm">
            <Link to={CONTROLLER_PATH} aria-label="Edit the Controller API">
              <Pencil /> Edit
            </Link>
          </Button>
          <Button
            variant="destructive"
            size="sm"
            aria-label="Remove the Controller API"
            onClick={() => onRemove(c.etag)}
          >
            <Trash2 /> Remove
          </Button>
        </div>
      </CardFooter>
    </>
  );
}

export function ControllerCard() {
  const q = useController();
  const [toRemove, setToRemove] = useState<string | null>(null);

  return (
    <>
      <Card data-testid="controller-card" className="mt-4 gap-3">
        <CardHeader>
          <CardTitle>
            <h2>Controller API</h2>
          </CardTitle>
        </CardHeader>
        {q.data ? (
          <Connection c={q.data} onRemove={setToRemove} />
        ) : (
          <CardContent>
            {q.data === null ? (
              <div className="flex flex-col items-start gap-3 sm:flex-row sm:items-center sm:justify-between">
                <p className="text-muted-foreground">
                  unibridge can read and prepare the UniFi config of a new switch before its first
                  push. This is optional.
                </p>
                <Button asChild variant="outline" size="sm">
                  <Link to={CONTROLLER_PATH} aria-label="Set up the Controller API">
                    Set up
                  </Link>
                </Button>
              </div>
            ) : q.isError ? (
              <ErrorAlert
                title="Could not load the connection"
                error={q.error}
                onRetry={() => void q.refetch()}
                retrying={q.isFetching}
              />
            ) : (
              <Skeleton className="h-8 w-full" />
            )}
          </CardContent>
        )}
      </Card>
      {toRemove !== null && (
        <DeleteControllerDialog
          etag={toRemove}
          onClose={() => setToRemove(null)}
          onFailed={() => void q.refetch()}
        />
      )}
    </>
  );
}
