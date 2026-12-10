import { describe, it, expect } from "vitest";
import { stripFrontmatter, styleIsSafe } from "./previewutil";

describe("styleIsSafe", () => {
  it("keeps the layout styles KaTeX needs", () => {
    expect(styleIsSafe("height:0.6444em;vertical-align:-0.0833em;margin-right:0.05em")).toBe(true);
    expect(styleIsSafe("")).toBe(true);
  });
  it("refuses anything that loads or runs", () => {
    for (const s of [
      "background:url(https://evil.example/x)",
      "background: URL (x)",
      "@import 'x'",
      "width:expression(alert(1))",
      "behavior:url(x.htc)",
      "-moz-binding:url(x)",
      "x:javascript:alert(1)",
    ]) {
      expect(styleIsSafe(s), s).toBe(false);
    }
  });
});

describe("stripFrontmatter", () => {
  it("removes the YAML header only at the very top", () => {
    expect(stripFrontmatter("---\nid: 1\ntitle: x\n---\n# Hi\n")).toBe("# Hi\n");
    expect(stripFrontmatter("---\r\nid: 1\r\n---\r\nbody")).toBe("body");
    expect(stripFrontmatter("# Hi\n---\nnot: front\n---\n")).toBe("# Hi\n---\nnot: front\n---\n");
    expect(stripFrontmatter("---\nid: 1\n---")).toBe("");
  });
  it("leaves an unclosed header alone", () => {
    expect(stripFrontmatter("---\nid: 1\nno end")).toBe("---\nid: 1\nno end");
  });
});
