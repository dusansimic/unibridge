// SPDX-License-Identifier: BSD-2-Clause
import { Lock } from "lucide-react";
import { Link } from "react-router";
import { EmptyState } from "@/components/empty-state";
import { Button } from "@/components/ui/button";

export function AdminsOnly() {
  return (
    <EmptyState
      icon={Lock}
      title="Admins only"
      description="Only an admin can see and change the configuration."
      action={
        <Button asChild variant="outline" size="sm">
          <Link to="/units">Back to units</Link>
        </Button>
      }
    />
  );
}
