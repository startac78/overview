// Files attached to a message in the AI Workspace: text files, which are read
// in the browser and sent as text, and pictures, which are checked by their
// bytes, shrunk when they are large, and sent as base64. The server checks both
// again and keeps the limits of internal/conversation (files.go) as the
// authority.
import type { OutgoingFile } from "../api";

export const MAX_FILES = 3;
export const MAX_FILE_BYTES = 200 * 1024;

// The server refuses a picture above MAX_IMAGE_BYTES. Pictures larger than
// IMAGE_TARGET_BYTES are shrunk so they stay under it with room to spare.
export const MAX_IMAGE_BYTES = 1024 * 1024;
export const IMAGE_TARGET_BYTES = 900 * 1024;
export const IMAGE_ACCEPT = "image/png,image/jpeg,image/gif,image/webp";

export interface AttachedImage {
  data: string; // base64 of the bytes that will be sent
  url: string; // object URL for the preview; "" when the browser cannot make one
  mime: string;
}

export interface Attachment {
  name: string;
  content: string; // text files; empty for a picture
  size: number; // bytes, for display
  image?: AttachedImage;
}

// A picture that has been decoded to bytes: what shrinking returns.
export interface ImageBytes {
  bytes: Uint8Array;
  mime: string;
}

// Shrinks a picture. The default draws it on a canvas; tests pass their own.
export type ImageShrinker = (bytes: Uint8Array, mime: string) => Promise<ImageBytes>;

// AttachError carries a message that can be shown to the person as it is.
export class AttachError extends Error {
  constructor(message: string) {
    super(message);
    this.name = "AttachError";
  }
}

const BINARY_EXT =
  /\.(pdf|docx?|xlsx?|pptx?|zip|gz|tgz|7z|rar|tar|exe|dll|so|bin|mp3|wav|mp4|mov|avi|mkv)$/i;
const IMAGE_EXT = /\.(png|jpe?g|gif|webp)$/i;
// Picture formats the models cannot be given.
const OTHER_IMAGE_EXT = /\.(bmp|ico|svg|heic|heif|avif|tiff?)$/i;

export function formatBytes(n: number): string {
  if (n < 1024) return `${n} B`;
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(n < 10 * 1024 ? 1 : 0)} KB`;
  return `${(n / (1024 * 1024)).toFixed(1)} MB`;
}

function readBytes(file: Blob): Promise<ArrayBuffer> {
  if (typeof file.arrayBuffer === "function") return file.arrayBuffer();
  return new Promise((resolve, reject) => {
    const r = new FileReader();
    r.onload = () => resolve(r.result as ArrayBuffer);
    r.onerror = () => reject(r.error ?? new Error("could not read the file"));
    r.readAsArrayBuffer(file);
  });
}

// sniffImageType recognises a picture by its first bytes, not by its name or
// the type the browser guessed. It returns "" for anything else.
export function sniffImageType(b: Uint8Array): string {
  const at = (i: number, ...v: number[]) => v.every((x, k) => b[i + k] === x);
  if (b.length >= 8 && at(0, 0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a)) return "image/png";
  if (b.length >= 3 && at(0, 0xff, 0xd8, 0xff)) return "image/jpeg";
  if (b.length >= 6 && at(0, 0x47, 0x49, 0x46, 0x38) && (b[4] === 0x37 || b[4] === 0x39) && b[5] === 0x61) return "image/gif";
  if (b.length >= 12 && at(0, 0x52, 0x49, 0x46, 0x46) && at(8, 0x57, 0x45, 0x42, 0x50)) return "image/webp";
  return "";
}

export function toBase64(bytes: Uint8Array): string {
  let bin = "";
  for (let i = 0; i < bytes.length; i += 0x8000) {
    bin += String.fromCharCode(...bytes.subarray(i, i + 0x8000));
  }
  return btoa(bin);
}

const EXT_OF: Record<string, string> = { "image/png": "png", "image/jpeg": "jpg", "image/gif": "gif", "image/webp": "webp" };

const two = (n: number) => String(n).padStart(2, "0");

// imageName picks the name a picture is sent under. A picture pasted from the
// clipboard is called just "image.png" by browsers, so it gets a name with the
// time. A picture that was re-encoded gets the extension of its new format.
export function imageName(original: string, mime: string, now: Date = new Date()): string {
  const ext = EXT_OF[mime] ?? "png";
  const base = original.replace(/\.[^./\\]*$/, "");
  if (!original || /^image\.[a-z0-9]+$/i.test(original)) {
    return `pasted-image-${two(now.getHours())}${two(now.getMinutes())}${two(now.getSeconds())}.${ext}`;
  }
  const had = /\.([a-z0-9]+)$/i.exec(original)?.[1]?.toLowerCase();
  if (had && EXT_OF[mime] && (had === ext || (ext === "jpg" && had === "jpeg"))) return original;
  return `${base || "image"}.${ext}`;
}

// shrinkInBrowser re-encodes a picture as JPEG, lowering the quality and then
// the size until it fits. Transparency becomes white. This needs a browser
// (createImageBitmap and a canvas), so it is not part of the unit tests.
export const shrinkInBrowser: ImageShrinker = async (bytes, mime) => {
  const bitmap = await createImageBitmap(new Blob([bytes as BlobPart], { type: mime }));
  try {
    let side = Math.min(1600, Math.max(bitmap.width, bitmap.height));
    for (let round = 0; round < 8; round++) {
      const scale = Math.min(1, side / Math.max(bitmap.width, bitmap.height));
      const w = Math.max(1, Math.round(bitmap.width * scale));
      const h = Math.max(1, Math.round(bitmap.height * scale));
      const canvas = document.createElement("canvas");
      canvas.width = w;
      canvas.height = h;
      const ctx = canvas.getContext("2d");
      if (!ctx) throw new Error("no canvas");
      ctx.fillStyle = "#fff";
      ctx.fillRect(0, 0, w, h);
      ctx.drawImage(bitmap, 0, 0, w, h);
      for (const q of [0.85, 0.7, 0.55]) {
        const blob = await new Promise<Blob | null>((resolve) => canvas.toBlob(resolve, "image/jpeg", q));
        if (blob && blob.size <= IMAGE_TARGET_BYTES) {
          return { bytes: new Uint8Array(await blob.arrayBuffer()), mime: "image/jpeg" };
        }
      }
      side = Math.floor(side * 0.75);
    }
  } finally {
    bitmap.close?.();
  }
  throw new Error("could not shrink");
};

function isImageFile(file: File, name: string): boolean {
  return file.type.startsWith("image/") || IMAGE_EXT.test(name) || OTHER_IMAGE_EXT.test(name);
}

async function readImage(file: File, name: string, shrink: ImageShrinker, now: Date): Promise<Attachment> {
  const original = new Uint8Array(await readBytes(file));
  const mime = sniffImageType(original);
  if (!mime) {
    throw new AttachError(
      OTHER_IMAGE_EXT.test(name) || (file.type.startsWith("image/") && !EXT_OF[file.type])
        ? `${name}: this picture format is not supported. Use PNG, JPEG, GIF or WebP.`
        : `${name} is not a valid picture.`,
    );
  }
  let out: ImageBytes = { bytes: original, mime };
  if (original.byteLength > IMAGE_TARGET_BYTES) {
    if (mime === "image/gif") {
      throw new AttachError(
        `${name} is ${formatBytes(original.byteLength)}; a GIF cannot be shrunk, the limit is ${formatBytes(IMAGE_TARGET_BYTES)}.`,
      );
    }
    try {
      out = await shrink(original, mime);
    } catch {
      throw new AttachError(`${name} is ${formatBytes(original.byteLength)} and could not be shrunk.`);
    }
    if (out.bytes.byteLength > MAX_IMAGE_BYTES) {
      throw new AttachError(`${name} is still ${formatBytes(out.bytes.byteLength)} after shrinking; the limit is ${formatBytes(MAX_IMAGE_BYTES)}.`);
    }
  }
  const url =
    typeof URL !== "undefined" && typeof URL.createObjectURL === "function"
      ? URL.createObjectURL(new Blob([out.bytes as BlobPart], { type: out.mime }))
      : "";
  return {
    name: imageName(file.name, out.mime, now),
    content: "",
    size: out.bytes.byteLength,
    image: { data: toBase64(out.bytes), url, mime: out.mime },
  };
}

// readAttachment turns a chosen file into an attachment, or throws an
// AttachError that says why it cannot be used. A picture is accepted when its
// bytes are a PNG, JPEG, GIF or WebP; other binary formats are refused by name,
// and anything else must be UTF-8 text.
export async function readAttachment(
  file: File,
  shrink: ImageShrinker = shrinkInBrowser,
  now: Date = new Date(),
): Promise<Attachment> {
  const name = file.name || "file.txt";
  if (isImageFile(file, name)) return readImage(file, file.name, shrink, now);
  if (BINARY_EXT.test(name)) {
    throw new AttachError(`${name}: only text files and pictures (PNG, JPEG, GIF, WebP) can be attached.`);
  }
  if (file.size > MAX_FILE_BYTES) {
    throw new AttachError(
      `${name} is ${formatBytes(file.size)}; the limit is ${formatBytes(MAX_FILE_BYTES)}.`,
    );
  }
  const bytes = await readBytes(file);
  let content: string;
  try {
    content = new TextDecoder("utf-8", { fatal: true }).decode(bytes);
  } catch {
    throw new AttachError(`${name} is not valid UTF-8 text.`);
  }
  if (content.includes("\u0000")) throw new AttachError(`${name} is not a text file.`);
  if (content.trim() === "") throw new AttachError(`${name} is empty.`);
  return { name, content, size: file.size };
}

// toOutgoing is the form an attachment is sent in.
export function toOutgoing(a: Attachment): OutgoingFile {
  return a.image ? { name: a.name, data: a.image.data } : { name: a.name, content: a.content };
}

// releaseAttachment frees the preview of a picture that is no longer needed.
export function releaseAttachment(a: Attachment): void {
  if (a.image?.url && typeof URL !== "undefined" && typeof URL.revokeObjectURL === "function") {
    URL.revokeObjectURL(a.image.url);
  }
}

export interface AddResult {
  files: Attachment[]; // the list after adding
  errors: string[]; // one message per file that was not added
}

// addFiles reads the chosen files and appends the usable ones, up to MAX_FILES
// in all. Problems are reported per file; the good files are still added.
export async function addFiles(
  current: Attachment[],
  chosen: File[],
  shrink: ImageShrinker = shrinkInBrowser,
  now: Date = new Date(),
): Promise<AddResult> {
  const files = current.slice();
  const errors: string[] = [];
  for (const f of chosen) {
    if (files.length >= MAX_FILES) {
      errors.push(`${f.name || "file"}: at most ${MAX_FILES} files per message.`);
      continue;
    }
    try {
      files.push(await readAttachment(f, shrink, now));
    } catch (e) {
      errors.push(
        e instanceof AttachError ? e.message : `${f.name || "file"}: could not be read.`,
      );
    }
  }
  return { files, errors };
}

// filesOf lists the files in a drag-and-drop or paste payload, ignoring other
// kinds of items such as dragged text. Some browsers fill only the items of a
// pasted picture, so those are read when files is empty.
export function filesOf(
  data: { files?: FileList | File[] | null; items?: DataTransferItemList | ArrayLike<{ kind: string; getAsFile(): File | null }> | null } | null | undefined,
): File[] {
  const files = data?.files ? Array.from(data.files) : [];
  if (files.length > 0 || !data?.items) return files;
  const out: File[] = [];
  for (const item of Array.from(data.items as ArrayLike<{ kind: string; getAsFile(): File | null }>)) {
    if (item.kind === "file") {
      const f = item.getAsFile();
      if (f) out.push(f);
    }
  }
  return out;
}
