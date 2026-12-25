// SPDX-License-Identifier: BSD-2-Clause
import { Code, ConnectError } from "@connectrpc/connect";
import { afterEach, expect, it, vi } from "vitest";
import { apiFetch } from "@/lib/transport";

afterEach(() => vi.unstubAllGlobals());

it("reports a request without a response as unavailable", async () => {
  vi.stubGlobal("fetch", () => Promise.reject(new TypeError("Failed to fetch")));
  const err = await apiFetch("/x").catch((e: unknown) => e);
  expect(err).toBeInstanceOf(ConnectError);
  expect((err as ConnectError).code).toBe(Code.Unavailable);
});

it("does not change an abort", async () => {
  const abort = new DOMException("stop", "AbortError");
  vi.stubGlobal("fetch", () => Promise.reject(abort));
  await expect(apiFetch("/x")).rejects.toBe(abort);
});
