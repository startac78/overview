<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from "vue";
import { api, ApiError } from "../api";
import type {
  AIModel,
  Conversation,
  ConversationFile,
  ConversationSummary,
  DiscoveredModel,
  ProjectCreated,
  ProjectFile,
  ProjectInfo,
} from "../api";
import { renderChatMarkdown } from "../markdown/chat";
import { elapsedSeconds, formatElapsed, isAbort, pendingHint } from "../workspace/pending";
import {
  MAX_REFS,
  docLabel,
  filterDocs,
  findMention,
  flattenNotes,
  removeMention,
} from "../workspace/docpicker";
import type { DocOption, Mention } from "../workspace/docpicker";
import {
  IMAGE_ACCEPT,
  MAX_FILES,
  addFiles,
  filesOf,
  formatBytes,
  releaseAttachment,
  toOutgoing,
} from "../workspace/attach";
import type { Attachment } from "../workspace/attach";
import { groupConversations, messageMeta, projectLabel, utcOffsetMinutes } from "../workspace/projects";
import ProjectAgent from "../components/ProjectAgent.vue";
import ProjectHistory from "../components/ProjectHistory.vue";
import ProjectKnowledge from "../components/ProjectKnowledge.vue";
import ProjectPromote from "../components/ProjectPromote.vue";

const activeTab = ref("chat");
const tabs = [
  { id: "chat", label: "Chat" },
  { id: "knowledge", label: "Knowledge" },
  { id: "agent", label: "Agent" },
  { id: "history", label: "History" },
];

const LAST_KEY = "workspace.activeConversation";

const conversations = ref<ConversationSummary[]>([]);
const active = ref<Conversation | null>(null);
const input = ref("");
const busy = ref(false);
const error = ref("");
const aiEnabled = ref(true);
const messagesEl = ref<HTMLElement | null>(null);

const errorCode = ref("");
const models = ref<AIModel[]>([]);
const activeModelId = ref("default");
const showAddModel = ref(false);
const addBusy = ref(false);
const addError = ref("");
const addForm = ref({ name: "", baseUrl: "", model: "", apiKey: "" });

const DISCOVERED_PREFIX = "default:"; // models reported by the server's own provider

const discovered = ref<DiscoveredModel[]>([]);
const discoverBusy = ref(false);
const discoverError = ref("");

const builtinModel = computed(() => models.value.find((m) => m.builtin) ?? null);
const addedModels = computed(() => models.value.filter((m) => !m.builtin));

function isDiscoveredId(id: string): boolean {
  return id.startsWith(DISCOVERED_PREFIX) && id.length > DISCOVERED_PREFIX.length;
}

// Added or built-in models only; a discovered model has no entry in models.
const activeModel = computed(() => models.value.find((m) => m.id === activeModelId.value) ?? null);

// The model name shown as "Active", also for a discovered model.
const activeModelName = computed(() => {
  if (isDiscoveredId(activeModelId.value)) return activeModelId.value.slice(DISCOVERED_PREFIX.length);
  return activeModel.value?.model ?? "";
});

// Discovered models of the server provider, without the one that is already the
// built-in default. The selected model stays listed even if the provider's
// current list lacks it (or could not be loaded), so the select never goes blank.
const discoveredOptions = computed(() => {
  const builtinName = builtinModel.value?.model;
  const list = discovered.value.filter((d) => d.model !== builtinName);
  const id = activeModelId.value;
  if (isDiscoveredId(id) && !list.some((d) => d.id === id)) {
    list.unshift({ id, model: id.slice(DISCOVERED_PREFIX.length) });
  }
  return list;
});

// A discovered model is answered by the server default provider.
const activeAvailable = computed(() =>
  isDiscoveredId(activeModelId.value) ? !!builtinModel.value?.available : !!activeModel.value?.available,
);
// Fall back to the server AI status if the model list could not be loaded.
const canChat = computed(() => (models.value.length > 0 ? activeAvailable.value : aiEnabled.value));

const canRetry = computed(() => {
  const msgs = active.value?.messages ?? [];
  return !busy.value && msgs.length > 0 && msgs[msgs.length - 1].role === "user";
});

// Files attached to the message being written: chosen with the button, dropped
// on the input, or pasted (a screenshot from the clipboard works too). Text is
// sent as text; pictures are shrunk here when large and sent as base64.
const FILE_ACCEPT =
  ".md,.markdown,.txt,.csv,.tsv,.json,.yaml,.yml,.toml,.ini,.conf,.log,.xml,.html,.css,.sql,.sh,.go,.py,.js,.ts,.java,.c,.h,.cpp,.rs,text/*," +
  IMAGE_ACCEPT;
const files = ref<Attachment[]>([]);
const attachError = ref("");
const dragging = ref(false);
const fileInput = ref<HTMLInputElement | null>(null);
const filesFull = computed(() => files.value.length >= MAX_FILES);

async function attachFiles(chosen: File[]) {
  if (chosen.length === 0) return;
  const r = await addFiles(files.value, chosen);
  files.value = r.files;
  attachError.value = r.errors.join(" ");
}

function pickFiles() {
  fileInput.value?.click();
}

async function onPickFiles(e: Event) {
  const el = e.target as HTMLInputElement;
  await attachFiles(Array.from(el.files ?? []));
  el.value = ""; // choosing the same file again must fire a change
}

function carriesFiles(e: DragEvent): boolean {
  return Array.from(e.dataTransfer?.types ?? []).includes("Files");
}

function onDragOver(e: DragEvent) {
  if (busy.value || !canChat.value || !carriesFiles(e)) return; // dragged text keeps its default
  e.preventDefault();
  dragging.value = true;
  if (e.dataTransfer) e.dataTransfer.dropEffect = "copy";
}

async function onDrop(e: DragEvent) {
  dragging.value = false;
  if (busy.value || !canChat.value || !carriesFiles(e)) return;
  e.preventDefault();
  await attachFiles(filesOf(e.dataTransfer));
}

async function onPaste(e: ClipboardEvent) {
  const pasted = filesOf(e.clipboardData);
  if (pasted.length === 0) return; // plain text pastes as usual
  e.preventDefault();
  await attachFiles(pasted);
}

function removeFile(i: number) {
  const gone = files.value[i];
  if (gone) releaseAttachment(gone);
  files.value = files.value.filter((_, k) => k !== i);
  attachError.value = "";
}

// The input grows with what is typed, up to a limit, then scrolls.
function resizeInput() {
  const el = textareaEl.value;
  if (!el) return;
  el.style.height = "auto";
  if (el.scrollHeight > 0) el.style.height = Math.min(el.scrollHeight, 260) + "px";
}
watch(input, () => void nextTick(resizeInput));

// Overview documents attached to the message being written. Typing "@" opens
// a list of documents; the chosen ones are shown as chips and sent with the
// message so the model can read them.
const textareaEl = ref<HTMLTextAreaElement | null>(null);
const allDocs = ref<DocOption[]>([]);
const docsError = ref("");
let docsLoadedAt = 0;
const refs = ref<DocOption[]>([]);
const mention = ref<Mention | null>(null);
const pickIndex = ref(0);
// How many matches the list shows at once. A long list scrolls; past this the
// footer says how many more there are, so a short list is never mistaken for
// the whole vault.
const PICKER_SHOW = 50;
const pickerMatches = computed(() =>
  mention.value
    ? filterDocs(
        allDocs.value,
        mention.value.query,
        refs.value.map((r) => r.path),
        Infinity,
      )
    : [],
);
const pickerItems = computed(() => pickerMatches.value.slice(0, PICKER_SHOW));
const refsFull = computed(() => refs.value.length >= MAX_REFS);

async function loadDocs() {
  if (allDocs.value.length > 0 && Date.now() - docsLoadedAt < 60_000) return;
  try {
    allDocs.value = flattenNotes(await api.tree());
    docsLoadedAt = Date.now();
    docsError.value = "";
  } catch (e) {
    docsError.value = errMessage(e);
  }
}

// updateMention looks at the text before the caret to decide whether the
// document list is open. It reads the element itself because the bound value
// lags behind while a Korean/Japanese word is still being composed.
function updateMention() {
  const el = textareaEl.value;
  const m = el && !refsFull.value ? findMention(el.value, el.selectionStart ?? 0) : null;
  mention.value = m;
  pickIndex.value = 0;
  if (m) void loadDocs();
}

function closePicker() {
  mention.value = null;
}

async function chooseDoc(d: DocOption) {
  const el = textareaEl.value;
  const m = mention.value;
  if (!el || !m || refsFull.value || refs.value.some((r) => r.path === d.path)) return;
  const cut = removeMention(el.value, m);
  input.value = cut.text;
  refs.value = [...refs.value, d];
  mention.value = null;
  await nextTick();
  el.focus();
  el.setSelectionRange(cut.caret, cut.caret);
}

function removeRef(path: string) {
  refs.value = refs.value.filter((r) => r.path !== path);
  textareaEl.value?.focus();
}

// startMention is the "@" button: it types the "@" for people who do not know
// the shortcut.
async function startMention() {
  const el = textareaEl.value;
  if (!el || refsFull.value) return;
  const pos = el.selectionStart ?? el.value.length;
  const before = el.value.slice(0, pos);
  const lead = before !== "" && !/\s$/.test(before) ? " " : "";
  input.value = before + lead + "@" + el.value.slice(pos);
  await nextTick();
  const caret = before.length + lead.length + 1;
  el.focus();
  el.setSelectionRange(caret, caret);
  updateMention();
}

function onKeydown(e: KeyboardEvent) {
  if (e.isComposing) return; // keep Korean/Japanese IME composition intact
  const items = pickerItems.value;
  if (mention.value) {
    if (e.key === "ArrowDown" && items.length) {
      e.preventDefault();
      pickIndex.value = (pickIndex.value + 1) % items.length;
      return;
    }
    if (e.key === "ArrowUp" && items.length) {
      e.preventDefault();
      pickIndex.value = (pickIndex.value - 1 + items.length) % items.length;
      return;
    }
    if ((e.key === "Enter" || e.key === "Tab") && !e.shiftKey && items.length) {
      e.preventDefault();
      void chooseDoc(items[Math.min(pickIndex.value, items.length - 1)]);
      return;
    }
    if (e.key === "Escape") {
      e.preventDefault();
      closePicker();
      return;
    }
  }
  if (e.key === "Enter" && !e.shiftKey && !e.ctrlKey && !e.altKey && !e.metaKey) {
    e.preventDefault();
    void send();
  }
}

// While a request is pending: when it started, the clock tick, and the handle
// that lets the person stop waiting. Date.now() differences keep the count
// right even if the browser throttles timers in a background tab.
const startedAt = ref(0);
const nowMs = ref(0);
const elapsed = computed(() => (busy.value ? elapsedSeconds(startedAt.value, nowMs.value) : 0));
const elapsedLabel = computed(() => formatElapsed(elapsed.value));
const waitHint = computed(() => pendingHint(elapsed.value));
let tick: ReturnType<typeof setInterval> | undefined;
let controller: AbortController | undefined;
let stopped = false;
let unmounted = false;

function startClock() {
  stopClock();
  startedAt.value = Date.now();
  nowMs.value = startedAt.value;
  tick = setInterval(() => {
    nowMs.value = Date.now();
  }, 1000);
}

function stopClock() {
  if (tick !== undefined) clearInterval(tick);
  tick = undefined;
}

// stop gives up waiting. The server saved the message before calling the
// model, so it stays in the conversation and can be retried.
function stop() {
  if (!busy.value || !controller) return;
  stopped = true;
  controller.abort();
}

onBeforeUnmount(() => {
  unmounted = true;
  stopClock();
  controller?.abort();
});

function errMessage(e: unknown): string {
  return e instanceof Error ? e.message : String(e);
}

function setError(e: unknown) {
  error.value = errMessage(e);
  errorCode.value = e instanceof ApiError ? e.code : "";
}

function clearError() {
  error.value = "";
  errorCode.value = "";
}

async function loadModels() {
  try {
    const res = await api.listAIModels();
    models.value = res.models;
    activeModelId.value =
      res.models.some((m) => m.id === res.active) || isDiscoveredId(res.active) ? res.active : "default";
  } catch {
    models.value = []; // the model list is optional; chat falls back to the server default
  }
}

// Asks the server which models its AI provider offers. A failure only shows a
// note: the default model and chats keep working.
async function loadDiscovered(refresh: boolean) {
  if (discoverBusy.value || !builtinModel.value?.available) return;
  discoverBusy.value = true;
  discoverError.value = "";
  try {
    discovered.value = (await api.discoverAIModels(refresh)).models;
  } catch (e) {
    discoverError.value = errMessage(e);
  } finally {
    discoverBusy.value = false;
  }
}

// Choosing a model is remembered on the server for the next visit.
async function selectModel(id: string) {
  if (busy.value || id === activeModelId.value) return;
  const previous = activeModelId.value;
  activeModelId.value = id;
  try {
    await api.setActiveAIModel(id);
  } catch (e) {
    activeModelId.value = previous;
    setError(e);
  }
}

async function addModel() {
  if (addBusy.value) return;
  addBusy.value = true;
  addError.value = "";
  try {
    const m = await api.addAIModel({
      name: addForm.value.name,
      baseUrl: addForm.value.baseUrl,
      model: addForm.value.model,
      apiKey: addForm.value.apiKey,
    });
    await loadModels();
    await selectModel(m.id);
    addForm.value = { name: "", baseUrl: "", model: "", apiKey: "" };
    showAddModel.value = false;
  } catch (e) {
    addError.value = errMessage(e);
  } finally {
    addBusy.value = false;
  }
}

async function removeModel() {
  const m = activeModel.value;
  if (!m || m.builtin || busy.value) return;
  if (!window.confirm(`Remove model "${m.name}"? Its saved API key is deleted too.`)) return;
  try {
    await api.deleteAIModel(m.id);
    await loadModels();
  } catch (e) {
    setError(e);
  }
}

function remember(id: string | null) {
  try {
    if (id) localStorage.setItem(LAST_KEY, id);
    else localStorage.removeItem(LAST_KEY);
  } catch {
    /* storage unavailable: restoring the last conversation is only a convenience */
  }
}

function recall(): string | null {
  try {
    return localStorage.getItem(LAST_KEY);
  } catch {
    return null;
  }
}

function upsert(c: Conversation | ConversationSummary) {
  const summary: ConversationSummary = {
    id: c.id,
    title: c.title,
    created: c.created,
    updated: c.updated,
    status: c.status,
    ...(c.project ? { project: c.project } : {}),
  };
  const next = conversations.value.filter((x) => x.id !== c.id);
  next.push(summary);
  next.sort((a, b) => (a.updated === b.updated ? (a.id < b.id ? 1 : -1) : a.updated < b.updated ? 1 : -1));
  conversations.value = next;
}

function formatTime(iso: string): string {
  const d = new Date(iso);
  return Number.isNaN(d.getTime())
    ? ""
    : d.toLocaleString(undefined, { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" });
}

async function scrollToEnd() {
  await nextTick();
  const el = messagesEl.value;
  if (el) el.scrollTop = el.scrollHeight;
}

async function select(id: string) {
  if (busy.value || active.value?.id === id) return;
  clearError();
  try {
    active.value = await api.getConversation(id);
    remember(id);
    await scrollToEnd();
  } catch (e) {
    setError(e);
  }
}

async function newConversation() {
  if (busy.value) return;
  clearError();
  try {
    const c = await api.createConversation();
    upsert(c);
    active.value = c;
    remember(c.id);
    input.value = "";
  } catch (e) {
    setError(e);
  }
}

async function removeConversation(c: ConversationSummary) {
  if (busy.value) return;
  if (!window.confirm(`Delete "${c.title}"?`)) return;
  clearError();
  try {
    await api.deleteConversation(c.id);
    conversations.value = conversations.value.filter((x) => x.id !== c.id);
    if (active.value?.id === c.id) {
      active.value = null;
      remember(null);
      const first = conversations.value[0];
      if (first) await select(first.id);
    }
  } catch (e) {
    setError(e);
  }
}

// send posts the typed message. With retry=true it asks the server to produce
// the reply to a trailing user message that was saved before an AI failure.
async function send(retry = false) {
  if (busy.value || !canChat.value) return;
  const text = retry ? "" : input.value.trim();
  if (!retry && !text) return;
  const sentRefs = retry ? [] : refs.value.slice();
  const sentFiles = retry ? [] : files.value.slice();
  // The draft (text, documents and files) is put back if nothing was stored.
  let restored = false;
  const restoreDraft = () => {
    restored = true;
    input.value = text;
    refs.value = sentRefs;
    files.value = sentFiles;
  };

  busy.value = true;
  clearError();
  stopped = false;
  controller = new AbortController();
  const signal = controller.signal;
  startClock();
  let before = active.value?.messages.length ?? 0;
  try {
    if (!active.value) {
      const c = await api.createConversation();
      upsert(c);
      active.value = c;
      remember(c.id);
      before = 0;
    }
    const conv = active.value;
    if (!retry) {
      conv.messages.push({
        role: "user",
        content: text,
        at: new Date().toISOString(),
        ...(sentRefs.length ? { refs: sentRefs.map((r) => r.path) } : {}),
        ...(sentFiles.length
          ? {
              files: sentFiles.map(
                (f, i): ConversationFile => ({
                  id: String(i),
                  name: f.name,
                  ...(f.image ? { image: true, url: f.image.url } : {}),
                }),
              ),
            }
          : {}),
      });
      input.value = "";
      refs.value = [];
      files.value = [];
      attachError.value = "";
      mention.value = null;
      await scrollToEnd();
    }
    const res = await api.sendConversationMessage(
      conv.id,
      text,
      activeModelId.value,
      signal,
      sentRefs.map((r) => r.path),
      sentFiles.map(toOutgoing),
    );
    active.value = res.conversation;
    upsert(res.conversation);
  } catch (e) {
    if (unmounted) return;
    if (stopped && isAbort(e)) {
      error.value = "Stopped waiting. Your message is saved. Choose another model if you like, then press Retry.";
      errorCode.value = "stopped";
    } else {
      setError(e);
    }
    // The server saves the user message before calling the AI, so reload to
    // show what was actually stored; restore the draft if it was not.
    const id = active.value?.id;
    if (id) {
      try {
        const stored = await api.getConversation(id);
        active.value = stored;
        upsert(stored);
        if (!retry && stored.messages.length <= before) restoreDraft();
      } catch {
        if (!retry) restoreDraft();
      }
    } else if (!retry) {
      restoreDraft();
    }
  } finally {
    // Once stored, the pictures are shown from the server; free the local previews.
    if (!restored) sentFiles.forEach(releaseAttachment);
    stopClock();
    controller = undefined;
    busy.value = false;
    if (!unmounted) await scrollToEnd();
  }
}

// ---- Projects: sessions grouped by project, rename, promote, save ----------
const projects = ref<ProjectInfo[]>([]);
const projectsRoot = ref("AI-Workspace/PROJECTS");
const tabProject = ref(""); // the project the Knowledge, History and Agent tabs show
const promoting = ref(false);
const renamingId = ref("");
const renameText = ref("");
const notice = ref("");
let noticeTimer: ReturnType<typeof setTimeout> | undefined;

const groups = computed(() => groupConversations(conversations.value, projects.value));
const activeProject = computed(() => projects.value.find((p) => p.path === active.value?.project) ?? null);
const canPromote = computed(() => !!active.value && !active.value.project && !busy.value);
const canSave = computed(() => !!active.value && !!active.value.project && active.value.messages.length > 0 && !busy.value);

function say(text: string) {
  notice.value = text;
  if (noticeTimer) clearTimeout(noticeTimer);
  noticeTimer = setTimeout(() => (notice.value = ""), 6000);
}

async function loadProjects() {
  try {
    const r = await api.listProjects();
    projects.value = r.projects;
    projectsRoot.value = r.root;
    if (!projects.value.some((p) => p.path === tabProject.value)) {
      tabProject.value = active.value?.project && projects.value.some((p) => p.path === active.value?.project)
        ? active.value.project
        : (projects.value[0]?.path ?? "");
    }
  } catch {
    /* projects are optional: the chat keeps working without the list */
  }
}

// The tabs follow the conversation: opening a project's conversation shows that project.
watch(
  () => active.value?.project,
  (p) => {
    if (p && projects.value.some((x) => x.path === p)) tabProject.value = p;
  },
);

function startRename(c: { id: string; title: string }) {
  if (busy.value) return;
  renamingId.value = c.id;
  renameText.value = c.title;
}

async function commitRename() {
  const id = renamingId.value;
  if (!id) return;
  renamingId.value = "";
  const title = renameText.value.trim();
  const current = conversations.value.find((c) => c.id === id);
  if (!title || title === current?.title) return;
  try {
    const c = await api.renameConversation(id, title);
    upsert(c);
    if (active.value?.id === id) active.value = { ...active.value, title: c.title, updated: c.updated };
  } catch (e) {
    setError(e);
  }
}

function onPromoted(r: ProjectCreated) {
  promoting.value = false;
  if (r.conversation) {
    active.value = r.conversation;
    upsert(r.conversation);
  }
  tabProject.value = r.project.path;
  void loadProjects();
  say(`프로젝트 "${r.project.name}"을(를) 만들었습니다. 이 대화에는 이제 프로젝트 문서가 함께 전달됩니다.`);
}

async function saveHistory() {
  const conv = active.value;
  if (!conv || !canSave.value) return;
  clearError();
  try {
    const r = await api.saveConversation(conv.id, utcOffsetMinutes());
    say(`work-history에 저장했습니다: ${r.path}`);
    void loadProjects();
  } catch (e) {
    setError(e);
  }
}

async function leaveProject() {
  const conv = active.value;
  if (!conv?.project || busy.value) return;
  if (!window.confirm("이 대화를 프로젝트에서 뺄까요? 프로젝트 문서는 그대로 남습니다.")) return;
  try {
    const c = await api.setConversationProject(conv.id, "");
    active.value = c;
    upsert(c);
  } catch (e) {
    setError(e);
  }
}

function useDocument(f: ProjectFile) {
  if (refsFull.value || refs.value.some((r) => r.path === f.path)) {
    activeTab.value = "chat";
    return;
  }
  refs.value = [...refs.value, { path: f.path, title: f.title || projectLabel(f.path) }];
  activeTab.value = "chat";
}

async function openFromTab(id: string) {
  activeTab.value = "chat";
  await select(id);
}

onBeforeUnmount(() => {
  if (noticeTimer) clearTimeout(noticeTimer);
});

onMounted(async () => {
  void nextTick(resizeInput);
  try {
    aiEnabled.value = (await api.aiStatus()).enabled;
  } catch {
    aiEnabled.value = true; // let the send request report the real problem
  }
  await loadModels();
  void loadDiscovered(false); // not awaited: the conversation list must not wait for the provider
  try {
    void loadProjects();
    conversations.value = await api.listConversations();
    const saved = recall();
    const target = conversations.value.find((c) => c.id === saved) ?? conversations.value[0];
    if (target) await select(target.id);
  } catch (e) {
    setError(e);
  }
});
</script>

<template>
  <div class="workspace">
    <header class="workspace-header">
      <div>
        <div class="workspace-eyebrow">PROJECT WORKSPACE</div>
        <h1>AI Workspace</h1>
      </div>
      <div class="workspace-header-status">
        <span class="workspace-status-dot"></span>
        Knowledge workspace
      </div>
    </header>

    <div class="workspace-tabs">
      <button
        v-for="tab in tabs"
        :key="tab.id"
        class="workspace-tab"
        :class="{ active: activeTab === tab.id }"
        @click="activeTab = tab.id"
      >
        {{ tab.label }}
      </button>
    </div>

    <div class="workspace-layout">
      <aside class="workspace-conversations">
        <div class="workspace-section-heading">CONVERSATIONS</div>
        <button class="wsc-new" :disabled="busy" @click="newConversation">+ New conversation</button>
        <div v-if="conversations.length === 0" class="workspace-empty-list">
          <span class="workspace-empty-icon">✧</span>
          <p>No conversations yet</p>
          <span>Project discussions will appear here.</span>
        </div>
        <div v-else class="wsc-groups">
          <section v-for="g in groups" :key="g.key || '_none'" class="wsc-group">
            <div class="wsc-group-head" :title="g.key || ''">
              <span class="wsc-group-name">{{ g.key ? g.label : "프로젝트 없음" }}</span>
              <span v-if="g.missing" class="wsc-group-flag" title="Project folder not found">?</span>
            </div>
            <ul class="wsc-list">
              <li v-for="c in g.items" :key="c.id" class="wsc-item" :class="{ current: active?.id === c.id }">
                <input
                  v-if="renamingId === c.id"
                  v-model="renameText"
                  class="wsc-rename"
                  maxlength="120"
                  aria-label="Conversation title"
                  autofocus
                  @keydown.enter.prevent="commitRename"
                  @keydown.esc.prevent="renamingId = ''"
                  @blur="commitRename"
                />
                <button v-else class="wsc-item-main" :title="c.title" @click="select(c.id)" @dblclick="startRename(c)">
                  <span class="wsc-item-title">{{ c.title }}</span>
                  <span class="wsc-item-time">{{ formatTime(c.updated) }}</span>
                </button>
                <button v-if="renamingId !== c.id" class="wsc-item-del" title="Rename" aria-label="Rename conversation" @click="startRename(c)">
                  ✎
                </button>
                <button v-if="renamingId !== c.id" class="wsc-item-del" title="Delete" aria-label="Delete conversation" @click="removeConversation(c)">
                  ×
                </button>
              </li>
            </ul>
          </section>
        </div>
      </aside>

      <main class="workspace-main">
        <template v-if="activeTab === 'chat'">
          <div class="wsc-chat">
            <div v-if="active" class="wsc-convbar">
              <span class="wsc-convtitle" :title="active.title">{{ active.title }}</span>
              <span v-if="active.project" class="wsc-projchip" :title="active.project">
                {{ activeProject?.name ?? projectLabel(active.project) }}
              </span>
              <span class="wsc-spacer"></span>
              <button v-if="canPromote" type="button" class="wsc-link" @click="promoting = true">프로젝트로 승격</button>
              <button v-if="canSave" type="button" class="wsc-link" @click="saveHistory">work-history에 저장</button>
              <button v-if="active.project" type="button" class="wsc-link" :disabled="busy" @click="leaveProject">
                프로젝트에서 빼기
              </button>
            </div>
            <div v-if="notice" class="wsc-notice" role="status">{{ notice }}</div>
            <div class="wsc-modelbar">
              <label class="wsc-model-label" for="wsc-model">Model</label>
              <select
                id="wsc-model"
                class="wsc-model-select"
                :value="activeModelId"
                :disabled="busy || models.length === 0"
                @change="selectModel(($event.target as HTMLSelectElement).value)"
              >
                <optgroup label="Server default">
                  <option v-if="builtinModel" :value="builtinModel.id" :disabled="!builtinModel.available">
                    {{ builtinModel.name }} · {{ builtinModel.model || "not set" }}{{ builtinModel.available ? "" : " (not configured)" }}
                  </option>
                  <option v-for="d in discoveredOptions" :key="d.id" :value="d.id" :disabled="!builtinModel?.available">
                    {{ d.model }}
                  </option>
                </optgroup>
                <optgroup v-if="addedModels.length" label="Added models">
                  <option v-for="m in addedModels" :key="m.id" :value="m.id" :disabled="!m.available">
                    {{ m.name }} · {{ m.model || "not set" }}{{ m.available ? "" : " (not configured)" }}
                  </option>
                </optgroup>
              </select>
              <span v-if="activeModelName" class="wsc-model-active">Active: {{ activeModelName }}</span>
              <button
                v-if="builtinModel?.available"
                type="button"
                class="wsc-link"
                :disabled="busy || discoverBusy"
                title="Reload the model list from the server's AI provider"
                @click="loadDiscovered(true)"
              >
                {{ discoverBusy ? "Loading…" : "Refresh models" }}
              </button>
              <button type="button" class="wsc-link" @click="showAddModel = !showAddModel">
                {{ showAddModel ? "Cancel" : "+ Add model" }}
              </button>
              <button
                v-if="activeModel && !activeModel.builtin"
                type="button"
                class="wsc-link"
                :disabled="busy"
                @click="removeModel"
              >
                Remove
              </button>
            </div>
            <div v-if="discoverError" class="wsc-model-note" role="status">
              Could not load the provider's model list: {{ discoverError }}
            </div>
            <form v-if="showAddModel" class="wsc-addmodel" autocomplete="off" @submit.prevent="addModel">
              <input v-model="addForm.name" placeholder="Name (e.g. EXAONE)" maxlength="60" required />
              <input v-model="addForm.baseUrl" placeholder="Base URL (e.g. https://api.exaone.ai/v1)" required />
              <input v-model="addForm.model" placeholder="Model (e.g. k-exaone_v2.5)" required />
              <input
                v-model="addForm.apiKey"
                type="password"
                placeholder="API key (stored on the server, never shown again)"
                autocomplete="new-password"
              />
              <div class="wsc-addmodel-actions">
                <button type="submit" :disabled="addBusy">{{ addBusy ? "Adding…" : "Add model" }}</button>
                <span v-if="addError" class="wsc-addmodel-error" role="alert">{{ addError }}</span>
              </div>
            </form>
            <div ref="messagesEl" class="wsc-messages">
              <div v-if="!active || active.messages.length === 0" class="workspace-welcome">
                <div class="workspace-welcome-icon">✦</div>
                <h2>Think, build, and document.</h2>
                <p>
                  Your project knowledge and development history,
                  connected to an AI workspace.
                </p>
              </div>
              <div
                v-for="(m, i) in active?.messages ?? []"
                :key="i"
                class="wsc-msg"
                :class="m.role"
              >
                <div class="wsc-role">{{ messageMeta(m) }}</div>
                <!-- Replies are Markdown from a model: rendered and sanitized. Your own messages stay plain text. -->
                <div v-if="m.role === 'assistant'" class="wsc-body wsc-md" v-html="renderChatMarkdown(m.content)"></div>
                <div v-else class="wsc-body">{{ m.content }}</div>
                <div v-if="m.role === 'user' && m.files?.some((f) => f.image)" class="wsc-thumbs">
                  <template v-for="f in m.files" :key="f.id">
                    <a
                      v-if="f.image"
                      :href="f.url || api.conversationFileUrl(active!.id, f.id)"
                      target="_blank"
                      rel="noopener"
                      :title="f.name"
                    >
                      <img :src="f.url || api.conversationFileUrl(active!.id, f.id)" :alt="f.name" loading="lazy" />
                    </a>
                  </template>
                </div>
                <div v-if="m.role === 'user' && (m.refs?.length || m.files?.some((f) => !f.image))" class="wsc-refs">
                  <span v-for="f in m.files?.filter((x) => !x.image)" :key="f.id" class="wsc-ref file" :title="f.name">{{ f.name }}</span>
                  <span v-for="p in m.refs" :key="p" class="wsc-ref" :title="p">{{ docLabel(p) }}</span>
                </div>
              </div>
              <div v-if="busy" class="wsc-msg assistant">
                <div class="wsc-role">Assistant</div>
                <div class="wsc-body wsc-thinking" role="status">
                  <span class="wsc-thinking-line">
                    <span>Thinking… <span class="wsc-elapsed">{{ elapsedLabel }}</span></span>
                    <button type="button" class="wsc-stop" @click="stop">Stop</button>
                  </span>
                  <span v-if="waitHint" class="wsc-wait-hint">{{ waitHint }}</span>
                </div>
              </div>
            </div>

            <div v-if="error" class="wsc-error" :class="{ limit: errorCode === 'ai_limit' }" role="alert">
              <span>{{ error }}</span>
              <button v-if="canRetry && canChat" @click="send(true)">Retry</button>
            </div>
            <div v-if="!canChat" class="wsc-hint">
              The selected model is not available. Choose another model above, or configure AI in Settings.
            </div>

            <div class="wsc-compose">
              <div v-if="mention" class="wsc-picker" role="listbox" aria-label="Overview documents">
                <button
                  v-for="(d, i) in pickerItems"
                  :key="d.path"
                  type="button"
                  role="option"
                  class="wsc-pick"
                  :class="{ on: i === pickIndex }"
                  :aria-selected="i === pickIndex"
                  @mousedown.prevent
                  @click="chooseDoc(d)"
                >
                  <span class="wsc-pick-title">{{ d.title }}</span>
                  <span class="wsc-pick-path">{{ d.path }}</span>
                </button>
                <div v-if="docsError" class="wsc-pick-empty">Could not load documents: {{ docsError }}</div>
                <div v-else-if="pickerItems.length === 0" class="wsc-pick-empty">No matching documents</div>
                <div v-else-if="pickerMatches.length > pickerItems.length" class="wsc-pick-empty wsc-pick-more">
                  Showing {{ pickerItems.length }} of {{ pickerMatches.length }} documents. Keep typing to narrow the list.
                </div>
              </div>
              <form
                class="wsc-composer"
                :class="{ dragging }"
                @submit.prevent="send()"
                @dragover="onDragOver"
                @dragleave="dragging = false"
                @drop="onDrop"
              >
                <div v-if="refs.length || files.length" class="wsc-chips">
                  <span v-for="r in refs" :key="r.path" class="wsc-chip" :title="r.path">
                    {{ docLabel(r.path, r.title) }}
                    <button type="button" :aria-label="'Remove ' + r.title" @click="removeRef(r.path)">×</button>
                  </span>
                  <span
                    v-for="(f, i) in files"
                    :key="f.name + i"
                    class="wsc-chip file"
                    :title="f.name + ' · ' + formatBytes(f.size)"
                  >
                    <img v-if="f.image?.url" class="wsc-chip-img" :src="f.image.url" alt="" />
                    {{ f.name }} <small>{{ formatBytes(f.size) }}</small>
                    <button type="button" :aria-label="'Remove ' + f.name" @click="removeFile(i)">×</button>
                  </span>
                  <span v-if="refsFull" class="wsc-chip-note">Up to {{ MAX_REFS }} documents per message</span>
                  <span v-if="filesFull" class="wsc-chip-note">Up to {{ MAX_FILES }} files per message</span>
                </div>
                <textarea
                  ref="textareaEl"
                  v-model="input"
                  rows="3"
                  placeholder="Ask about your project…  Type @ for a document, or drop or paste a file or screenshot."
                  :disabled="busy || !canChat"
                  @keydown="onKeydown"
                  @input="updateMention"
                  @click="updateMention"
                  @keyup.left="updateMention"
                  @keyup.right="updateMention"
                  @blur="closePicker"
                  @paste="onPaste"
                ></textarea>
                <div class="wsc-toolbar">
                  <button
                    type="button"
                    class="wsc-tool wsc-attach"
                    title="Attach an Overview document"
                    :disabled="busy || !canChat || refsFull"
                    @click="startMention"
                  >
                    @ Document
                  </button>
                  <button
                    type="button"
                    class="wsc-tool wsc-filebtn"
                    title="Attach a text file or a picture"
                    :disabled="busy || !canChat || filesFull"
                    @click="pickFiles"
                  >
                    Attach file
                  </button>
                  <input ref="fileInput" type="file" multiple hidden :accept="FILE_ACCEPT" @change="onPickFiles" />
                  <span class="wsc-spacer"></span>
                  <button type="submit" class="wsc-send" :disabled="busy || !canChat || !input.trim()">Send</button>
                </div>
                <div v-if="dragging" class="wsc-toolnote">Drop to attach</div>
                <div v-else-if="attachError" class="wsc-toolnote error" role="alert">{{ attachError }}</div>
                <div v-else-if="files.length && !input.trim()" class="wsc-toolnote">
                  Write a message to send with the files.
                </div>
              </form>
            </div>
            <div class="wsc-hint">
              Enter to send · Shift+Enter for a new line · @ for a document · drop or paste a file or screenshot
            </div>
          </div>
        </template>

        <ProjectKnowledge
          v-else-if="activeTab === 'knowledge'"
          :projects="projects"
          :selected="tabProject"
          @select="tabProject = $event"
          @reference="useDocument"
        />

        <ProjectAgent
          v-else-if="activeTab === 'agent'"
          :projects="projects"
          :selected="tabProject"
          @select="tabProject = $event"
        />

        <ProjectHistory
          v-else
          :conversations="conversations"
          :projects="projects"
          :selected="tabProject"
          @select="tabProject = $event"
          @open="openFromTab"
        />
      </main>

      <aside class="workspace-context">
        <div class="workspace-section-heading">PROJECT CONTEXT</div>
        <section class="workspace-context-card">
          <div class="workspace-context-title">Project</div>
          <template v-if="active?.project">
            <p>{{ activeProject?.name ?? projectLabel(active.project) }}</p>
            <span>{{ activeProject?.type ?? "" }} {{ activeProject?.status ?? "" }}</span>
          </template>
          <template v-else>
            <p>속한 프로젝트 없음</p>
            <span>승격하면 프로젝트 문서가 대화에 함께 전달됩니다.</span>
          </template>
        </section>
        <section class="workspace-context-card">
          <div class="workspace-context-title">Knowledge Base</div>
          <p>{{ activeProject ? activeProject.files.length - activeProject.history + " documents" : "Markdown notes" }}</p>
          <span>{{ activeProject ? "PROJECT · CURRENT-STATE · HANDOFF" : "@로 문서를 참조할 수 있습니다." }}</span>
        </section>
        <section class="workspace-context-card">
          <div class="workspace-context-title">Development</div>
          <p>{{ activeProject ? activeProject.history + " saved conversations" : "Project history" }}</p>
          <span>{{ activeProject ? "work-history" : "저장하면 여기에 쌓입니다." }}</span>
        </section>
        <section class="workspace-context-card">
          <div class="workspace-context-title">Agent Status</div>
          <p>Execution environment</p>
          <span>Briefing only · execution planned</span>
        </section>
      </aside>
    </div>
    <ProjectPromote
      v-if="promoting && active"
      :conversation="active"
      :model="activeModelName"
      :root="projectsRoot"
      @close="promoting = false"
      @created="onPromoted"
    />
  </div>
</template>

<style scoped>
.wsc-new {
  width: 100%;
  margin: 8px 0;
  padding: 7px 10px;
  border: 1px solid var(--border-strong);
  border-radius: 8px;
  background: transparent;
  color: var(--text);
  font-size: var(--text-sm);
  cursor: pointer;
}
.wsc-new:hover:not(:disabled) {
  background: var(--bg-hover);
}
.wsc-groups {
  display: flex;
  flex-direction: column;
  gap: 10px;
}
.wsc-group-head {
  display: flex;
  align-items: center;
  gap: 6px;
  padding: 2px 10px;
  color: var(--text-faint);
  font-size: var(--text-xs);
  letter-spacing: 0.03em;
}
.wsc-group-name {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.wsc-group-flag {
  color: #c0392b;
}
.wsc-rename {
  flex: 1;
  min-width: 0;
  margin: 3px 6px;
  padding: 5px 8px;
  border: 1px solid var(--accent);
  border-radius: 6px;
  background: transparent;
  color: var(--text);
  font: inherit;
  font-size: var(--text-sm);
}
.wsc-convbar {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 2px 2px 8px;
}
.wsc-convtitle {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-weight: 600;
}
.wsc-projchip {
  flex: none;
  padding: 1px 9px;
  border: 1px solid var(--accent);
  border-radius: 999px;
  color: var(--accent);
  font-size: var(--text-xs);
}
.wsc-notice {
  margin: 0 2px 8px;
  padding: 6px 10px;
  border-radius: 8px;
  background: var(--accent-soft);
  font-size: var(--text-sm);
}
.wsc-thumbs {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  justify-content: flex-end;
}
.wsc-thumbs img {
  display: block;
  max-width: 220px;
  max-height: 160px;
  border: 1px solid var(--border-strong);
  border-radius: 8px;
  object-fit: contain;
  background: color-mix(in srgb, var(--text) 5%, transparent);
}
.wsc-chip-img {
  width: 22px;
  height: 22px;
  margin-right: 4px;
  border-radius: 4px;
  object-fit: cover;
  vertical-align: middle;
}
.wsc-list {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
}
.wsc-item {
  display: flex;
  align-items: center;
  border-radius: 8px;
}
.wsc-item:hover {
  background: var(--bg-hover);
}
.wsc-item.current {
  background: var(--accent-soft);
}
.wsc-item-main {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
  padding: 7px 10px;
  border: 0;
  background: transparent;
  color: var(--text);
  text-align: left;
  cursor: pointer;
}
.wsc-item-title {
  font-size: var(--text-sm);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.wsc-item-time {
  font-size: var(--text-xs);
  color: var(--text-faint);
}
.wsc-item-del {
  border: 0;
  background: transparent;
  color: var(--text-faint);
  font-size: 16px;
  padding: 4px 8px;
  cursor: pointer;
  visibility: hidden;
}
.wsc-item:hover .wsc-item-del,
.wsc-item.current .wsc-item-del {
  visibility: visible;
}
.wsc-item-del:hover {
  color: var(--text);
}

.wsc-chat {
  display: flex;
  flex-direction: column;
  height: 100%;
  min-height: 420px;
  min-width: 0;
}
.wsc-messages {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  display: flex;
  flex-direction: column;
  gap: 14px;
  padding: 4px 2px 12px;
}
.wsc-msg {
  display: flex;
  flex-direction: column;
  gap: 3px;
  max-width: 85%;
}
.wsc-msg.user {
  align-self: flex-end;
}
.wsc-role {
  font-size: var(--text-xs);
  color: var(--text-faint);
}
.wsc-msg.user .wsc-role {
  text-align: right;
}
.wsc-body {
  padding: 9px 12px;
  border-radius: 10px;
  border: 1px solid var(--border-strong);
  font-size: var(--text-sm);
  line-height: 1.55;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  color: var(--text);
}
.wsc-msg.user .wsc-body {
  background: var(--accent-soft);
}
.wsc-body.wsc-md {
  white-space: normal;
}
.wsc-md > :deep(:first-child) {
  margin-top: 0;
}
.wsc-md > :deep(:last-child) {
  margin-bottom: 0;
}
.wsc-md :deep(p),
.wsc-md :deep(ul),
.wsc-md :deep(ol),
.wsc-md :deep(pre),
.wsc-md :deep(table),
.wsc-md :deep(blockquote) {
  margin: 0 0 0.7em;
}
.wsc-md :deep(h1),
.wsc-md :deep(h2),
.wsc-md :deep(h3),
.wsc-md :deep(h4),
.wsc-md :deep(h5),
.wsc-md :deep(h6) {
  margin: 0.9em 0 0.4em;
  line-height: 1.3;
  font-weight: 600;
}
.wsc-md :deep(h1) {
  font-size: 1.25em;
}
.wsc-md :deep(h2) {
  font-size: 1.15em;
}
.wsc-md :deep(h3),
.wsc-md :deep(h4),
.wsc-md :deep(h5),
.wsc-md :deep(h6) {
  font-size: 1.05em;
}
.wsc-md :deep(ul),
.wsc-md :deep(ol) {
  padding-left: 1.5em;
}
.wsc-md :deep(li > ul),
.wsc-md :deep(li > ol) {
  margin: 0.2em 0 0.2em;
}
.wsc-md :deep(code) {
  padding: 0.1em 0.35em;
  border-radius: 4px;
  background: color-mix(in srgb, var(--text) 10%, transparent);
  font-size: 0.92em;
}
.wsc-md :deep(pre) {
  padding: 9px 11px;
  border: 1px solid var(--border-strong);
  border-radius: 8px;
  background: color-mix(in srgb, var(--text) 6%, transparent);
  overflow-x: auto;
  white-space: pre;
}
.wsc-md :deep(pre code) {
  padding: 0;
  background: none;
  font-size: 0.9em;
}
.wsc-md :deep(blockquote) {
  padding-left: 10px;
  border-left: 3px solid var(--border-strong);
  color: var(--text-muted);
}
.wsc-md :deep(table) {
  display: block;
  max-width: 100%;
  overflow-x: auto;
  border-collapse: collapse;
}
.wsc-md :deep(th),
.wsc-md :deep(td) {
  padding: 4px 9px;
  border: 1px solid var(--border-strong);
  text-align: left;
}
.wsc-md :deep(hr) {
  margin: 0.9em 0;
  border: 0;
  border-top: 1px solid var(--border-strong);
}
.wsc-md :deep(a) {
  color: var(--accent);
  text-decoration: underline;
}
.wsc-thinking {
  color: var(--text-muted);
}
.wsc-thinking-line {
  display: flex;
  align-items: center;
  gap: 10px;
}
.wsc-elapsed {
  font-variant-numeric: tabular-nums;
}
.wsc-wait-hint {
  display: block;
  margin-top: 4px;
  font-size: var(--text-sm);
}
.wsc-stop {
  padding: 2px 10px;
  border: 1px solid var(--border-strong);
  border-radius: 6px;
  background: transparent;
  color: var(--text);
  font-size: var(--text-sm);
  cursor: pointer;
}
.wsc-error {
  display: flex;
  align-items: center;
  gap: 10px;
  margin: 4px 0;
  padding: 7px 10px;
  border: 1px solid var(--border-strong);
  border-radius: 8px;
  font-size: var(--text-sm);
  color: var(--text);
}
.wsc-error button {
  margin-left: auto;
  padding: 3px 10px;
  border: 1px solid var(--border-strong);
  border-radius: 6px;
  background: transparent;
  color: var(--text);
  cursor: pointer;
}
.wsc-composer {
  display: flex;
  flex-direction: column;
  gap: 4px;
  margin-top: 6px;
  padding: 8px 10px;
  border: 1px solid var(--border-strong);
  border-radius: 12px;
}
.wsc-composer:focus-within {
  border-color: var(--accent);
}
.wsc-composer.dragging {
  border-style: dashed;
  border-color: var(--accent);
  background: var(--accent-soft);
}
.wsc-composer textarea {
  resize: none;
  min-height: 64px;
  max-height: 260px;
  padding: 4px 2px;
  border: 0;
  outline: 0;
  background: transparent;
  color: var(--text);
  font: inherit;
  font-size: var(--text-sm);
  line-height: 1.55;
}
.wsc-composer textarea:focus,
.wsc-composer textarea:focus-visible {
  border: 0;
  outline: 0;
  box-shadow: none; /* the card shows the focus */
}
.wsc-toolbar {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px;
}
.wsc-spacer {
  flex: 1;
}
.wsc-toolnote {
  font-size: var(--text-xs);
  color: var(--text-faint);
}
.wsc-toolnote.error {
  color: var(--text);
}
.wsc-composer .wsc-tool {
  padding: 4px 10px;
  border: 1px solid var(--border-strong);
  border-radius: 8px;
  background: transparent;
  color: var(--text-muted);
  font-size: var(--text-sm);
  cursor: pointer;
}
.wsc-composer .wsc-tool:hover:not(:disabled) {
  background: var(--bg-hover);
  color: var(--text);
}
.wsc-composer .wsc-send {
  padding: 6px 18px;
  border: 1px solid var(--border-strong);
  border-radius: 8px;
  background: var(--accent-soft);
  color: var(--text);
  cursor: pointer;
}
.wsc-composer button:disabled,
.wsc-new:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}
.wsc-modelbar {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  padding: 0 2px 10px;
  font-size: var(--text-sm);
}
.wsc-model-label {
  color: var(--text-faint);
  font-size: var(--text-xs);
}
.wsc-model-select {
  max-width: 100%;
  padding: 5px 8px;
  border: 1px solid var(--border-strong);
  border-radius: 8px;
  background: transparent;
  color: var(--text);
  font: inherit;
}
.wsc-model-select option {
  background: var(--bg);
  color: var(--text);
}
.wsc-model-note {
  margin: 0 0 8px;
  font-size: 12px;
  color: var(--text-muted);
  opacity: 0.8;
}

.wsc-model-active {
  color: var(--text-muted);
  font-size: var(--text-xs);
}
.wsc-link {
  border: 0;
  background: transparent;
  color: var(--text-muted);
  font: inherit;
  font-size: var(--text-xs);
  cursor: pointer;
  padding: 2px 4px;
}
.wsc-link:hover:not(:disabled) {
  color: var(--text);
  text-decoration: underline;
}
.wsc-addmodel {
  display: flex;
  flex-direction: column;
  gap: 6px;
  margin: 0 2px 10px;
  padding: 10px;
  border: 1px solid var(--border-strong);
  border-radius: 10px;
}
.wsc-addmodel input {
  padding: 7px 10px;
  border: 1px solid var(--border-strong);
  border-radius: 8px;
  background: transparent;
  color: var(--text);
  font: inherit;
  font-size: var(--text-sm);
}
.wsc-addmodel-actions {
  display: flex;
  align-items: center;
  gap: 10px;
}
.wsc-addmodel-actions button {
  padding: 6px 14px;
  border: 1px solid var(--border-strong);
  border-radius: 8px;
  background: var(--accent-soft);
  color: var(--text);
  cursor: pointer;
}
.wsc-addmodel-actions button:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}
.wsc-addmodel-error {
  font-size: var(--text-xs);
  color: var(--text);
}
.wsc-error.limit {
  border-left: 3px solid var(--text-muted);
}
.wsc-compose {
  position: relative;
}
.wsc-picker {
  position: absolute;
  left: 0;
  right: 0;
  bottom: 100%;
  z-index: 5;
  display: flex;
  flex-direction: column;
  max-height: 260px;
  margin-bottom: 4px;
  overflow-y: auto;
  border: 1px solid var(--border-strong);
  border-radius: 10px;
  background: var(--bg-panel);
  box-shadow: 0 6px 20px rgba(0, 0, 0, 0.35);
}
.wsc-pick {
  display: flex;
  flex-direction: column;
  gap: 1px;
  padding: 7px 12px;
  border: 0;
  background: transparent;
  color: var(--text);
  text-align: left;
  cursor: pointer;
}
.wsc-pick.on,
.wsc-pick:hover {
  background: var(--accent-soft);
}
.wsc-pick-title {
  font-size: var(--text-sm);
}
.wsc-pick-path {
  font-size: var(--text-xs);
  color: var(--text-faint);
}
.wsc-pick-empty {
  padding: 9px 12px;
  font-size: var(--text-sm);
  color: var(--text-muted);
}
.wsc-chips {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px;
}
.wsc-chip.file,
.wsc-ref.file {
  border-style: dashed;
}
.wsc-chip small {
  color: var(--text-faint);
}
.wsc-chip,
.wsc-ref {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  max-width: 260px;
  padding: 2px 8px;
  overflow: hidden;
  border: 1px solid var(--border-strong);
  border-radius: 999px;
  background: var(--accent-soft);
  font-size: var(--text-xs);
  color: var(--text);
  text-overflow: ellipsis;
  white-space: nowrap;
}
.wsc-chip button {
  padding: 0 2px;
  border: 0;
  background: transparent;
  color: var(--text-muted);
  font-size: var(--text-sm);
  line-height: 1;
  cursor: pointer;
}
.wsc-chip-note {
  font-size: var(--text-xs);
  color: var(--text-faint);
}
.wsc-refs {
  display: flex;
  flex-wrap: wrap;
  justify-content: flex-end;
  gap: 6px;
}
.wsc-hint {
  margin-top: 6px;
  font-size: var(--text-xs);
  color: var(--text-faint);
}
</style>
