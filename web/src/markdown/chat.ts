// Renders an AI reply in the AI Workspace chat.
//
// Model output is untrusted text: it can contain raw HTML, scripts, tracking
// images or javascript: links. So this renderer is deliberately separate from
// the vault pipeline (no wiki links, no asset rewriting) and uses its own
// marked instance and its own DOMPurify instance, so the link hook below does
// not change how other parts of the app are sanitized.
import DOMPurify from "dompurify";
import { Marked } from "marked";

const md = new Marked({ gfm: true, breaks: false });

// Nothing that loads remote content, submits data or restyles the page.
const FORBID_TAGS = [
  "img",
  "picture",
  "source",
  "video",
  "audio",
  "iframe",
  "object",
  "embed",
  "form",
  "input",
  "button",
  "textarea",
  "select",
  "style",
  "link",
  "meta",
  "svg",
  "math",
  "base",
];
const FORBID_ATTR = ["style", "id", "name", "class"];
// Only web and mail links stay clickable; relative and javascript: URLs lose their href.
const ALLOWED_URI_REGEXP = /^(?:https?|mailto):/i;

type Purifier = ReturnType<typeof DOMPurify>;
let purify: Purifier | null = null;

function getPurifier(): Purifier {
  if (!purify) {
    purify = DOMPurify(window);
    purify.addHook("afterSanitizeAttributes", (node) => {
      if (node.tagName === "A" && node.hasAttribute("href")) {
        node.setAttribute("target", "_blank");
        node.setAttribute("rel", "noopener noreferrer nofollow");
      }
    });
  }
  return purify;
}

function escapeHtml(text: string): string {
  return text
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;")
    .replace(/"/g, "&quot;");
}

const CACHE_LIMIT = 300;
const cache = new Map<string, string>();

/** Converts a Markdown reply to sanitized HTML. Safe to use with v-html. */
export function renderChatMarkdown(markdown: string): string {
  const hit = cache.get(markdown);
  if (hit !== undefined) return hit;

  let html: string;
  try {
    const raw = md.parse(markdown, { async: false }) as string;
    html = getPurifier().sanitize(raw, { FORBID_TAGS, FORBID_ATTR, ALLOWED_URI_REGEXP });
  } catch {
    // A reply must always be readable, even if rendering fails.
    html = `<p>${escapeHtml(markdown).replace(/\n/g, "<br>")}</p>`;
  }

  if (cache.size >= CACHE_LIMIT) {
    const oldest = cache.keys().next().value;
    if (oldest !== undefined) cache.delete(oldest);
  }
  cache.set(markdown, html);
  return html;
}
