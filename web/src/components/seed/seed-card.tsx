// SPDX-License-Identifier: BSD-2-Clause
import { ArrowRight, CopyPlus } from "lucide-react";
import { Link } from "react-router";
import { unitPath } from "@/components/unit-card";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import type { UnitView } from "@/lib/types";
import { cn } from "@/lib/utils";
import { useAuthStore } from "@/stores/auth";

export function seedPath(unitId: string): string {
  return `${unitPath(unitId)}/seed`;
}

/** The way to the seed page. Only admins see it, only before the first push, and not for an access point (no ports). */
export function SeedCard({ unit, className }: { unit: UnitView; className?: string }) {
  const admin = useAuthStore((s) => s.user?.isAdmin ?? false);
  if (!admin || !unit.adopted || unit.firstPushDone || !unit.portMap?.profilePortCount) return null;
  return (
    <Card className={cn("gap-2 py-4", className)} data-testid="seed-card">
      <CardHeader className="px-4">
        <CardTitle className="flex items-center gap-2 text-sm">
          <CopyPlus className="size-4 text-link" aria-hidden />
          <h2>Copy the switch config to UniFi</h2>
        </CardTitle>
      </CardHeader>
      <CardContent className="flex flex-col items-start gap-3 px-4 sm:flex-row sm:items-center sm:justify-between">
        <p className="text-muted-foreground">
          Before the first push, unibridge can write the port config of this switch into UniFi, so
          that the push changes little or nothing. Nothing is written before you confirm.
        </p>
        <Button asChild variant="outline" size="sm">
          <Link to={seedPath(unit.id)}>
            Review the copy <ArrowRight />
          </Link>
        </Button>
      </CardContent>
    </Card>
  );
}
