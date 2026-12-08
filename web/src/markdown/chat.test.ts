// @vitest-environment jsdom
import { describe, expect, it } from "vitest";
import { renderChatMarkdown } from "./chat";

function dom(html: string): HTMLElement {
  const el = document.createElement("div");
  el.innerHTML = html;
  return el;
}

describe("renderChatMarkdown", () => {
  it("renders the Markdown a model typically answers with", () => {
    const el = dom(
      renderChatMarkdown(
        "### 제목\n\n**굵게** 와 `code`\n\n* 하나\n* 둘\n\n1. a\n2. b\n\n| A | B |\n|---|---|\n| 1 | 2 |\n\n> 인용\n\n---\n",
      ),
    );
    expect(el.querySelector("h3")?.textContent).toBe("제목");
    expect(el.querySelector("strong")?.textContent).toBe("굵게");
    expect(el.querySelector("code")?.textContent).toBe("code");
    expect(el.querySelectorAll("ul > li")).toHaveLength(2);
    expect(el.querySelectorAll("ol > li")).toHaveLength(2);
    expect(el.querySelector("table th")?.textContent).toBe("A");
    expect(el.querySelector("blockquote")).not.toBeNull();
    expect(el.querySelector("hr")).not.toBeNull();
  });

  it("keeps fenced code as text, not markup", () => {
    const el = dom(renderChatMarkdown("```js\nconst a = '<b>x</b>';\n```"));
    expect(el.querySelector("pre code")?.textContent).toContain("<b>x</b>");
    expect(el.querySelector("pre code b")).toBeNull();
  });

  it("removes scripts, event handlers and styles", () => {
    const html = renderChatMarkdown(
      'hi <script>alert(1)</script><b onclick="x()">b</b> <span style="position:fixed">s</span>' +
        '<iframe src="https://evil.example"></iframe><style>*{display:none}</style>',
    );
    for (const bad of ["<script", "onclick", "style", "iframe"]) {
      expect(html.toLowerCase()).not.toContain(bad);
    }
    expect(html).toContain("<b>b</b>");
  });

  it("drops images so a reply cannot make the browser call a remote host", () => {
    const html = renderChatMarkdown(
      "![x](https://tracker.example/p.png) <img src=x onerror=alert(1)>",
    );
    expect(html).not.toContain("<img");
    expect(html).not.toContain("tracker.example/p.png");
  });

  it("opens web links in a new tab without leaking the opener", () => {
    const a = dom(renderChatMarkdown("[Docs](https://example.com/a)")).querySelector(
      "a",
    )!;
    expect(a.getAttribute("href")).toBe("https://example.com/a");
    expect(a.getAttribute("target")).toBe("_blank");
    expect(a.getAttribute("rel")).toBe("noopener noreferrer nofollow");
    const mail = dom(renderChatMarkdown("[me](mailto:a@b.example)")).querySelector("a")!;
    expect(mail.getAttribute("href")).toBe("mailto:a@b.example");
  });

  it("strips javascript:, data: and relative link targets", () => {
    for (const md of [
      "[x](javascript:alert(1))",
      "[x](JaVaScRiPt:alert(1))",
      "[x](data:text/html;base64,PHNjcmlwdD4=)",
      "[x](/api/v1/ai/models)",
      "[x](#top)",
    ]) {
      const a = dom(renderChatMarkdown(md)).querySelector("a");
      expect(a?.getAttribute("href") ?? null, md).toBeNull();
    }
  });

  it("does not turn wiki links or vault assets into anything special", () => {
    const html = renderChatMarkdown("see [[Some Note]] and ![pic](assets/p.png)");
    expect(html).toContain("[[Some Note]]");
    expect(html).not.toContain("<img");
  });

  it("does not change how other code sanitizes links", async () => {
    renderChatMarkdown("[a](https://example.com)");
    const { default: DOMPurify } = await import("dompurify");
    const out = DOMPurify.sanitize('<a href="https://example.com">a</a>');
    expect(out).not.toContain("target=");
  });

  it("handles empty and plain text, and caches by content", () => {
    expect(renderChatMarkdown("")).toBe("");
    const a = renderChatMarkdown("plain **text**");
    expect(renderChatMarkdown("plain **text**")).toBe(a);
    expect(dom(a).querySelector("p")?.textContent).toBe("plain text");
  });
});
