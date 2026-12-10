import { describe, it, expect } from "vitest";
import type { ConversationMessage, ConversationSummary } from "../api";
import {
  briefingText,
  dayLabel,
  formatClock,
  formatTook,
  groupByDay,
  groupConversations,
  historyFiles,
  messageMeta,
  noteHref,
  projectDoc,
  projectLabel,
  utcOffsetMinutes,
} from "./projects";

const conv = (id: string, updated: string, project?: string): ConversationSummary => ({
  id,
  title: id,
  created: updated,
  updated,
  status: "active",
  ...(project ? { project } : {}),
});

// Dates are built in local time so the tests do not depend on the time zone.
const local = (y: number, mo: number, d: number, h = 0, mi = 0) => new Date(y, mo - 1, d, h, mi).toISOString();
const NOW = new Date(2026, 11, 10, 22, 0);

describe("utcOffsetMinutes", () => {
  it("is minutes east of UTC, and never -0", () => {
    expect(utcOffsetMinutes({ getTimezoneOffset: () => -540 } as Date)).toBe(540);
    expect(utcOffsetMinutes({ getTimezoneOffset: () => 300 } as Date)).toBe(-300);
    expect(Object.is(utcOffsetMinutes({ getTimezoneOffset: () => 0 } as Date), 0)).toBe(true);
  });
});

describe("projectLabel", () => {
  it("is the last path segment", () => {
    expect(projectLabel("AI-Workspace/PROJECTS/노후 투자")).toBe("노후 투자");
    expect(projectLabel("single")).toBe("single");
  });
});

describe("groupConversations", () => {
  const projects = [
    { path: "P/a", name: "Alpha" },
    { path: "P/b", name: "Beta" },
  ];
  it("groups by project, newest group first, unassigned last", () => {
    const groups = groupConversations(
      [
        conv("loose-new", "2026-12-10T12:00:00Z"),
        conv("a-old", "2026-12-01T00:00:00Z", "P/a"),
        conv("b-new", "2026-12-09T00:00:00Z", "P/b"),
        conv("a-new", "2026-12-05T00:00:00Z", "P/a"),
      ],
      projects,
    );
    expect(groups.map((g) => g.key)).toEqual(["P/b", "P/a", ""]);
    expect(groups.map((g) => g.label)).toEqual(["Beta", "Alpha", ""]);
    expect(groups[1].items.map((c) => c.id)).toEqual(["a-new", "a-old"]);
    expect(groups.every((g) => !g.missing)).toBe(true);
  });
  it("keeps a link to a deleted project visible and marks it missing", () => {
    const [g] = groupConversations([conv("x", "2026-12-01T00:00:00Z", "Gone/Old name")], projects);
    expect(g).toMatchObject({ key: "Gone/Old name", label: "Old name", missing: true });
  });
  it("has no groups when there are no conversations", () => {
    expect(groupConversations([], projects)).toEqual([]);
  });
  it("copes with unreadable dates", () => {
    const groups = groupConversations([conv("a", "nonsense", "P/a"), conv("b", "2026-12-01T00:00:00Z", "P/a")], projects);
    expect(groups[0].items.map((c) => c.id)).toEqual(["b", "a"]);
  });
});

describe("formatClock", () => {
  it("shows the time today, the date this year, the year otherwise", () => {
    expect(formatClock(local(2026, 12, 10, 9, 5), NOW)).toBe("09:05");
    expect(formatClock(local(2026, 12, 9, 21, 30), NOW)).toBe("12/09 21:30");
    expect(formatClock(local(2025, 3, 2, 0, 7), NOW)).toBe("2025-03-02 00:07");
  });
  it("is empty for a bad date", () => {
    expect(formatClock("", NOW)).toBe("");
    expect(formatClock("nope", NOW)).toBe("");
  });
});

describe("formatTook", () => {
  it("matches the server's wording", () => {
    const cases: [number, string][] = [
      [400, "0.4s"],
      [8200, "8.2s"],
      [9999, "10.0s"],
      [10_000, "10s"],
      [34_900, "34s"],
      [60_000, "1m 00s"],
      [65_000, "1m 05s"],
      [725_000, "12m 05s"],
    ];
    for (const [ms, want] of cases) expect(formatTook(ms)).toBe(want);
  });
  it("is empty when nothing was recorded", () => {
    for (const v of [undefined, 0, -5, NaN, Infinity]) expect(formatTook(v as number)).toBe("");
  });
});

describe("messageMeta", () => {
  const at = local(2026, 12, 10, 21, 30);
  const msg = (m: Partial<ConversationMessage>): ConversationMessage => ({ role: "assistant", content: "x", at, ...m });
  it("lists who, model, time and duration of an answer", () => {
    expect(messageMeta(msg({ model: "nim-fast", tookMs: 8200 }), NOW)).toBe("Assistant · nim-fast · 21:30 · 8.2s");
  });
  it("leaves out what is unknown", () => {
    expect(messageMeta(msg({}), NOW)).toBe("Assistant · 21:30");
    expect(messageMeta(msg({ model: "m" }), NOW)).toBe("Assistant · m · 21:30");
    expect(messageMeta(msg({ at: "bad" }), NOW)).toBe("Assistant");
  });
  it("shows only the time for the person's own messages", () => {
    expect(messageMeta(msg({ role: "user", model: "m", tookMs: 5000 }), NOW)).toBe("You · 21:30");
  });
});

describe("dayLabel and groupByDay", () => {
  it("names today, yesterday and other days", () => {
    expect(dayLabel(local(2026, 12, 10, 0, 1), NOW)).toBe("Today");
    expect(dayLabel(local(2026, 12, 9, 23, 59), NOW)).toBe("Yesterday");
    expect(dayLabel(local(2026, 12, 8, 12), NOW)).toBe("2026-12-08");
    expect(dayLabel("bad", NOW)).toBe("");
  });
  it("groups consecutive items by day", () => {
    const items = [
      { updated: local(2026, 12, 10, 12), n: 1 },
      { updated: local(2026, 12, 10, 8), n: 2 },
      { updated: local(2026, 12, 9, 8), n: 3 },
      { updated: local(2026, 12, 1, 8), n: 4 },
    ];
    const g = groupByDay(items, NOW);
    expect(g.map((x) => [x.label, x.items.map((i) => i.n)])).toEqual([
      ["Today", [1, 2]],
      ["Yesterday", [3]],
      ["2026-12-01", [4]],
    ]);
  });
});

describe("noteHref", () => {
  it("encodes each segment but keeps the slashes", () => {
    expect(noteHref("AI-Workspace/PROJECTS/노후 투자/PROJECT.md")).toBe(
      "/note/AI-Workspace/PROJECTS/%EB%85%B8%ED%9B%84%20%ED%88%AC%EC%9E%90/PROJECT.md",
    );
    expect(noteHref("a#b/c?d.md")).toBe("/note/a%23b/c%3Fd.md");
  });
});

describe("project files", () => {
  const p = {
    path: "P/x",
    files: [
      { path: "P/x/PROJECT.md", title: "x" },
      { path: "P/x/HANDOFF.md", title: "h" },
      { path: "P/x/work-history/2026-12-10-002.md", title: "2" },
      { path: "P/x/work-history/2026-12-10-001.md", title: "1" },
      { path: "P/x/notes/work-history/other.md", title: "o" },
    ],
  };
  it("finds the standard documents by exact path", () => {
    expect(projectDoc(p, "HANDOFF.md")?.title).toBe("h");
    expect(projectDoc(p, "CURRENT-STATE.md")).toBeUndefined();
  });
  it("lists only the project's own work-history, in the order given", () => {
    expect(historyFiles(p).map((f) => f.title)).toEqual(["2", "1"]);
  });
});

describe("briefingText", () => {
  const project = { name: "노후 투자", path: "AI-Workspace/PROJECTS/노후 투자" };
  it("names the documents in reading order and includes the handoff and state", () => {
    const t = briefingText(project, { handoff: "HANDOFF-BODY", state: "STATE-BODY" });
    expect(t).toContain("# 프로젝트 브리핑: 노후 투자");
    const order = ["PROJECT.md", "CURRENT-STATE.md", "HANDOFF.md", "work-history/"].map((n) => t.indexOf("`AI-Workspace/PROJECTS/노후 투자/" + n));
    expect(order.every((i) => i > 0)).toBe(true);
    expect([...order].sort((a, b) => a - b)).toEqual(order);
    expect(t.indexOf("HANDOFF-BODY")).toBeLessThan(t.indexOf("STATE-BODY"));
    expect(t.endsWith("\n")).toBe(true);
  });
  it("leaves out sections that have no text", () => {
    const t = briefingText(project, { handoff: "  ", state: undefined });
    expect(t).not.toContain("## 인수인계");
    expect(t).not.toContain("## 현재 상태");
  });
  it("shortens a very long document and says so", () => {
    const t = briefingText(project, { state: "가".repeat(7000) });
    expect(t).toContain("길어서 여기까지만");
    expect(t.length).toBeLessThan(6600 + 800);
  });
});
