// SPDX-License-Identifier: BSD-2-Clause
// The connection to the UniFi controller. The page loads it one time and gives it to the form.
import { ArrowLeft } from "lucide-react";
import { useState } from "react";
import { Link } from "react-router";
import { useControllerSource } from "@/api/hooks";
import { AdminsOnly } from "@/components/config/admins-only";
import { ControllerFormView, type ControllerSource } from "@/components/config/controller-form";
import { ErrorAlert } from "@/components/error-alert";
import { PageHeader } from "@/components/page-header";
import { PageSkeleton } from "@/components/table-skeleton";
import { Button } from "@/components/ui/button";
import { useDocumentTitle } from "@/hooks/use-document-title";
import { blankController, controllerForm } from "@/lib/controller-form";
import type { ControllerView } from "@/lib/types";
import { useAuthStore } from "@/stores/auth";

interface Loaded extends ControllerSource {
  /** A new number mounts a new form. */
  version: number;
}

function load(c: ControllerView | null, version: number): Loaded {
  return c
    ? { initial: controllerForm(c), etag: c.etag, problem: c.problem, version }
    : { initial: blankController(), etag: null, problem: "", version };
}

function Editor() {
  const controller = useControllerSource();
  const [loaded, setLoaded] = useState<Loaded | null>(null);

  // Takes the first answer from the server only. Later ones do not change the form.
  if (!loaded && controller.isFetchedAfterMount && controller.data !== undefined) {
    setLoaded(load(controller.data, 0));
  }

  async function reload() {
    const r = await controller.refetch({ throwOnError: true });
    setLoaded(load(r.data ?? null, (loaded?.version ?? 0) + 1));
  }

  if (loaded) {
    return <ControllerFormView key={loaded.version} source={loaded} onReload={reload} />;
  }
  if (controller.isError) {
    return (
      <ErrorAlert
        error={controller.error}
        onRetry={() => void controller.refetch()}
        retrying={controller.isFetching}
      />
    );
  }
  return <PageSkeleton />;
}

export function ControllerPage() {
  const admin = useAuthStore((s) => s.user?.isAdmin ?? false);
  useDocumentTitle("Controller API");

  if (!admin) return <AdminsOnly />;

  return (
    <div className="mx-auto w-full max-w-3xl">
      <PageHeader
        title="Controller API"
        description="The connection to the UniFi Network application. This is optional."
        actions={
          <Button asChild variant="ghost" size="sm">
            <Link to="/config">
              <ArrowLeft /> Configuration
            </Link>
          </Button>
        }
      />
      <Editor />
    </div>
  );
}
