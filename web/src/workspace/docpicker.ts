import type { TreeNode } from "../api";

// Choosing Overview documents to attach to a message ("@" in the input).

// The server accepts at most this many documents per message.
export const MAX_REFS = 5;

export interface DocOption {
  path: string;
  title: string;
}

// flattenNotes lists every note in the tree, folders opened, in tree order.
export function flattenNotes(nodes: TreeNode[]): DocOption[] {
  const out: DocOption[] = [];
  const walk = (list: TreeNode[]) => {
    for (const n of list) {
      if (n.type === "folder") walk(n.children ?? []);
      else out.push({ path: n.path, title: (n.title || n.name || n.path).trim() });
    }
  };
  walk(nodes);
  return out;
}

// filterDocs picks the documents whose title or path contains the query (case
// and surrounding spaces ignored), best matches first: title starts with it,
// then title contains it, then only the path contains it. Documents already
// chosen are left out. An empty query lists the first documents as they are.
export function filterDocs(
  all: DocOption[],
  query: string,
  chosen: string[] = [],
  limit = 8,
): DocOption[] {
  const q = query.trim().toLowerCase();
  const skip = new Set(chosen);
  const ranked: { d: DocOption; rank: number }[] = [];
  for (const d of all) {
    if (skip.has(d.path)) continue;
    if (!q) {
      ranked.push({ d, rank: 0 });
      continue;
    }
    const title = d.title.toLowerCase();
    const path = d.path.toLowerCase();
    if (title.startsWith(q)) ranked.push({ d, rank: 0 });
    else if (title.includes(q)) ranked.push({ d, rank: 1 });
    else if (path.includes(q)) ranked.push({ d, rank: 2 });
  }
  // Array.prototype.sort is stable, so equal ranks keep tree order.
  ranked.sort((a, b) => a.rank - b.rank);
  return ranked.slice(0, limit).map((r) => r.d);
}

export interface Mention {
  start: number; // index of the "@"
  end: number; // caret position
  query: string;
}

// findMention finds an "@word" that ends at the caret and starts a word, so an
// email address such as a@b.com is not mistaken for a document search.
export function findMention(text: string, caret: number): Mention | null {
  if (caret < 0 || caret > text.length) return null;
  const before = text.slice(0, caret);
  const m = /(^|\s)@([^\s@]*)$/.exec(before);
  if (!m) return null;
  const start = before.length - m[2].length - 1;
  return { start, end: caret, query: m[2] };
}

// removeMention cuts the "@query" out of the text and returns the new text and
// where the caret belongs. A space left on both sides is collapsed to one.
export function removeMention(
  text: string,
  mention: Mention,
): { text: string; caret: number } {
  let head = text.slice(0, mention.start);
  const tail = text.slice(mention.end);
  if (head.endsWith(" ") && tail.startsWith(" ")) head = head.slice(0, -1);
  return { text: head + tail, caret: head.length };
}

// docLabel is the short text shown on a chip: the title, or the file name.
export function docLabel(path: string, title?: string): string {
  const t = (title ?? "").trim();
  if (t) return t;
  const base = path.split("/").pop() ?? path;
  return base.replace(/\.(md|markdown)$/i, "");
}
