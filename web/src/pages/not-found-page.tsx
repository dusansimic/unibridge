// SPDX-License-Identifier: BSD-2-Clause
import { SearchX } from "lucide-react";
import { Link } from "react-router";
import { EmptyState } from "@/components/empty-state";
import { Button } from "@/components/ui/button";

export function NotFoundPage() {
  return (
    <div className="mx-auto max-w-md p-6">
      <EmptyState
        icon={SearchX}
        title="Page not found"
        description="This page does not exist."
        action={
          <Button asChild size="sm">
            <Link to="/units">Go to units</Link>
          </Button>
        }
      />
    </div>
  );
}
