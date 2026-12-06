import { describe, expect, it } from "vitest";
import { dateTimeFormatter } from "./time";

describe("New York presentation", () => {
  it("uses winter and summer offsets rather than browser local time", () => {
    const fmt = dateTimeFormatter({ hour: "numeric", minute: "2-digit" });
    expect(fmt.resolvedOptions().timeZone).toBe("America/New_York");
    expect(fmt.format(new Date("2026-01-15T05:30:00Z"))).toBe("12:30 AM");
    expect(fmt.format(new Date("2026-07-15T04:30:00Z"))).toBe("12:30 AM");
  });
  it("preserves explicit timezone overrides", () => {
    const fmt = dateTimeFormatter({
      timeZone: "UTC",
      hour: "numeric",
      minute: "2-digit",
    });
    expect(fmt.format(new Date("2026-01-15T05:30:00Z"))).toBe("5:30 AM");
  });
});
