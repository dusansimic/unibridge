// SPDX-License-Identifier: BSD-2-Clause
import { createConnectTransport } from "@connectrpc/connect-web";

/**
 * ConnectRPC transport for the admin API. Requests go to the page origin so the
 * Vite dev proxy (and the embedded production server) handle routing. The session
 * cookie is HttpOnly, so every request must send credentials.
 */
export const transport = createConnectTransport({
  baseUrl: window.location.origin,
  fetch: (input, init) => fetch(input, { ...init, credentials: "include" }),
});
