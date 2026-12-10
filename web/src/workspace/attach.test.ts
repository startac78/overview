import { describe, it, expect } from "vitest";
import {
  AttachError,
  MAX_FILES,
  MAX_FILE_BYTES,
  addFiles,
  filesOf,
  formatBytes,
  imageName,
  readAttachment,
  releaseAttachment,
  sniffImageType,
  toBase64,
  toOutgoing,
  IMAGE_TARGET_BYTES,
  MAX_IMAGE_BYTES,
  type ImageShrinker,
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

const PNG = [0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a];
const JPG = [0xff, 0xd8, 0xff, 0xe0];
const GIF = [0x47, 0x49, 0x46, 0x38, 0x39, 0x61];
const WEBP = [0x52, 0x49, 0x46, 0x46, 0, 0, 0, 0, 0x57, 0x45, 0x42, 0x50];
const pad = (head: number[], n: number) => [...head, ...new Array(Math.max(0, n - head.length)).fill(7)];
const NOON = new Date(2026, 11, 10, 9, 5, 7);
// A shrinker that must not be called.
const noShrink: ImageShrinker = async () => {
  throw new Error("shrink should not run");
};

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

  it("refuses other binary formats by extension", async () => {
    expect(await failure(readAttachment(text("x.PDF", "%PDF")))).toContain("only text files and pictures");
    expect(await failure(readAttachment(text("x.docx", "PK")))).toContain("only text files and pictures");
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

describe("sniffImageType", () => {
  it("knows the four formats by their first bytes", () => {
    expect(sniffImageType(new Uint8Array(PNG))).toBe("image/png");
    expect(sniffImageType(new Uint8Array(JPG))).toBe("image/jpeg");
    expect(sniffImageType(new Uint8Array(GIF))).toBe("image/gif");
    expect(sniffImageType(new Uint8Array([0x47, 0x49, 0x46, 0x38, 0x37, 0x61]))).toBe("image/gif");
    expect(sniffImageType(new Uint8Array(WEBP))).toBe("image/webp");
  });
  it("is empty for anything else, including short input", () => {
    expect(sniffImageType(new Uint8Array([]))).toBe("");
    expect(sniffImageType(new Uint8Array(PNG.slice(0, 7)))).toBe("");
    expect(sniffImageType(new TextEncoder().encode("<svg xmlns='x'></svg>"))).toBe("");
    expect(sniffImageType(new Uint8Array([0x52, 0x49, 0x46, 0x46, 0, 0, 0, 0, 0x57, 0x41, 0x56, 0x45]))).toBe("");
  });
});

describe("toBase64", () => {
  it("encodes large input without running out of stack", () => {
    const big = new Uint8Array(300_000).fill(65);
    expect(toBase64(big)).toBe(btoa("A".repeat(300_000)));
    expect(toBase64(new Uint8Array([1, 2, 3, 4]))).toBe("AQIDBA==");
  });
});

describe("imageName", () => {
  it("names a pasted picture with the time", () => {
    expect(imageName("image.png", "image/png", NOON)).toBe("pasted-image-090507.png");
    expect(imageName("", "image/jpeg", NOON)).toBe("pasted-image-090507.jpg");
    expect(imageName("IMAGE.PNG", "image/png", NOON)).toBe("pasted-image-090507.png");
  });
  it("keeps a real name, fixing the extension when the format changed", () => {
    expect(imageName("화면.png", "image/png", NOON)).toBe("화면.png");
    expect(imageName("photo.jpeg", "image/jpeg", NOON)).toBe("photo.jpeg");
    expect(imageName("scan.png", "image/jpeg", NOON)).toBe("scan.jpg");
    expect(imageName("noext", "image/webp", NOON)).toBe("noext.webp");
  });
});

describe("readAttachment with pictures", () => {
  it("accepts a small picture as it is, by its bytes", async () => {
    const a = await readAttachment(bytes("화면.png", pad(PNG, 100), "image/png"), noShrink, NOON);
    expect(a.name).toBe("화면.png");
    expect(a.content).toBe("");
    expect(a.size).toBe(100);
    expect(a.image?.mime).toBe("image/png");
    expect(Array.from(atob(a.image!.data).slice(0, 8), (c) => c.charCodeAt(0))).toEqual(PNG);
  });

  it("trusts the bytes over a wrong name or type", async () => {
    const a = await readAttachment(bytes("x.png", pad(JPG, 50), "image/png"), noShrink, NOON);
    expect(a.image?.mime).toBe("image/jpeg");
    expect(a.name).toBe("x.jpg");
  });

  it("names a pasted clipboard picture with the time", async () => {
    const a = await readAttachment(bytes("image.png", pad(PNG, 20), "image/png"), noShrink, NOON);
    expect(a.name).toBe("pasted-image-090507.png");
  });

  it("refuses a picture whose bytes are not a picture", async () => {
    expect(await failure(readAttachment(bytes("p.png", [1, 2, 3], "image/png"), noShrink))).toContain("not a valid picture");
  });

  it("refuses formats the models cannot read, saying which are allowed", async () => {
    for (const [name, type] of [["a.svg", "image/svg+xml"], ["a.heic", "image/heic"], ["a.bmp", ""], ["a.tiff", "image/tiff"]]) {
      expect(await failure(readAttachment(bytes(name, [1, 2, 3], type), noShrink))).toContain("PNG, JPEG, GIF or WebP");
    }
  });

  it("shrinks a large picture and sends the shrunk bytes under the right name", async () => {
    let called = 0;
    const shrink: ImageShrinker = async (b, mime) => {
      called++;
      expect(b.byteLength).toBe(IMAGE_TARGET_BYTES + 1);
      expect(mime).toBe("image/png");
      return { bytes: new Uint8Array(pad(JPG, 500)), mime: "image/jpeg" };
    };
    const a = await readAttachment(bytes("big.png", pad(PNG, IMAGE_TARGET_BYTES + 1), "image/png"), shrink, NOON);
    expect(called).toBe(1);
    expect(a.name).toBe("big.jpg");
    expect(a.size).toBe(500);
    expect(a.image?.mime).toBe("image/jpeg");
  });

  it("does not shrink a picture at exactly the target size", async () => {
    const a = await readAttachment(bytes("ok.png", pad(PNG, IMAGE_TARGET_BYTES), "image/png"), noShrink, NOON);
    expect(a.size).toBe(IMAGE_TARGET_BYTES);
  });

  it("refuses a large GIF instead of breaking its animation", async () => {
    const msg = await failure(readAttachment(bytes("a.gif", pad(GIF, IMAGE_TARGET_BYTES + 1), "image/gif"), noShrink));
    expect(msg).toContain("GIF cannot be shrunk");
  });

  it("explains when shrinking fails or does not help", async () => {
    const big = bytes("big.png", pad(PNG, IMAGE_TARGET_BYTES + 1), "image/png");
    const boom: ImageShrinker = async () => {
      throw new Error("no canvas");
    };
    expect(await failure(readAttachment(big, boom))).toContain("could not be shrunk");
    const stillBig: ImageShrinker = async () => ({ bytes: new Uint8Array(MAX_IMAGE_BYTES + 1), mime: "image/jpeg" });
    expect(await failure(readAttachment(big, stillBig))).toContain("still");
  });
});

describe("toOutgoing and releaseAttachment", () => {
  it("sends text as content and a picture as data only", async () => {
    const t = await readAttachment(text("a.md", "A"));
    expect(toOutgoing(t)).toEqual({ name: "a.md", content: "A" });
    const p = await readAttachment(bytes("p.png", pad(PNG, 20), "image/png"), noShrink, NOON);
    expect(toOutgoing(p)).toEqual({ name: "p.png", data: p.image!.data });
  });
  it("revokes the preview URL only when there is one", () => {
    const revoked: string[] = [];
    const orig = URL.revokeObjectURL;
    URL.revokeObjectURL = (u: string) => void revoked.push(u);
    try {
      releaseAttachment({ name: "a", content: "x", size: 1 });
      releaseAttachment({ name: "p", content: "", size: 1, image: { data: "", url: "", mime: "image/png" } });
      releaseAttachment({ name: "p", content: "", size: 1, image: { data: "", url: "blob:x", mime: "image/png" } });
    } finally {
      URL.revokeObjectURL = orig;
    }
    expect(revoked).toEqual(["blob:x"]);
  });
});

describe("addFiles with pictures", () => {
  it("counts pictures toward the per-message limit", async () => {
    const pics = [1, 2, 3, 4].map((i) => bytes(`${i}.png`, pad(PNG, 30), "image/png"));
    const r = await addFiles([], pics, noShrink, NOON);
    expect(r.files.length).toBe(MAX_FILES);
    expect(r.errors).toEqual([`4.png: at most ${MAX_FILES} files per message.`]);
  });
});

describe("filesOf from pasted items", () => {
  it("falls back to the items when files is empty, skipping non-files", () => {
    const f = bytes("image.png", pad(PNG, 20), "image/png");
    const items = [
      { kind: "string", getAsFile: () => null },
      { kind: "file", getAsFile: () => f },
      { kind: "file", getAsFile: () => null },
    ];
    expect(filesOf({ files: [], items })).toEqual([f]);
  });
  it("prefers files, so one picture is not counted twice", () => {
    const f = bytes("a.png", PNG, "image/png");
    expect(filesOf({ files: [f], items: [{ kind: "file", getAsFile: () => f }] })).toEqual([f]);
  });
});
