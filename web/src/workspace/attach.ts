// Text files attached to a message in the AI Workspace. They are read in the
// browser and sent as text; the server checks them again and keeps the limits
// of internal/conversation (files.go) as the authority.

export const MAX_FILES = 3;
export const MAX_FILE_BYTES = 200 * 1024;

export interface Attachment {
  name: string;
  content: string;
  size: number; // bytes, for display
}

// AttachError carries a message that can be shown to the person as it is.
export class AttachError extends Error {
  constructor(message: string) {
    super(message);
    this.name = "AttachError";
  }
}

const BINARY_EXT =
  /\.(png|jpe?g|gif|webp|bmp|ico|svg|heic|avif|tiff?|pdf|docx?|xlsx?|pptx?|zip|gz|tgz|7z|rar|tar|exe|dll|so|bin|mp3|wav|mp4|mov|avi|mkv)$/i;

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

// readAttachment turns a chosen file into text, or throws an AttachError that
// says why it cannot be used. Only text is accepted: images and other binary
// formats are refused by type, then by content.
export async function readAttachment(file: File): Promise<Attachment> {
  const name = file.name || "file.txt";
  if (file.type.startsWith("image/") || BINARY_EXT.test(name)) {
    throw new AttachError(
      `${name}: only text files can be attached (images and documents are not supported yet).`,
    );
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

export interface AddResult {
  files: Attachment[]; // the list after adding
  errors: string[]; // one message per file that was not added
}

// addFiles reads the chosen files and appends the usable ones, up to MAX_FILES
// in all. Problems are reported per file; the good files are still added.
export async function addFiles(
  current: Attachment[],
  chosen: File[],
): Promise<AddResult> {
  const files = current.slice();
  const errors: string[] = [];
  for (const f of chosen) {
    if (files.length >= MAX_FILES) {
      errors.push(`${f.name || "file"}: at most ${MAX_FILES} files per message.`);
      continue;
    }
    try {
      files.push(await readAttachment(f));
    } catch (e) {
      errors.push(
        e instanceof AttachError ? e.message : `${f.name || "file"}: could not be read.`,
      );
    }
  }
  return { files, errors };
}

// filesOf lists the files in a drag-and-drop or paste payload, ignoring other
// kinds of items such as dragged text.
export function filesOf(data: Pick<DataTransfer, "files"> | null | undefined): File[] {
  return data?.files ? Array.from(data.files) : [];
}
