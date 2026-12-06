import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import App from "./App";
import type { ActivitySnapshot } from "./types";
import { usageSnapshotFixture } from "./test/usageFixture";
import ledgerCoordinators from "./testdata/ledger-coordinators.json";
import ledgerStatus from "./testdata/ledger-status.json";

const snapshotFixture: ActivitySnapshot = {
  version: 1,
  generatedAt: "2026-10-09T05:01:00Z",
  mode: "live",
  workspaces: [
    {
      id: "workspace-one",
      path: "/work/bright-fox",
      name: "bright-fox",
      sources: [
        {
          id: "producer-a",
          harness: "pi",
          sessionId: "session-01",
          observedAt: "2026-10-09T05:00:55Z",
          sequence: 4,
          freshness: "fresh",
          capabilities: {
            children: "partial",
            tasks: "complete",
            attention: "partial",
            heartbeat: true,
          },
          omitted: 2,
          items: [
            {
              id: "main",
              parentId: null,
              kind: "session",
              name: "Main session",
              state: "idle",
              attention: "none",
              updatedAt: "2026-10-09T05:00:54Z",
            },
            {
              id: "worker",
              parentId: "main",
              kind: "agent",
              name: "Feature worker",
              state: "running",
              attention: "none",
              model: "sonnet",
              updatedAt: "2026-10-09T05:00:50Z",
            },
            {
              id: "approval",
              parentId: "worker",
              kind: "task",
              name: "Waiting for review",
              state: "paused",
              attention: "user",
              tool: "review",
              updatedAt: "2026-10-09T05:00:49Z",
            },
            {
              id: "failed",
              parentId: "main",
              kind: "task",
              name: "Old failed job",
              state: "failed",
              attention: "error",
              updatedAt: "2026-10-09T04:59:00Z",
            },
          ],
        },
      ],
    },
    {
      id: "workspace-two",
      path: "/work/quiet-space",
      name: "quiet-space",
      sources: [],
    },
  ],
  diagnostics: [],
};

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

function jsonResponse(value: unknown) {
  return { ok: true, status: 200, json: async () => value } as Response;
}

function latestSource() {
  const source = FakeEventSource.instances.at(-1);
  if (!source) throw new Error("No EventSource was created");
  return source;
}

beforeEach(() => {
  FakeEventSource.instances = [];
  vi.stubGlobal("EventSource", FakeEventSource);
  vi.stubGlobal(
    "fetch",
    vi.fn(async () => jsonResponse(snapshotFixture)),
  );
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

describe("agent activity dashboard", () => {
  it("shows the source hierarchy, independent observation freshness, bounded coverage, and read-only requests", async () => {
    render(<App />);

    const sourceCard = await screen.findByRole("article");
    const sourceView = within(sourceCard);
    expect(await sourceView.findByText("Main session")).toBeInTheDocument();
    expect(sourceView.getByText("Feature worker")).toBeInTheDocument();
    expect(sourceView.getByText("Waiting for review")).toBeInTheDocument();
    expect(sourceView.getByText("fresh")).toBeInTheDocument();
    expect(sourceView.getAllByText("Partial")).toHaveLength(2);
    expect(
      screen.getByText("2 activity rows were omitted from this snapshot."),
    ).toBeInTheDocument();
    expect(sourceView.getByText("idle")).toBeInTheDocument();
    expect(sourceView.getByText("running")).toBeInTheDocument();
    expect(sourceView.getByText("Needs your attention")).toBeInTheDocument();

    const source = latestSource();
    expect(source.url).toBe("/api/events");
    const requests = vi.mocked(fetch).mock.calls;
    expect(requests.length).toBeGreaterThan(0);
    expect(
      requests.every(
        ([input, init]) =>
          input === "/api/snapshot" && (init?.method ?? "GET") === "GET",
      ),
    ).toBe(true);
    expect(source.closed).toBe(false);
  });

  it("filters by attention and search while preserving visible ancestors; terminal history is opt-in", async () => {
    render(<App />);
    const sourceCard = await screen.findByRole("article");
    const sourceView = within(sourceCard);
    await sourceView.findByText("Feature worker");
    expect(sourceView.queryByText("Old failed job")).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: /Errors/ }));
    fireEvent.click(screen.getByRole("button", { name: "Show history" }));
    expect(sourceView.getByText("Main session")).toBeInTheDocument();
    expect(sourceView.getByText("Old failed job")).toBeInTheDocument();
    expect(sourceView.queryByText("Feature worker")).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: /All activity/ }));
    fireEvent.change(screen.getByRole("textbox", { name: "Search activity" }), {
      target: { value: "review" },
    });
    expect(sourceView.getByText("Main session")).toBeInTheDocument();
    expect(sourceView.getByText("Feature worker")).toBeInTheDocument();
    expect(sourceView.getByText("Waiting for review")).toBeInTheDocument();
    expect(sourceView.queryByText("Old failed job")).not.toBeInTheDocument();
  });

  it("navigates between Activity and Usage while keeping the activity event stream alive", async () => {
    vi.mocked(fetch).mockImplementation(async (input) =>
      jsonResponse(
        input === "/api/usage" ? usageSnapshotFixture : snapshotFixture,
      ),
    );
    render(<App />);
    expect(
      await screen.findByRole("heading", { name: "Activity map" }),
    ).toBeInTheDocument();

    const eventSource = latestSource();
    fireEvent.click(screen.getByRole("button", { name: "Usage" }));
    expect(
      await screen.findByRole("heading", { name: /Usage overview/ }),
    ).toBeInTheDocument();
    expect(
      vi.mocked(fetch).mock.calls.some(([input]) => input === "/api/usage"),
    ).toBe(true);
    expect(eventSource.closed).toBe(false);

    fireEvent.click(screen.getByRole("button", { name: "Activity" }));
    expect(
      await screen.findByRole("heading", { name: "Activity map" }),
    ).toBeInTheDocument();
    expect(
      screen.queryByRole("heading", { name: /Usage overview/ }),
    ).not.toBeInTheDocument();
    expect(eventSource.closed).toBe(false);
  });

  it("opens the Coordinators tab, which stays idle until selected and sends only GETs", async () => {
    vi.mocked(fetch).mockImplementation(async (input) => {
      const url = String(input);
      if (url === "/api/ledger/status") return jsonResponse(ledgerStatus);
      if (url.startsWith("/api/ledger/coordinators"))
        return jsonResponse(ledgerCoordinators);
      return jsonResponse(snapshotFixture);
    });
    render(<App />);
    await screen.findByRole("heading", { name: "Activity map" });
    expect(
      vi
        .mocked(fetch)
        .mock.calls.some(([input]) => String(input).includes("/api/ledger")),
    ).toBe(false);

    fireEvent.click(screen.getByRole("button", { name: "Coordinators" }));
    expect(
      await screen.findByRole("heading", { name: "Coordinator sessions" }),
    ).toBeInTheDocument();
    expect(
      await screen.findByRole("article", {
        name: /Coordinator session 0f3c9a52/,
      }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "Coordinators" }),
    ).toHaveAttribute("aria-current", "page");
    expect(
      screen.getByRole("region", { name: "Coverage" }),
    ).toBeInTheDocument();
    const ledgerCalls = vi
      .mocked(fetch)
      .mock.calls.filter(([input]) => String(input).includes("/api/ledger"));
    expect(ledgerCalls.length).toBeGreaterThan(1);
    expect(
      ledgerCalls.every(([, init]) => (init?.method ?? "GET") === "GET"),
    ).toBe(true);

    fireEvent.click(screen.getByRole("button", { name: "Activity" }));
    expect(
      await screen.findByRole("heading", { name: "Activity map" }),
    ).toBeInTheDocument();
  });

  it("uses a fresh snapshot on SSE reconnect and closes the stream on unmount", async () => {
    const { unmount } = render(<App />);
    const sourceCard = await screen.findByRole("article");
    const sourceView = within(sourceCard);
    await sourceView.findByText("Feature worker");
    const source = latestSource();
    const previousCalls = vi.mocked(fetch).mock.calls.length;

    act(() => source.emit("error"));
    expect(
      screen.getByText(/Live updates are disconnected/),
    ).toBeInTheDocument();
    act(() => source.emit("open"));
    await waitFor(() =>
      expect(vi.mocked(fetch).mock.calls.length).toBeGreaterThan(previousCalls),
    );
    expect(screen.getByText("Connected")).toBeInTheDocument();

    const update = structuredClone(snapshotFixture);
    update.generatedAt = "2026-10-09T05:02:00Z";
    update.workspaces[0]!.sources[0]!.items[1]!.name = "Reconnected worker";
    act(() => source.emit("snapshot", JSON.stringify(update)));
    expect(
      await sourceView.findByText("Reconnected worker"),
    ).toBeInTheDocument();
    expect(sourceView.queryByText("Feature worker")).not.toBeInTheDocument();

    unmount();
    expect(source.closed).toBe(true);
  });

  it("makes empty registered workspaces explicit instead of presenting them as active or unavailable data", async () => {
    const empty = structuredClone(snapshotFixture);
    empty.workspaces = [
      { id: "quiet", path: "/work/quiet", name: "quiet", sources: [] },
    ];
    vi.mocked(fetch).mockResolvedValue(jsonResponse(empty));
    render(<App />);

    expect(
      await screen.findByText("No source observations yet"),
    ).toBeInTheDocument();
    expect(
      screen.getByText(/not evidence that no agents are active/i),
    ).toBeInTheDocument();
    expect(
      within(
        screen
          .getByText("Active observations")
          .closest(".summary-card") as HTMLElement,
      ).getByText("0"),
    ).toBeInTheDocument();
  });

  it("shows an unavailable state when the service cannot be reached and never reports zero work", async () => {
    vi.mocked(fetch).mockRejectedValue(new Error("offline"));
    render(<App />);
    await waitFor(() => latestSource().emit("error"));

    expect(
      await screen.findByText("Activity service unavailable"),
    ).toBeInTheDocument();
    expect(
      screen.getByText(/unavailable is not the same as idle/i),
    ).toBeInTheDocument();
    expect(
      screen.getByText(/Cannot reach the activity service/),
    ).toBeInTheDocument();
  });

  it("labels synthetic snapshots as demo and exposes service diagnostics", async () => {
    const demo = structuredClone(snapshotFixture);
    demo.mode = "demo";
    demo.diagnostics = [
      { code: "demo-notice", message: "Example-only observation data" },
    ];
    vi.mocked(fetch).mockResolvedValue(jsonResponse(demo));
    render(<App />);

    expect(await screen.findByText("Demo mode.")).toBeInTheDocument();
    expect(screen.getByText("Synthetic demo")).toBeInTheDocument();
    fireEvent.click(screen.getByText(/1 service diagnostic/));
    expect(
      screen.getByText("Example-only observation data"),
    ).toBeInTheDocument();
    expect(
      within(screen.getByRole("navigation", { name: "Workspaces" })).getByText(
        "bright-fox",
      ),
    ).toBeInTheDocument();
  });
});
