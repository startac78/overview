// Small pure helpers for the document preview, apart from preview.ts so they
// can be tested without the Markdown pipeline.

// styleIsSafe keeps KaTeX's layout styles but drops anything that could load a
// resource or run code.
export function styleIsSafe(style: string): boolean {
  return !/url\s*\(|@import|expression\s*\(|javascript:|behavior\s*:|-moz-binding/i.test(style);
}

// stripFrontmatter hides the YAML header the vault keeps at the top of a note.
export function stripFrontmatter(raw: string): string {
  const m = /^---\r?\n[\s\S]*?\r?\n---[ \t]*(?:\r?\n|$)/.exec(raw);
  return m ? raw.slice(m[0].length) : raw;
}
