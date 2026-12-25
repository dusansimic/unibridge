// SPDX-License-Identifier: BSD-2-Clause
import { Code, ConnectError } from "@connectrpc/connect";
import { createConnectTransport } from "@connectrpc/connect-web";

/**
 * Fetch that sends the session cookie. `fetch` rejects with a TypeError when there is no HTTP
 * response at all. That becomes `unavailable`, so the UI can tell it from an error of the server.
 */
export const apiFetch: typeof globalThis.fetch = async (input, init) => {
  try {
    return await fetch(input, { ...init, credentials: "include" });
  } catch (e) {
    if (e instanceof TypeError) {
      throw new ConnectError(e.message, Code.Unavailable, undefined, undefined, e);
    }
    throw e;
  }
};

/**
 * ConnectRPC transport for the admin API. Requests go to the page origin so the
 * Vite dev proxy (and the embedded production server) handle routing. The session
 * cookie is HttpOnly, so every request must send credentials.
 */
export const transport = createConnectTransport({
  baseUrl: window.location.origin,
  fetch: apiFetch,
});
