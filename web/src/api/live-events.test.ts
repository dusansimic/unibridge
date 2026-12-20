// SPDX-License-Identifier: BSD-2-Clause
import { Code, ConnectError, createRouterTransport } from "@connectrpc/connect";
import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { describe, expect, it, vi } from "vitest";
import { BACKOFF_MAX_MS, nextBackoff, watchEventsLoop, type LiveStatus } from "@/api/live-events";
import { EventService, WatchEventsResponseSchema } from "@/gen/unibridge/admin/v1/admin_pb";
import { filterEvents, mergeEvents } from "@/lib/events";
import type { EventView } from "@/lib/types";

const ev = (id: number, unitId = "a/0", kind = "health"): EventView => ({
  id,
  unitId,
  kind,
  message: `m${id}`,
  at: new Date(id * 1000),
});

describe("mergeEvents / filterEvents", () => {
  it("dedupes by id, sorts newest first and filters", () => {
    const merged = mergeEvents([ev(1), ev(2, "b/0")], [ev(3), ev(2, "b/0", "error")]);
    expect(merged.map((e) => e.id)).toEqual([3, 2, 1]);
    expect(merged[1]?.kind).toBe("error");
    expect(filterEvents(merged, "b/0", "").map((e) => e.id)).toEqual([2]);
    expect(filterEvents(merged, "", "health").map((e) => e.id)).toEqual([3, 1]);
  });
});

describe("watchEventsLoop", () => {
  it("doubles the delay up to a cap", () => {
    expect(nextBackoff(1000)).toBe(2000);
    expect(nextBackoff(BACKOFF_MAX_MS)).toBe(BACKOFF_MAX_MS);
  });

  it("delivers events and reconnects with backoff after failures", async () => {
    let calls = 0;
    const transport = createRouterTransport(({ service }) => {
      service(EventService, {
        async *watchEvents() {
          calls++;
          if (calls < 3) throw new ConnectError("down", Code.Unavailable);
          yield create(WatchEventsResponseSchema, {
            event: {
              id: 9n,
              unitId: "a/0",
              kind: "health",
              message: "hi",
              at: timestampFromDate(new Date(0)),
            },
          });
        },
      });
    });
    const ctrl = new AbortController();
    const delays: number[] = [];
    const statuses: LiveStatus[] = [];
    const received: EventView[] = [];
    const onConnect = vi.fn();
    await watchEventsLoop(transport, {
      signal: ctrl.signal,
      onStatus: (s) => statuses.push(s),
      onEvent: (e) => {
        received.push(e);
        ctrl.abort();
      },
      onConnect,
      sleep: (ms) => {
        delays.push(ms);
        return Promise.resolve();
      },
    });
    expect(received.map((e) => e.id)).toEqual([9]);
    expect(delays).toEqual([1000, 2000]);
    expect(onConnect).toHaveBeenCalledTimes(2);
    expect(statuses).toContain("reconnecting");
    expect(statuses).toContain("live");
  });
});
