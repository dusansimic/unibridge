// SPDX-License-Identifier: BSD-2-Clause
import { PageHeader } from "@/components/page-header";
import { RelativeTime } from "@/components/relative-time";
import { Badge } from "@/components/ui/badge";
import { Card } from "@/components/ui/card";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { users } from "@/demo/fixtures";

export function UsersPage() {
  return (
    <>
      <PageHeader title="Users" description="Admin accounts and their active sessions." />
      <Card className="overflow-x-auto p-0">
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>User</TableHead>
              <TableHead>Role</TableHead>
              <TableHead className="text-right">Sessions</TableHead>
              <TableHead>Last seen</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {users.map((u) => (
              <TableRow key={u.id}>
                <TableCell className="font-medium">{u.username}</TableCell>
                <TableCell>
                  <Badge variant={u.isAdmin ? "default" : "secondary"}>
                    {u.isAdmin ? "Admin" : "Viewer"}
                  </Badge>
                </TableCell>
                <TableCell className="text-right tabular-nums">{u.sessions}</TableCell>
                <TableCell className="text-muted-foreground">
                  <RelativeTime date={u.lastSeen} />
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      </Card>
    </>
  );
}
