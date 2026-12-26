// SPDX-License-Identifier: BSD-2-Clause
// connect-query hooks. Every hook maps protobuf messages to view-model types.
import { createClient } from "@connectrpc/connect";
import { skipToken, useMutation, useQuery, useTransport } from "@connectrpc/connect-query";
import { useQuery as useRqQuery, useQueryClient } from "@tanstack/react-query";
import {
  ConfigService,
  ControllerService,
  EventService,
  ListSessionsRequestSchema,
  PlanService,
  SeedService,
  UnitService,
  UserService,
} from "@/gen/unibridge/admin/v1/admin_pb";
import {
  mapConfigOptions,
  mapController,
  mapEvent,
  mapPlan,
  mapSeed,
  mapSession,
  mapTarget,
  mapUnhandledKey,
  mapUnit,
  mapUser,
} from "@/lib/map";
import type { SessionView, UserView } from "@/lib/types";

export const POLL_MS = 5_000;

export function useUnits() {
  return useQuery(
    UnitService.method.listUnits,
    {},
    { refetchInterval: POLL_MS, select: (r) => r.units.map(mapUnit) },
  );
}

/** An empty id asks for nothing. */
export function useUnit(id: string) {
  return useQuery(UnitService.method.getUnit, id === "" ? skipToken : { id }, {
    refetchInterval: POLL_MS,
    select: (r) => (r.unit ? mapUnit(r.unit) : undefined),
  });
}

export function usePlans() {
  return useQuery(
    PlanService.method.listPlans,
    {},
    { refetchInterval: 2 * POLL_MS, select: (r) => r.plans.map(mapPlan) },
  );
}

export function usePlan(id: number) {
  return useQuery(
    PlanService.method.getPlan,
    { id: BigInt(id) },
    {
      refetchInterval: POLL_MS,
      select: (r) => (r.plan ? mapPlan(r.plan) : undefined),
    },
  );
}

/** Approves a held plan, then refreshes everything that depends on it. */
export function useApprovePlan() {
  const qc = useQueryClient();
  return useMutation(PlanService.method.approvePlan, {
    onSuccess: () => qc.invalidateQueries(),
  });
}

export function useUnhandledKeys() {
  return useQuery(
    UnitService.method.listUnhandledKeys,
    {},
    { refetchInterval: 3 * POLL_MS, select: (r) => r.keys.map(mapUnhandledKey) },
  );
}

export const EVENT_HISTORY_LIMIT = 200;

export function useEventHistory() {
  return useQuery(
    EventService.method.listEvents,
    { limit: EVENT_HISTORY_LIMIT },
    { select: (r) => r.events.map(mapEvent) },
  );
}

export function useUsers(enabled: boolean) {
  return useQuery(UserService.method.listUsers, enabled ? {} : skipToken, {
    select: (r): UserView[] => r.users.map(mapUser),
  });
}

export function useCreateUser() {
  const qc = useQueryClient();
  return useMutation(UserService.method.createUser, {
    onSuccess: () => qc.invalidateQueries(),
  });
}

export function useDeleteUser() {
  const qc = useQueryClient();
  return useMutation(UserService.method.deleteUser, {
    onSuccess: () => qc.invalidateQueries(),
  });
}

export function useChangePassword() {
  return useMutation(UserService.method.changePassword);
}

export function useRevokeSession() {
  const qc = useQueryClient();
  return useMutation(UserService.method.revokeSession, {
    onSuccess: () => qc.invalidateQueries(),
  });
}

/**
 * True when the generated client has `allUsers` on ListSessionsRequest. Checked against the
 * schema, so the code works both before and after the field is generated.
 */
export const LIST_ALL_SESSIONS = "allUsers" in ListSessionsRequestSchema.field;

/**
 * Sessions of the calling user. Admins also see every other user's sessions: one call with
 * `allUsers` when the API has it, else one ListSessions call per user id.
 */
export function useSessions(admin: boolean, userIds: bigint[] | null) {
  const transport = useTransport();
  const all = admin && LIST_ALL_SESSIONS;
  const key = all ? "all" : userIds ? userIds.map(String).join(",") : "own";
  return useRqQuery<SessionView[]>({
    queryKey: ["sessions", key],
    staleTime: 2_000,
    queryFn: async () => {
      const client = createClient(UserService, transport);
      if (all) {
        const r = await client.listSessions({ allUsers: true } as Parameters<
          typeof client.listSessions
        >[0]);
        return r.sessions.map(mapSession);
      }
      const requests = userIds && userIds.length > 0 ? userIds : [0n];
      const results = await Promise.all(requests.map((userId) => client.listSessions({ userId })));
      const seen = new Map<string, SessionView>();
      for (const r of results) for (const s of r.sessions) seen.set(s.id, mapSession(s));
      return [...seen.values()];
    },
  });
}

/** The targets with their config. `poll` keeps the problem texts of the list current. */
export function useTargets(enabled: boolean) {
  return useQuery(ConfigService.method.listTargets, enabled ? {} : skipToken, {
    refetchInterval: POLL_MS,
    select: (r) => ({ targets: r.targets.map(mapTarget), fileTargets: r.fileTargets }),
  });
}

/**
 * The target that a form loads. The form keeps its own copy, so a later refetch changes nothing in
 * it. It does not use a cached list that is older than the page: its etag must be current.
 */
export function useTargetSource(name: string | null) {
  return useQuery(ConfigService.method.listTargets, name === null ? skipToken : {}, {
    refetchOnMount: "always",
    select: (r) => r.targets.find((t) => t.spec?.name === name),
  });
}

export function useConfigOptions(enabled: boolean) {
  return useQuery(ConfigService.method.getConfigOptions, enabled ? {} : skipToken, {
    staleTime: Infinity,
    select: mapConfigOptions,
  });
}

// A request with a typed secret must not stay in the mutation cache: gcTime 0 here, and the
// caller resets the mutation. No timeout: a save waits for a running apply. networkMode "always":
// without a network a write must fail now, not start later when the user does not expect it.

export function useCreateTarget() {
  const qc = useQueryClient();
  return useMutation(ConfigService.method.createTarget, {
    networkMode: "always",
    gcTime: 0,
    onSuccess: () => qc.invalidateQueries(),
  });
}

export function useUpdateTarget() {
  const qc = useQueryClient();
  return useMutation(ConfigService.method.updateTarget, {
    networkMode: "always",
    gcTime: 0,
    onSuccess: () => qc.invalidateQueries(),
  });
}

export function useDeleteTarget() {
  const qc = useQueryClient();
  return useMutation(ConfigService.method.deleteTarget, {
    networkMode: "always",
    onSuccess: () => qc.invalidateQueries(),
  });
}

/** The connection to the UniFi controller; null when there is none. */
export function useController() {
  return useQuery(
    ControllerService.method.getController,
    {},
    {
      refetchInterval: POLL_MS,
      select: (r) => (r.controller ? mapController(r.controller) : null),
    },
  );
}

/** The connection that the form loads, like useTargetSource. */
export function useControllerSource() {
  return useQuery(
    ControllerService.method.getController,
    {},
    {
      refetchOnMount: "always",
      select: (r) => (r.controller ? mapController(r.controller) : null),
    },
  );
}

// As for targets: a request with a typed key must not stay in the mutation cache.

export function useSaveController() {
  const qc = useQueryClient();
  return useMutation(ControllerService.method.saveController, {
    networkMode: "always",
    gcTime: 0,
    onSuccess: () => qc.invalidateQueries(),
  });
}

export function useTestController() {
  return useMutation(ControllerService.method.testController, {
    networkMode: "always",
    gcTime: 0,
  });
}

/** Reads the certificate of a console. A mutation: it runs only when the user asks. */
export function useControllerCertificate() {
  return useMutation(ControllerService.method.getControllerCertificate, { networkMode: "always" });
}

export function useDeleteController() {
  const qc = useQueryClient();
  return useMutation(ControllerService.method.deleteController, {
    networkMode: "always",
    onSuccess: () => qc.invalidateQueries(),
  });
}

// The plan of a seed is not a query: nothing may load it again or swap it under the user. The page
// asks for it when it opens and when the selection changes. Only the answer to the newest request
// counts.
export function useSeedPlan() {
  return useMutation(SeedService.method.planSeed, { networkMode: "always", retry: false });
}

/** Writes to the controller. Never sent a second time by itself. */
export function useApplySeed() {
  const qc = useQueryClient();
  return useMutation(SeedService.method.applySeed, {
    networkMode: "always",
    retry: false,
    // Also after an error: the writes can be done. Not awaited: the result shows at once.
    onSettled: () => {
      void qc.invalidateQueries();
    },
  });
}

export function useSeeds(unitId: string) {
  return useQuery(
    SeedService.method.listSeeds,
    { unitId },
    {
      refetchInterval: POLL_MS,
      refetchOnMount: "always",
      select: (r) => r.seeds.map(mapSeed),
    },
  );
}
