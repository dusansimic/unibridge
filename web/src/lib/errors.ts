// SPDX-License-Identifier: BSD-2-Clause
import { Code, ConnectError } from "@connectrpc/connect";

export function isUnauthenticated(err: unknown): boolean {
  return ConnectError.from(err).code === Code.Unauthenticated;
}

/** A short, human readable message for any thrown value. */
export function errorMessage(err: unknown): string {
  const e = ConnectError.from(err);
  if (e.code === Code.Unavailable) return "Cannot reach the server.";
  return e.rawMessage || e.message || "Unknown error";
}
