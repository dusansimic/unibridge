// SPDX-License-Identifier: BSD-2-Clause
// Create or edit one target. The page loads the target one time and gives it to the form.
import { ArrowLeft } from "lucide-react";
import { useState } from "react";
import { Link, useParams, useSearchParams } from "react-router";
import { useConfigOptions, useTargetSource } from "@/api/hooks";
import { AdminsOnly } from "@/components/config/admins-only";
import { TargetFormView, type TargetSource } from "@/components/config/target-form";
import { EmptyState } from "@/components/empty-state";
import { ErrorAlert } from "@/components/error-alert";
import { PageHeader } from "@/components/page-header";
import { PageSkeleton } from "@/components/table-skeleton";
import { Button } from "@/components/ui/button";
import type { Target } from "@/gen/unibridge/admin/v1/admin_pb";
import { useDocumentTitle } from "@/hooks/use-document-title";
import { blankForm, formFromSpec } from "@/lib/config-form";
import type { ConfigOptionsView } from "@/lib/types";
import { useAuthStore } from "@/stores/auth";

interface Loaded extends TargetSource {
  /** A new number mounts a new form. */
  version: number;
}

function fromTarget(t: Target | undefined, version: number): Loaded | null {
  return t?.spec
    ? { initial: formFromSpec(t.spec), etag: t.etag, problem: t.problem, version }
    : null;
}

function Editor({ name, options }: { name: string | null; options: ConfigOptionsView }) {
  const target = useTargetSource(name);
  const [loaded, setLoaded] = useState<Loaded | null>(() =>
    name === null ? { initial: blankForm(), etag: null, problem: "", version: 0 } : null,
  );

  // Takes the first answer from the server only. Later ones do not change the form.
  if (!loaded && target.isFetchedAfterMount) {
    const first = fromTarget(target.data, 0);
    if (first) setLoaded(first);
  }

  async function reload() {
    const r = await target.refetch({ throwOnError: true });
    // Gone: the form stays, so that the user can copy the values.
    const next = fromTarget(r.data, (loaded?.version ?? 0) + 1);
    if (!next) throw new Error("The target does not exist any more.");
    setLoaded(next);
  }

  if (loaded) {
    return (
      <TargetFormView key={loaded.version} source={loaded} options={options} onReload={reload} />
    );
  }
  if (target.isError) {
    return (
      <ErrorAlert
        error={target.error}
        onRetry={() => void target.refetch()}
        retrying={target.isFetching}
      />
    );
  }
  if (!target.isFetchedAfterMount) return <PageSkeleton />;
  return (
    <EmptyState
      title="Target not found"
      description={`No target with the name "${name}".`}
      action={
        <Button asChild variant="outline" size="sm">
          <Link to="/config">Back to configuration</Link>
        </Button>
      }
    />
  );
}

export function ConfigEditPage() {
  const params = useParams();
  const [search] = useSearchParams();
  // /config/new?target=new edits the target with the name "new". See configPath.
  const name = params.name ?? search.get("target");
  const admin = useAuthStore((s) => s.user?.isAdmin ?? false);
  const options = useConfigOptions(admin);
  const title = name === null ? "Add target" : `Edit ${name}`;
  useDocumentTitle(title);

  if (!admin) return <AdminsOnly />;

  return (
    <div className="mx-auto w-full max-w-3xl">
      <PageHeader
        title={title}
        actions={
          <Button asChild variant="ghost" size="sm">
            <Link to="/config">
              <ArrowLeft /> Configuration
            </Link>
          </Button>
        }
      />
      {options.data ? (
        <Editor key={name ?? ""} name={name} options={options.data} />
      ) : options.isError ? (
        <ErrorAlert
          error={options.error}
          onRetry={() => void options.refetch()}
          retrying={options.isFetching}
        />
      ) : (
        <PageSkeleton />
      )}
    </div>
  );
}
