// SPDX-License-Identifier: BSD-2-Clause
import type { Transport } from "@connectrpc/connect";
import { TransportProvider } from "@connectrpc/connect-query";
import { QueryClientProvider } from "@tanstack/react-query";
import { render } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { createQueryClient } from "@/lib/query-client";

export function renderWithApp(ui: React.ReactNode, opts: { transport: Transport; route?: string }) {
  const queryClient = createQueryClient();
  return {
    queryClient,
    ...render(
      <TransportProvider transport={opts.transport}>
        <QueryClientProvider client={queryClient}>
          <MemoryRouter initialEntries={[opts.route ?? "/"]}>{ui}</MemoryRouter>
        </QueryClientProvider>
      </TransportProvider>,
    ),
  };
}
