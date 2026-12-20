// SPDX-License-Identifier: BSD-2-Clause
import { createClient, type Transport } from "@connectrpc/connect";
import { useTransport } from "@connectrpc/connect-query";
import { useEffect, useRef, useState } from "react";
import { EventService } from "@/gen/unibridge/admin/v1/admin_pb";
import { mapEvent } from "@/lib/map";
import type { EventView } from "@/lib/types";

export type LiveStatus = "connecting" | "live" | "reconnecting" | "paused";

export const BACKOFF_MIN_MS = 1_000;
export const BACKOFF_MAX_MS = 30_000;

export function nextBackoff(current: number): number {
  return Math.min(current * 2, BACKOFF_MAX_MS);
}

/**
 * Runs WatchEvents until `signal` aborts. Reconnects with exponential backoff; the delay
 * resets after an event arrives. `onConnect` runs before each (re)connect so callers can
 * refetch history to fill gaps.
 */
export async function watchEventsLoop(
  transport: Transport,
  opts: {
    signal: AbortSignal;
    onEvent: (e: EventView) => void;
    onStatus: (s: LiveStatus) => void;
    onConnect?: () => void;
    sleep?: (ms: number, signal: AbortSignal) => Promise<void>;
  },
): Promise<void> {
  const client = createClient(EventService, transport);
  const sleep = opts.sleep ?? defaultSleep;
  let delay = BACKOFF_MIN_MS;
  let first = true;
  while (!opts.signal.aborted) {
    opts.onStatus(first ? "connecting" : "reconnecting");
    if (!first) opts.onConnect?.();
    first = false;
    try {
      for await (const msg of client.watchEvents({}, { signal: opts.signal })) {
        if (msg.event) {
          opts.onStatus("live");
          delay = BACKOFF_MIN_MS;
          opts.onEvent(mapEvent(msg.event));
        }
      }
    } catch {
      // fall through to backoff
    }
    if (opts.signal.aborted) return;
    opts.onStatus("reconnecting");
    await sleep(delay, opts.signal);
    delay = nextBackoff(delay);
  }
}

function defaultSleep(ms: number, signal: AbortSignal): Promise<void> {
  return new Promise((resolve) => {
    const t = setTimeout(resolve, ms);
    signal.addEventListener(
      "abort",
      () => {
        clearTimeout(t);
        resolve();
      },
      { once: true },
    );
  });
}

/** Live events from WatchEvents. While `paused`, the stream is closed. */
export function useLiveEvents(paused: boolean, onReconnect?: () => void) {
  const transport = useTransport();
  const [events, setEvents] = useState<EventView[]>([]);
  const [status, setStatus] = useState<LiveStatus>("connecting");
  const reconnectRef = useRef(onReconnect);
  useEffect(() => {
    reconnectRef.current = onReconnect;
  });

  useEffect(() => {
    if (paused) return;
    const ctrl = new AbortController();
    void watchEventsLoop(transport, {
      signal: ctrl.signal,
      onStatus: setStatus,
      onEvent: (e) => setEvents((prev) => [e, ...prev].slice(0, 500)),
      onConnect: () => reconnectRef.current?.(),
    });
    return () => ctrl.abort();
  }, [transport, paused]);

  return { events, status: paused ? ("paused" as const) : status };
}
