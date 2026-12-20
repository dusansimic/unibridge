// SPDX-License-Identifier: BSD-2-Clause
import { MutationCache, QueryCache, QueryClient } from "@tanstack/react-query";
import { isUnauthenticated } from "@/lib/errors";

/**
 * Creates the app query client. `onUnauthenticated` runs when any query or mutation fails
 * because the session is gone (expired or revoked).
 */
export function createQueryClient(onUnauthenticated?: () => void): QueryClient {
  const handle = (err: unknown) => {
    if (isUnauthenticated(err)) onUnauthenticated?.();
  };
  return new QueryClient({
    queryCache: new QueryCache({ onError: handle }),
    mutationCache: new MutationCache({ onError: handle }),
    defaultOptions: {
      queries: {
        staleTime: 2_000,
        retry: (count, err) => !isUnauthenticated(err) && count < 1,
        refetchOnWindowFocus: false,
      },
    },
  });
}
