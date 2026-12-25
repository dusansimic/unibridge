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

/** The wait time from a Retry-After header in minutes, rounded up. Undefined without a usable value. */
function retryAfterMinutes(e: ConnectError): number | undefined {
  const value = e.metadata.get("Retry-After");
  if (!value || !/^\d+$/.test(value)) return undefined;
  return Math.max(1, Math.ceil(Number(value) / 60));
}

/** The message for a failed AuthService.Login. */
export function loginErrorMessage(err: unknown): string {
  // Errors of the UI itself, for example a session cookie that the browser did not keep.
  if (!(err instanceof ConnectError)) return errorMessage(err);
  switch (err.code) {
    case Code.Unauthenticated:
      return "Wrong username or password.";
    case Code.ResourceExhausted: {
      const minutes = retryAfterMinutes(err);
      const when =
        minutes === undefined ? "later" : `in ${minutes} ${minutes === 1 ? "minute" : "minutes"}`;
      return `Too many failed sign-in attempts. Try again ${when}.`;
    }
    case Code.Unavailable:
    case Code.DeadlineExceeded:
      return "Cannot reach the server. Check your connection and try again.";
    default:
      return `The server could not sign you in (${errorMessage(err)}). Try again.`;
  }
}
