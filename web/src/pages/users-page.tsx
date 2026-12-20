// SPDX-License-Identifier: BSD-2-Clause
import { KeyRound, Trash2, UserPlus } from "lucide-react";
import { useState } from "react";
import { toast } from "sonner";
import { useDeleteUser, useRevokeSession, useSessions, useUsers } from "@/api/hooks";
import { ChangePasswordDialog } from "@/components/change-password-dialog";
import { CreateUserDialog } from "@/components/create-user-dialog";
import { EmptyState } from "@/components/empty-state";
import { ErrorAlert } from "@/components/error-alert";
import { PageHeader } from "@/components/page-header";
import { RelativeTime } from "@/components/relative-time";
import { TableSkeleton } from "@/components/table-skeleton";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { useDocumentTitle } from "@/hooks/use-document-title";
import { errorMessage } from "@/lib/errors";
import type { SessionView, UserView } from "@/lib/types";
import { useAuthStore } from "@/stores/auth";

function UsersSection({ me }: { me: { id: string } }) {
  const users = useUsers(true);
  const del = useDeleteUser();
  const [creating, setCreating] = useState(false);
  const [toDelete, setToDelete] = useState<UserView | null>(null);

  function confirmDelete() {
    if (!toDelete) return;
    const target = toDelete;
    del.mutate(
      { id: BigInt(target.id) },
      {
        onSuccess: () => {
          toast.success(`User ${target.username} deleted.`);
          setToDelete(null);
        },
        onError: (e) => toast.error(`Could not delete ${target.username}: ${errorMessage(e)}`),
      },
    );
  }

  return (
    <section aria-labelledby="users-heading" className="space-y-3">
      <div className="flex items-center justify-between gap-2">
        <h2 id="users-heading" className="text-base font-semibold">
          Users
        </h2>
        <Button size="sm" onClick={() => setCreating(true)}>
          <UserPlus /> Create user
        </Button>
      </div>
      {users.isPending ? (
        <TableSkeleton rows={3} />
      ) : users.isError ? (
        <ErrorAlert
          error={users.error}
          onRetry={() => void users.refetch()}
          retrying={users.isFetching}
        />
      ) : (
        <Card className="overflow-x-auto p-0">
          <Table data-testid="users-table">
            <TableHeader>
              <TableRow>
                <TableHead>User</TableHead>
                <TableHead>Role</TableHead>
                <TableHead>Created</TableHead>
                <TableHead className="w-0">
                  <span className="sr-only">Actions</span>
                </TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {users.data.map((u) => (
                <TableRow key={u.id}>
                  <TableCell className="font-medium">
                    {u.username}
                    {u.id === me.id && (
                      <span className="ml-1.5 text-xs text-muted-foreground">(you)</span>
                    )}
                  </TableCell>
                  <TableCell>
                    <Badge variant={u.isAdmin ? "default" : "secondary"}>
                      {u.isAdmin ? "Admin" : "User"}
                    </Badge>
                  </TableCell>
                  <TableCell className="text-muted-foreground">
                    <RelativeTime date={u.createdAt} />
                  </TableCell>
                  <TableCell className="text-right">
                    <Button
                      size="icon-sm"
                      variant="ghost"
                      aria-label={`Delete user ${u.username}`}
                      disabled={u.id === me.id}
                      title={u.id === me.id ? "You cannot delete your own account" : undefined}
                      onClick={() => setToDelete(u)}
                    >
                      <Trash2 />
                    </Button>
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </Card>
      )}
      <CreateUserDialog open={creating} onOpenChange={setCreating} />
      <Dialog open={toDelete !== null} onOpenChange={(o) => !o && setToDelete(null)}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>Delete user {toDelete?.username}?</DialogTitle>
            <DialogDescription>
              The account and all its sessions are removed. This cannot be undone.
            </DialogDescription>
          </DialogHeader>
          <DialogFooter>
            <Button variant="outline" onClick={() => setToDelete(null)}>
              Cancel
            </Button>
            <Button variant="destructive" onClick={confirmDelete} disabled={del.isPending}>
              <Trash2 /> Delete
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </section>
  );
}

function SessionsSection({ isAdmin }: { isAdmin: boolean }) {
  const users = useUsers(isAdmin);
  const ids = isAdmin ? (users.data ?? []).map((u) => BigInt(u.id)) : null;
  const sessions = useSessions(isAdmin, isAdmin && users.isPending ? [] : ids);
  const revoke = useRevokeSession();

  function onRevoke(s: SessionView) {
    revoke.mutate(
      { id: s.id },
      {
        onSuccess: () => toast.success("Session revoked."),
        onError: (e) => toast.error(`Could not revoke the session: ${errorMessage(e)}`),
      },
    );
  }

  return (
    <section aria-labelledby="sessions-heading" className="space-y-3">
      <h2 id="sessions-heading" className="text-base font-semibold">
        Sessions
      </h2>
      {sessions.isPending ? (
        <TableSkeleton rows={3} />
      ) : sessions.isError ? (
        <ErrorAlert
          error={sessions.error}
          onRetry={() => void sessions.refetch()}
          retrying={sessions.isFetching}
        />
      ) : sessions.data.length === 0 ? (
        <EmptyState title="No active sessions" />
      ) : (
        <Card className="overflow-x-auto p-0">
          <Table data-testid="sessions-table">
            <TableHeader>
              <TableRow>
                {isAdmin && <TableHead>User</TableHead>}
                <TableHead>Client</TableHead>
                <TableHead>IP</TableHead>
                <TableHead>Last seen</TableHead>
                <TableHead>Expires</TableHead>
                <TableHead className="w-0">
                  <span className="sr-only">Actions</span>
                </TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {sessions.data.map((s) => (
                <TableRow key={s.id}>
                  {isAdmin && <TableCell className="font-medium">{s.username}</TableCell>}
                  <TableCell className="max-w-64 truncate" title={s.userAgent}>
                    {s.userAgent || "unknown"}
                    {s.current && (
                      <Badge variant="secondary" className="ml-1.5">
                        This session
                      </Badge>
                    )}
                  </TableCell>
                  <TableCell className="font-mono text-xs">{s.ip || "-"}</TableCell>
                  <TableCell className="whitespace-nowrap text-muted-foreground">
                    <RelativeTime date={s.lastSeenAt} />
                  </TableCell>
                  <TableCell className="whitespace-nowrap text-muted-foreground">
                    <RelativeTime date={s.expiresAt} />
                  </TableCell>
                  <TableCell className="text-right">
                    <Button
                      size="sm"
                      variant="outline"
                      disabled={s.current || revoke.isPending}
                      aria-label={`Revoke session of ${s.username}${s.ip ? ` from ${s.ip}` : ""}`}
                      onClick={() => onRevoke(s)}
                    >
                      Revoke
                    </Button>
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </Card>
      )}
    </section>
  );
}

export function UsersPage() {
  useDocumentTitle("Users");
  const me = useAuthStore((s) => s.user);
  const [changing, setChanging] = useState(false);
  if (!me) return null;

  return (
    <>
      <PageHeader
        title="Users"
        description={
          me.isAdmin ? "Accounts, sessions and your password." : "Your sessions and your password."
        }
      />
      <div className="space-y-6">
        <Card className="gap-2 py-4">
          <CardHeader className="px-4">
            <CardTitle className="text-sm">Your account</CardTitle>
          </CardHeader>
          <CardContent className="flex flex-wrap items-center justify-between gap-3 px-4">
            <div className="text-sm">
              Signed in as <span className="font-medium">{me.username}</span>{" "}
              <Badge variant={me.isAdmin ? "default" : "secondary"} className="ml-1">
                {me.isAdmin ? "Admin" : "User"}
              </Badge>
            </div>
            <Button size="sm" variant="outline" onClick={() => setChanging(true)}>
              <KeyRound /> Change password
            </Button>
          </CardContent>
        </Card>
        {me.isAdmin && <UsersSection me={me} />}
        <SessionsSection isAdmin={me.isAdmin} />
      </div>
      <ChangePasswordDialog open={changing} onOpenChange={setChanging} />
    </>
  );
}
