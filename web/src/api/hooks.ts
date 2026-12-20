// SPDX-License-Identifier: BSD-2-Clause
// connect-query hooks. Every hook maps protobuf messages to view-model types.
import { createClient } from "@connectrpc/connect";
import { skipToken, useMutation, useQuery, useTransport } from "@connectrpc/connect-query";
import { useQuery as useRqQuery, useQueryClient } from "@tanstack/react-query";
import {
  EventService,
  PlanService,
  UnitService,
  UserService,
} from "@/gen/unibridge/admin/v1/admin_pb";
import { mapEvent, mapPlan, mapSession, mapUnhandledKey, mapUnit, mapUser } from "@/lib/map";
import type { SessionView, UserView } from "@/lib/types";

export const POLL_MS = 5_000;

export function useUnits() {
  return useQuery(
    UnitService.method.listUnits,
    {},
    { refetchInterval: POLL_MS, select: (r) => r.units.map(mapUnit) },
  );
}

export function useUnit(id: string) {
  return useQuery(
    UnitService.method.getUnit,
    { id },
    {
      refetchInterval: POLL_MS,
      select: (r) => (r.unit ? mapUnit(r.unit) : undefined),
    },
  );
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
 * Sessions of the calling user. Admins also see every other user's sessions: the API has no
 * "all users" option, so one ListSessions call is made per user.
 */
export function useSessions(userIds: bigint[] | null) {
  const transport = useTransport();
  const key = userIds ? userIds.map(String).join(",") : "own";
  return useRqQuery<SessionView[]>({
    queryKey: ["sessions", key],
    staleTime: 2_000,
    queryFn: async () => {
      const client = createClient(UserService, transport);
      const requests = userIds && userIds.length > 0 ? userIds : [0n];
      const all = await Promise.all(requests.map((userId) => client.listSessions({ userId })));
      const seen = new Map<string, SessionView>();
      for (const r of all) for (const s of r.sessions) seen.set(s.id, mapSession(s));
      return [...seen.values()];
    },
  });
}
