import { describe, it, expect } from "vitest";
import {
  AI_TIMEOUT_SECONDS,
  elapsedSeconds,
  formatElapsed,
  isAbort,
  pendingHint,
} from "./pending";

describe("formatElapsed", () => {
  it("formats seconds, minutes and pads the seconds", () => {
    expect(formatElapsed(0)).toBe("0s");
    expect(formatElapsed(7)).toBe("7s");
    expect(formatElapsed(59)).toBe("59s");
    expect(formatElapsed(60)).toBe("1m 00s");
    expect(formatElapsed(65)).toBe("1m 05s");
    expect(formatElapsed(125)).toBe("2m 05s");
  });
  it("is safe for odd input", () => {
    expect(formatElapsed(-3)).toBe("0s");
    expect(formatElapsed(NaN)).toBe("0s");
    expect(formatElapsed(7.9)).toBe("7s");
  });
});

describe("elapsedSeconds", () => {
  it("floors to whole seconds and never goes negative", () => {
    expect(elapsedSeconds(1000, 1999)).toBe(0);
    expect(elapsedSeconds(1000, 4000)).toBe(3);
    expect(elapsedSeconds(5000, 1000)).toBe(0);
  });
});

describe("pendingHint", () => {
  it("is silent for short waits", () => {
    expect(pendingHint(0)).toBe("");
    expect(pendingHint(29)).toBe("");
  });
  it("explains a long wait from 30 seconds", () => {
    expect(pendingHint(30)).toMatch(/Still waiting/);
    expect(pendingHint(AI_TIMEOUT_SECONDS - 16)).toMatch(/Still waiting/);
  });
  it("warns near the server time limit", () => {
    expect(pendingHint(AI_TIMEOUT_SECONDS - 15)).toMatch(/time limit/);
    expect(pendingHint(AI_TIMEOUT_SECONDS + 30)).toMatch(/time limit/);
  });
});

describe("isAbort", () => {
  it("recognises fetch cancellation only", () => {
    expect(isAbort(new DOMException("x", "AbortError"))).toBe(true);
    expect(isAbort({ name: "AbortError" })).toBe(true);
    expect(isAbort(new Error("boom"))).toBe(false);
    expect(isAbort(null)).toBe(false);
    expect(isAbort("AbortError")).toBe(false);
  });
});
