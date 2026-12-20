// SPDX-License-Identifier: BSD-2-Clause
import { PageHeader } from "@/components/page-header";
import { UnitCard } from "@/components/unit-card";
import { units } from "@/demo/fixtures";

export function UnitsPage() {
  return (
    <>
      <PageHeader title="Units" description="Devices presented to the controller." />
      <div className="grid gap-4 sm:grid-cols-2 xl:grid-cols-3">
        {units.map((u) => (
          <UnitCard key={u.id} unit={u} />
        ))}
      </div>
    </>
  );
}
