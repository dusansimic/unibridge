// SPDX-License-Identifier: BSD-2-Clause
import { createClient, type CallOptions, type Transport } from "@connectrpc/connect";
import { AuthService, type User } from "@/gen/unibridge/admin/v1/admin_pb";
import { isUnauthenticated } from "@/lib/errors";
import type { AuthUser } from "@/stores/auth";

export interface Credentials {
  username: string;
  password: string;
}

export function toAuthUser(u: User | undefined): AuthUser {
  if (!u) throw new Error("The server returned no user.");
  return { id: String(u.id), username: u.username, isAdmin: u.isAdmin };
}

/** After this time without an answer a login fails, so that the user can try again. */
export const LOGIN_TIMEOUT_MS = 20_000;

/** Returns the signed in user, or null when there is no valid session. */
export async function fetchMe(
  transport: Transport,
  options?: CallOptions,
): Promise<AuthUser | null> {
  const client = createClient(AuthService, transport);
  try {
    const res = await client.me({}, options);
    return toAuthUser(res.user);
  } catch (e) {
    if (isUnauthenticated(e)) return null;
    throw e;
  }
}

/** Calls AuthService.Login (sets the session cookie), then confirms with Me. */
export async function login(transport: Transport, credentials: Credentials): Promise<AuthUser> {
  const client = createClient(AuthService, transport);
  const options = { timeoutMs: LOGIN_TIMEOUT_MS };
  await client.login({ username: credentials.username, password: credentials.password }, options);
  const me = await fetchMe(transport, options);
  if (!me) throw new Error("Signed in, but the session was not accepted. Check cookie settings.");
  return me;
}

export async function logout(transport: Transport): Promise<void> {
  const client = createClient(AuthService, transport);
  try {
    await client.logout({});
  } catch {
    // The session may already be gone; the local state is cleared either way.
  }
}

/** Only same-origin absolute paths are allowed as a post-login target. */
export function safeNextPath(next: string | null | undefined): string {
  if (!next || !next.startsWith("/") || next.startsWith("//") || next.startsWith("/login")) {
    return "/units";
  }
  return next;
}
