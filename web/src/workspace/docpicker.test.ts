import { describe, it, expect } from "vitest";
import type { TreeNode } from "../api";
import {
  docLabel,
  filterDocs,
  findMention,
  flattenNotes,
  removeMention,
  MAX_REFS,
  type DocOption,
} from "./docpicker";

const note = (path: string, title?: string): TreeNode => ({
  name: path.split("/").pop()!,
  path,
  type: "note",
  title,
});
const folder = (path: string, children: TreeNode[]): TreeNode => ({
  name: path.split("/").pop()!,
  path,
  type: "folder",
  children,
});

describe("flattenNotes", () => {
  it("lists notes of nested folders in tree order and skips folders", () => {
    const tree = [
      folder("docs", [
        note("docs/a.md", "문서 A"),
        folder("docs/sub", [note("docs/sub/b.md")]),
      ]),
      note("root.md", "  Root  "),
      folder("empty", []),
    ];
    expect(flattenNotes(tree)).toEqual([
      { path: "docs/a.md", title: "문서 A" },
      { path: "docs/sub/b.md", title: "b.md" },
      { path: "root.md", title: "Root" },
    ]);
    expect(flattenNotes([])).toEqual([]);
  });
});

describe("filterDocs", () => {
  const all: DocOption[] = [
    { path: "notes/배포 가이드.md", title: "배포 가이드" },
    { path: "arch/설계.md", title: "시스템 설계" },
    { path: "deploy/runbook.md", title: "Runbook" },
    { path: "misc/x.md", title: "Deploy notes" },
    { path: "misc/y.md", title: "배포" },
  ];

  it("ranks title prefix, then title contains, then path contains", () => {
    expect(filterDocs(all, "배포").map((d) => d.path)).toEqual([
      "notes/배포 가이드.md",
      "misc/y.md",
    ]);
    expect(filterDocs(all, "deploy").map((d) => d.path)).toEqual([
      "misc/x.md",
      "deploy/runbook.md",
    ]);
    expect(filterDocs(all, "설계").map((d) => d.path)).toEqual(["arch/설계.md"]);
  });

  it("ignores case and surrounding spaces, and finds nothing for a miss", () => {
    expect(filterDocs(all, "  RUNBOOK ").map((d) => d.path)).toEqual([
      "deploy/runbook.md",
    ]);
    expect(filterDocs(all, "zzz")).toEqual([]);
  });

  it("an unlimited search returns every match", () => {
    const many: DocOption[] = Array.from({ length: 120 }, (_, i) => ({
      path: `n${i}.md`,
      title: `Note ${i}`,
    }));
    expect(filterDocs(many, "", [], Infinity).length).toBe(120);
    expect(filterDocs(many, "note 11", [], Infinity).length).toBe(11); // "Note 11", "Note 110".."Note 119"
    expect(filterDocs(many, "").length).toBe(8); // the default is still a short list
  });

  it("leaves out chosen documents and honours the limit", () => {
    expect(filterDocs(all, "", ["notes/배포 가이드.md"], 2).map((d) => d.path)).toEqual([
      "arch/설계.md",
      "deploy/runbook.md",
    ]);
    expect(filterDocs(all, "").length).toBe(5);
  });
});

describe("findMention", () => {
  it("finds an @word that ends at the caret", () => {
    expect(findMention("@", 1)).toEqual({ start: 0, end: 1, query: "" });
    expect(findMention("설계 @배포", 6)).toEqual({ start: 3, end: 6, query: "배포" });
    expect(findMention("a\n@x", 4)).toEqual({ start: 2, end: 4, query: "x" });
  });

  it("only looks before the caret", () => {
    expect(findMention("@abc def", 2)).toEqual({ start: 0, end: 2, query: "a" });
  });

  it("ignores emails, finished words and out-of-range carets", () => {
    expect(findMention("mail me a@b.com", 15)).toBeNull();
    expect(findMention("@abc def", 8)).toBeNull();
    expect(findMention("no mention", 5)).toBeNull();
    expect(findMention("@x", 5)).toBeNull();
    expect(findMention("@x", -1)).toBeNull();
    expect(findMention("@@", 2)).toBeNull();
  });
});

describe("removeMention", () => {
  it("cuts the token and reports the caret", () => {
    const text = "요약해 @배포 줘";
    const m = findMention(text, 7)!;
    expect(m).toEqual({ start: 4, end: 7, query: "배포" });
    expect(removeMention(text, m)).toEqual({ text: "요약해 줘", caret: 3 });
  });
  it("keeps the rest of the text intact", () => {
    expect(removeMention("@x", { start: 0, end: 2, query: "x" })).toEqual({
      text: "",
      caret: 0,
    });
    expect(removeMention("a @x", { start: 2, end: 4, query: "x" })).toEqual({
      text: "a ",
      caret: 2,
    });
  });
});

describe("docLabel", () => {
  it("prefers the title, falls back to the file name without extension", () => {
    expect(docLabel("a/b/설계.md", "시스템 설계")).toBe("시스템 설계");
    expect(docLabel("a/b/설계.md", "  ")).toBe("설계");
    expect(docLabel("a/Readme.MARKDOWN")).toBe("Readme");
    expect(docLabel("plain")).toBe("plain");
  });
});

describe("MAX_REFS", () => {
  it("matches the server limit", () => {
    expect(MAX_REFS).toBe(5);
  });
});
