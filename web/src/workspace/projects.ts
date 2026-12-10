// Pure logic for sessions, projects and message details in the AI Workspace.
// Kept apart from the components so it can be tested without a browser.
import type { ConversationMessage, ConversationSummary, ProjectFile, ProjectInfo } from "../api";

// The server dates saved conversations in the person's own time zone. This is
// the offset the browser reports: minutes east of UTC (Seoul is +540).
export function utcOffsetMinutes(d: Date = new Date()): number {
  return -d.getTimezoneOffset() || 0;
}

// The last segment of a project folder path.
export function projectLabel(path: string): string {
  const i = path.lastIndexOf("/");
  return i < 0 ? path : path.slice(i + 1);
}

export interface ConversationGroup {
  key: string; // the project path, or "" for conversations without a project
  label: string;
  items: ConversationSummary[];
  // The project folder is gone from the vault; the conversations keep the link.
  missing: boolean;
}

// groupConversations puts conversations under their project. Groups are ordered
// by their newest conversation, conversations inside a group newest first, and
// conversations that belong to no project come last.
export function groupConversations(
  convs: ConversationSummary[],
  projects: Pick<ProjectInfo, "path" | "name">[],
): ConversationGroup[] {
  const known = new Map(projects.map((p) => [p.path, p.name]));
  const byKey = new Map<string, ConversationGroup>();
  for (const c of convs) {
    const key = c.project ?? "";
    let g = byKey.get(key);
    if (!g) {
      g = {
        key,
        label: key ? (known.get(key) ?? projectLabel(key)) : "",
        items: [],
        missing: key !== "" && !known.has(key),
      };
      byKey.set(key, g);
    }
    g.items.push(c);
  }
  const newest = (g: ConversationGroup) => Math.max(...g.items.map((c) => Date.parse(c.updated) || 0));
  const groups = [...byKey.values()];
  for (const g of groups) g.items.sort((a, b) => (Date.parse(b.updated) || 0) - (Date.parse(a.updated) || 0));
  return groups.sort((a, b) => {
    if ((a.key === "") !== (b.key === "")) return a.key === "" ? 1 : -1;
    return newest(b) - newest(a);
  });
}

const pad = (n: number) => String(n).padStart(2, "0");

// formatClock shows when something happened: "21:30" for today, "12/10 21:30"
// for earlier this year, and "2025-12-10 21:30" for other years.
export function formatClock(iso: string, now: Date = new Date()): string {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return "";
  const hm = `${pad(d.getHours())}:${pad(d.getMinutes())}`;
  if (d.getFullYear() !== now.getFullYear()) return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${hm}`;
  if (d.getMonth() === now.getMonth() && d.getDate() === now.getDate()) return hm;
  return `${pad(d.getMonth() + 1)}/${pad(d.getDate())} ${hm}`;
}

// formatTook renders how long a model took: "8.2s", "34s", "1m 05s". It
// returns "" when the time was not recorded.
export function formatTook(ms: number | undefined): string {
  if (!ms || ms <= 0 || !Number.isFinite(ms)) return "";
  if (ms < 10_000) return `${(ms / 1000).toFixed(1)}s`;
  if (ms < 60_000) return `${Math.floor(ms / 1000)}s`;
  const s = Math.floor(ms / 1000);
  return `${Math.floor(s / 60)}m ${pad(s % 60)}s`;
}

// messageMeta is the line above a message: who, which model, when, how long.
export function messageMeta(m: ConversationMessage, now: Date = new Date()): string {
  const parts = [m.role === "user" ? "You" : "Assistant"];
  if (m.role === "assistant" && m.model) parts.push(m.model);
  const when = formatClock(m.at, now);
  if (when) parts.push(when);
  const took = m.role === "assistant" ? formatTook(m.tookMs) : "";
  if (took) parts.push(took);
  return parts.join(" · ");
}

// dayLabel names a day for a timeline: Today, Yesterday, or the date.
export function dayLabel(iso: string, now: Date = new Date()): string {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return "";
  const startOf = (x: Date) => new Date(x.getFullYear(), x.getMonth(), x.getDate()).getTime();
  const days = Math.round((startOf(now) - startOf(d)) / 86_400_000);
  if (days === 0) return "Today";
  if (days === 1) return "Yesterday";
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`;
}

export interface DayGroup<T> {
  label: string;
  items: T[];
}

// groupByDay splits newest-first items into consecutive days.
export function groupByDay<T extends { updated: string }>(items: T[], now: Date = new Date()): DayGroup<T>[] {
  const out: DayGroup<T>[] = [];
  for (const it of items) {
    const label = dayLabel(it.updated, now);
    const last = out[out.length - 1];
    if (last && last.label === label) last.items.push(it);
    else out.push({ label, items: [it] });
  }
  return out;
}

// The route that opens a note in the editor.
export function noteHref(path: string): string {
  return "/note/" + path.split("/").map(encodeURIComponent).join("/");
}

export const PROJECT_DOCS = ["PROJECT.md", "CURRENT-STATE.md", "HANDOFF.md"] as const;

export function projectDoc(p: Pick<ProjectInfo, "path" | "files">, name: string): ProjectFile | undefined {
  return p.files.find((f) => f.path === `${p.path}/${name}`);
}

// The saved conversations of a project, newest first (the server sorts them).
export function historyFiles(p: Pick<ProjectInfo, "path" | "files">): ProjectFile[] {
  return p.files.filter((f) => f.path.startsWith(`${p.path}/work-history/`));
}

const BRIEFING_LIMIT = 6000;

function clip(text: string): string {
  const t = text.trim();
  if (t.length <= BRIEFING_LIMIT) return t;
  return t.slice(0, BRIEFING_LIMIT).trimEnd() + "\n\n[… 길어서 여기까지만 포함했습니다. 전체는 원본 문서를 읽으세요.]";
}

// briefingText builds the text to paste into a new session or an outside agent
// so it can pick the project up: where the documents are, in what order to read
// them, and the current state and handoff themselves.
export function briefingText(
  project: Pick<ProjectInfo, "name" | "path">,
  docs: { state?: string; handoff?: string },
): string {
  const p = project.path;
  const lines = [
    `# 프로젝트 브리핑: ${project.name}`,
    "",
    `이미 진행 중인 프로젝트를 이어서 작업합니다. 문서는 Overview 지식 저장소의 \`${p}/\` 폴더에 있습니다.`,
    "",
    "## 읽는 순서",
    `1. \`${p}/PROJECT.md\` — 목적, 범위, 구조`,
    `2. \`${p}/CURRENT-STATE.md\` — 지금 어디까지 왔는지`,
    `3. \`${p}/HANDOFF.md\` — 이어서 시작하는 방법`,
    `4. \`${p}/work-history/\` — 가장 최근 항목부터`,
    "",
    "## 규칙",
    "- 문서에 없는 사실은 추측하지 말고 확인을 요청합니다.",
    "- 수치와 날짜는 출처가 있는 것만 사실로 적습니다.",
    "- 작업을 마치면 CURRENT-STATE.md를 갱신하고 work-history/에 기록을 남깁니다.",
  ];
  if (docs.handoff?.trim()) lines.push("", "## 인수인계 (HANDOFF.md)", "", clip(docs.handoff));
  if (docs.state?.trim()) lines.push("", "## 현재 상태 (CURRENT-STATE.md)", "", clip(docs.state));
  return lines.join("\n") + "\n";
}
