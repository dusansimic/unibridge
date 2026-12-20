// SPDX-License-Identifier: BSD-2-Clause
import { TransportProvider } from "@connectrpc/connect-query";
import { QueryClientProvider } from "@tanstack/react-query";
import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { App } from "@/app";
import { ThemeProvider } from "@/components/theme-provider";
import { Toaster } from "@/components/ui/sonner";
import { TooltipProvider } from "@/components/ui/tooltip";
import { createQueryClient } from "@/lib/query-client";
import { handleSessionExpired } from "@/lib/session";
import { transport } from "@/lib/transport";
import "./index.css";

const queryClient = createQueryClient(() => handleSessionExpired(queryClient));

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <ThemeProvider>
      <TransportProvider transport={transport}>
        <QueryClientProvider client={queryClient}>
          <TooltipProvider>
            <App />
            <Toaster richColors closeButton />
          </TooltipProvider>
        </QueryClientProvider>
      </TransportProvider>
    </ThemeProvider>
  </StrictMode>,
);
