// Renders a vault document for reading in the AI Workspace: the editor's own
// Markdown pipeline (tables, task lists, math, Mermaid blocks), then a
// sanitizer, because these documents may have been written by a model or pasted
// from elsewhere. Reading only: nothing here edits a note.
import DOMPurify from "dompurify";

import { mdToHtml } from "../markdown/pipeline";
import { styleIsSafe } from "./previewutil";

type Purifier = ReturnType<typeof DOMPurify>;
let purify: Purifier | null = null;

// Nothing that loads remote content, submits data or embeds another page.
const FORBID_TAGS = ["iframe", "object", "embed", "form", "input", "button", "textarea", "select", "script", "style", "link", "meta", "base", "video", "audio", "source"];
const FORBID_ATTR = ["srcset", "formaction", "action"];
// Pictures of the vault are served from our own origin; nothing else loads.
const SAFE_URI = /^(?:https?:|mailto:|#|\/(?!\/)|\.{0,2}\/)/i;

function getPurifier(): Purifier {
  if (!purify) {
    purify = DOMPurify(window);
    purify.addHook("afterSanitizeAttributes", (node) => {
      const style = node.getAttribute?.("style");
      if (style !== null && style !== undefined && !styleIsSafe(style)) node.removeAttribute("style");
      if (node.tagName === "A" && node.hasAttribute("href")) {
        node.setAttribute("rel", "noopener noreferrer nofollow");
        if (/^https?:/i.test(node.getAttribute("href") ?? "")) node.setAttribute("target", "_blank");
      }
    });
  }
  return purify;
}

// previewHtml turns Markdown into safe HTML. Mermaid blocks come out as
// <div class="mermaid" data-source>; call renderMermaid on the container
// afterwards to draw them.
export function previewHtml(markdown: string): string {
  return getPurifier().sanitize(mdToHtml(markdown), {
    USE_PROFILES: { html: true, svg: true, svgFilters: false, mathMl: true },
    FORBID_TAGS,
    FORBID_ATTR,
    ALLOWED_URI_REGEXP: SAFE_URI,
    ADD_ATTR: ["target"],
  });
}
