import { describe, it, expect } from "vitest";
import {
  AttachError,
  MAX_FILES,
  MAX_FILE_BYTES,
  addFiles,
  filesOf,
  formatBytes,
  readAttachment,
} from "./attach";

const text = (name: string, content: string, type = "text/plain") =>
  new File([content], name, { type });
const bytes = (name: string, data: number[], type = "") =>
  new File([new Uint8Array(data)], name, { type });

async function failure(p: Promise<unknown>): Promise<string> {
  try {
    await p;
  } catch (e) {
    expect(e).toBeInstanceOf(AttachError);
    return (e as Error).message;
  }
  throw new Error("expected an AttachError");
}

describe("formatBytes", () => {
  it("uses B, KB and MB", () => {
    expect(formatBytes(0)).toBe("0 B");
    expect(formatBytes(1023)).toBe("1023 B");
    expect(formatBytes(1536)).toBe("1.5 KB");
    expect(formatBytes(150 * 1024)).toBe("150 KB");
    expect(formatBytes(3 * 1024 * 1024)).toBe("3.0 MB");
  });
});

describe("readAttachment", () => {
  it("reads text, keeping Korean and the file name", async () => {
    const a = await readAttachment(text("회의록.md", "# 제목\n본문"));
    expect(a).toEqual({
      name: "회의록.md",
      content: "# 제목\n본문",
      size: new Blob(["# 제목\n본문"]).size,
    });
  });

  it("accepts a file of exactly the size limit and refuses one byte more", async () => {
    const ok = await readAttachment(text("a.txt", "a".repeat(MAX_FILE_BYTES)));
    expect(ok.size).toBe(MAX_FILE_BYTES);
    expect(
      await failure(readAttachment(text("b.txt", "a".repeat(MAX_FILE_BYTES + 1)))),
    ).toContain("b.txt is 200 KB; the limit is 200 KB");
  });

  it("refuses images and other binary formats by type or extension", async () => {
    expect(await failure(readAttachment(bytes("p.png", [1, 2], "image/png")))).toContain(
      "only text files",
    );
    expect(await failure(readAttachment(text("x.PDF", "%PDF")))).toContain(
      "only text files",
    );
    expect(await failure(readAttachment(text("x.docx", "PK")))).toContain(
      "only text files",
    );
  });

  it("refuses content that is not text", async () => {
    expect(await failure(readAttachment(bytes("a.dat", [0x61, 0, 0x62])))).toContain(
      "not a text file",
    );
    expect(await failure(readAttachment(bytes("a.txt", [0x61, 0xff, 0xfe])))).toContain(
      "not valid UTF-8",
    );
  });

  it("refuses an empty or blank file", async () => {
    expect(await failure(readAttachment(text("e.txt", "")))).toContain("empty");
    expect(await failure(readAttachment(text("e.txt", " \n\t")))).toContain("empty");
  });
});

describe("addFiles", () => {
  it("adds the good files and reports each bad one", async () => {
    const r = await addFiles(
      [],
      [text("a.md", "A"), bytes("b.bin", [0]), text("c.md", "C")],
    );
    expect(r.files.map((f) => f.name)).toEqual(["a.md", "c.md"]);
    expect(r.errors.length).toBe(1);
    expect(r.errors[0]).toContain("b.bin");
  });

  it("stops at the per-message limit", async () => {
    const chosen = [
      text("1.md", "1"),
      text("2.md", "2"),
      text("3.md", "3"),
      text("4.md", "4"),
    ];
    const r = await addFiles([], chosen);
    expect(r.files.length).toBe(MAX_FILES);
    expect(r.errors).toEqual([`4.md: at most ${MAX_FILES} files per message.`]);

    const more = await addFiles(r.files, [text("5.md", "5")]);
    expect(more.files.length).toBe(MAX_FILES);
    expect(more.errors.length).toBe(1);
  });

  it("does not change the list it was given", async () => {
    const current = [{ name: "a", content: "A", size: 1 }];
    await addFiles(current, [text("b.md", "B")]);
    expect(current.length).toBe(1);
  });
});

describe("filesOf", () => {
  it("lists dropped files and copes with nothing", () => {
    const f = text("a.md", "A");
    expect(filesOf({ files: [f] as unknown as FileList })).toEqual([f]);
    expect(filesOf(null)).toEqual([]);
    expect(filesOf({ files: undefined as unknown as FileList })).toEqual([]);
  });
});
