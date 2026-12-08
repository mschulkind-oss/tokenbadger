import { act, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { useEvents } from "./useEvents";

class FakeEventSource {
  static instances: FakeEventSource[] = [];
  readonly url: string;
  closed = false;
  private listeners = new Map<
    string,
    Array<(event: Event | MessageEvent<string>) => void>
  >();

  constructor(url: string) {
    this.url = url;
    FakeEventSource.instances.push(this);
  }

  addEventListener(
    type: string,
    listener: (event: Event | MessageEvent<string>) => void,
  ) {
    this.listeners.set(type, [...(this.listeners.get(type) ?? []), listener]);
  }

  close() {
    this.closed = true;
  }

  emit(type: string, data?: string) {
    const event =
      data === undefined ? new Event(type) : new MessageEvent(type, { data });
    for (const listener of this.listeners.get(type) ?? []) listener(event);
  }
}

beforeEach(() => {
  FakeEventSource.instances = [];
  vi.useFakeTimers();
  vi.stubGlobal("EventSource", FakeEventSource);
});

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("useEvents", () => {
  it("skips EventSource and timers completely in offline mode", () => {
    const onFallbackPoll = vi.fn();
    const { result } = renderHook(() =>
      useEvents({ mode: "offline", onFallbackPoll }),
    );
    expect(result.current.connection).toBe("offline");
    expect(result.current.reconnecting).toBe(false);
    expect(FakeEventSource.instances).toHaveLength(0);

    act(() => {
      vi.advanceTimersByTime(30_000);
    });
    expect(onFallbackPoll).not.toHaveBeenCalled();
  });

  it("connects to /api/v1/events in live mode and dispatches typed frames", () => {
    const onActivitySnapshot = vi.fn();
    const onLedgerGeneration = vi.fn();
    const onQuotaUpdated = vi.fn();
    const onExploreUpdated = vi.fn();

    const { result, unmount } = renderHook(() =>
      useEvents({
        mode: "live",
        onActivitySnapshot,
        onLedgerGeneration,
        onQuotaUpdated,
        onExploreUpdated,
      }),
    );

    const es = FakeEventSource.instances[0]!;
    expect(es.url).toBe("/api/v1/events");

    act(() => es.emit("open"));
    expect(result.current.connection).toBe("connected");

    act(() => es.emit("activity_snapshot", JSON.stringify({ version: 1 })));
    act(() => es.emit("ledger_generation", JSON.stringify({ generation: 42 })));
    act(() => es.emit("quota_updated", JSON.stringify({ provider: "claude" })));
    act(() => es.emit("explore_updated", JSON.stringify({ scope: "all" })));

    expect(onActivitySnapshot).toHaveBeenCalledWith({ version: 1 });
    expect(onLedgerGeneration).toHaveBeenCalledWith({ generation: 42 });
    expect(onQuotaUpdated).toHaveBeenCalledWith({ provider: "claude" });
    expect(onExploreUpdated).toHaveBeenCalledWith({ scope: "all" });

    unmount();
    expect(es.closed).toBe(true);
  });

  it("marks reconnecting after 5s, polls visibly every 15s, and repairs on reconnect", () => {
    const onReconnect = vi.fn();
    const onFallbackPoll = vi.fn();

    const { result } = renderHook(() =>
      useEvents({
        mode: "live",
        onReconnect,
        onFallbackPoll,
      }),
    );

    const es = FakeEventSource.instances[0]!;
    act(() => es.emit("open"));
    act(() => es.emit("error"));
    expect(result.current.connection).toBe("disconnected");
    expect(result.current.reconnecting).toBe(false);

    act(() => {
      vi.advanceTimersByTime(5000);
    });
    expect(result.current.reconnecting).toBe(true);

    act(() => {
      vi.advanceTimersByTime(10000);
    });
    expect(onFallbackPoll).toHaveBeenCalledTimes(1);

    act(() => es.emit("open"));
    expect(result.current.connection).toBe("connected");
    expect(result.current.reconnecting).toBe(false);
    expect(onReconnect).toHaveBeenCalledTimes(1);
  });
});
