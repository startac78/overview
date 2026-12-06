<script setup lang="ts">
import { computed, nextTick, onMounted, ref } from "vue";
import { api } from "../api";
import type { Conversation, ConversationSummary } from "../api";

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

const canRetry = computed(() => {
  const msgs = active.value?.messages ?? [];
  return !busy.value && msgs.length > 0 && msgs[msgs.length - 1].role === "user";
});

function errMessage(e: unknown): string {
  return e instanceof Error ? e.message : String(e);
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
  error.value = "";
  try {
    active.value = await api.getConversation(id);
    remember(id);
    await scrollToEnd();
  } catch (e) {
    error.value = errMessage(e);
  }
}

async function newConversation() {
  if (busy.value) return;
  error.value = "";
  try {
    const c = await api.createConversation();
    upsert(c);
    active.value = c;
    remember(c.id);
    input.value = "";
  } catch (e) {
    error.value = errMessage(e);
  }
}

async function removeConversation(c: ConversationSummary) {
  if (busy.value) return;
  if (!window.confirm(`Delete "${c.title}"?`)) return;
  error.value = "";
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
    error.value = errMessage(e);
  }
}

// send posts the typed message. With retry=true it asks the server to produce
// the reply to a trailing user message that was saved before an AI failure.
async function send(retry = false) {
  if (busy.value || !aiEnabled.value) return;
  const text = retry ? "" : input.value.trim();
  if (!retry && !text) return;

  busy.value = true;
  error.value = "";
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
      conv.messages.push({ role: "user", content: text, at: new Date().toISOString() });
      input.value = "";
      await scrollToEnd();
    }
    const res = await api.sendConversationMessage(conv.id, text);
    active.value = res.conversation;
    upsert(res.conversation);
  } catch (e) {
    error.value = errMessage(e);
    // The server saves the user message before calling the AI, so reload to
    // show what was actually stored; restore the draft if it was not.
    const id = active.value?.id;
    if (id) {
      try {
        const stored = await api.getConversation(id);
        active.value = stored;
        upsert(stored);
        if (!retry && stored.messages.length <= before) input.value = text;
      } catch {
        if (!retry) input.value = text;
      }
    } else if (!retry) {
      input.value = text;
    }
  } finally {
    busy.value = false;
    await scrollToEnd();
  }
}

function onEnter(e: KeyboardEvent) {
  if (e.isComposing) return; // keep Korean/Japanese IME composition intact
  e.preventDefault();
  void send();
}

onMounted(async () => {
  try {
    aiEnabled.value = (await api.aiStatus()).enabled;
  } catch {
    aiEnabled.value = true; // let the send request report the real problem
  }
  try {
    conversations.value = await api.listConversations();
    const saved = recall();
    const target = conversations.value.find((c) => c.id === saved) ?? conversations.value[0];
    if (target) await select(target.id);
  } catch (e) {
    error.value = errMessage(e);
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
        <ul v-else class="wsc-list">
          <li v-for="c in conversations" :key="c.id" class="wsc-item" :class="{ current: active?.id === c.id }">
            <button class="wsc-item-main" :title="c.title" @click="select(c.id)">
              <span class="wsc-item-title">{{ c.title }}</span>
              <span class="wsc-item-time">{{ formatTime(c.updated) }}</span>
            </button>
            <button class="wsc-item-del" title="Delete" aria-label="Delete conversation" @click="removeConversation(c)">
              ×
            </button>
          </li>
        </ul>
      </aside>

      <main class="workspace-main">
        <template v-if="activeTab === 'chat'">
          <div class="wsc-chat">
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
                <div class="wsc-role">{{ m.role === "user" ? "You" : "Assistant" }}</div>
                <div class="wsc-body">{{ m.content }}</div>
              </div>
              <div v-if="busy" class="wsc-msg assistant">
                <div class="wsc-role">Assistant</div>
                <div class="wsc-body wsc-thinking">Thinking…</div>
              </div>
            </div>

            <div v-if="error" class="wsc-error" role="alert">
              <span>{{ error }}</span>
              <button v-if="canRetry && aiEnabled" @click="send(true)">Retry</button>
            </div>
            <div v-if="!aiEnabled" class="wsc-hint">
              AI is not configured. Set it up in Settings to chat.
            </div>

            <form class="wsc-composer" @submit.prevent="send()">
              <textarea
                v-model="input"
                rows="2"
                placeholder="Start a conversation about your project…"
                :disabled="busy || !aiEnabled"
                @keydown.enter.exact="onEnter"
              ></textarea>
              <button type="submit" :disabled="busy || !aiEnabled || !input.trim()">Send</button>
            </form>
            <div class="wsc-hint">Enter to send · Shift+Enter for a new line · saved as Markdown</div>
          </div>
        </template>

        <div v-else-if="activeTab === 'knowledge'" class="workspace-placeholder">
          <h2>Knowledge</h2>
          <p>Search and reference your Markdown knowledge base.</p>
          <span>Knowledge integration is planned for the next phase.</span>
        </div>

        <div v-else-if="activeTab === 'agent'" class="workspace-placeholder">
          <h2>Agent</h2>
          <p>Plan and execute scoped development tasks.</p>
          <span>Agent integration is planned for a later phase.</span>
        </div>

        <div v-else class="workspace-placeholder">
          <h2>History</h2>
          <p>Review conversations and project development history.</p>
          <span>History integration is planned for a later phase.</span>
        </div>
      </main>

      <aside class="workspace-context">
        <div class="workspace-section-heading">PROJECT CONTEXT</div>
        <section class="workspace-context-card">
          <div class="workspace-context-title">Knowledge Base</div>
          <p>Markdown notes</p>
          <span>Not connected yet</span>
        </section>
        <section class="workspace-context-card">
          <div class="workspace-context-title">Development</div>
          <p>Project history</p>
          <span>Not connected yet</span>
        </section>
        <section class="workspace-context-card">
          <div class="workspace-context-title">Agent Status</div>
          <p>Execution environment</p>
          <span>Not connected yet</span>
        </section>
      </aside>
    </div>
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
.wsc-thinking {
  color: var(--text-muted);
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
  gap: 8px;
  align-items: flex-end;
  margin-top: 6px;
}
.wsc-composer textarea {
  flex: 1;
  resize: vertical;
  min-height: 44px;
  max-height: 240px;
  padding: 9px 12px;
  border: 1px solid var(--border-strong);
  border-radius: 10px;
  background: transparent;
  color: var(--text);
  font: inherit;
  font-size: var(--text-sm);
}
.wsc-composer button {
  padding: 9px 16px;
  border: 1px solid var(--border-strong);
  border-radius: 10px;
  background: var(--accent-soft);
  color: var(--text);
  cursor: pointer;
}
.wsc-composer button:disabled,
.wsc-new:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}
.wsc-hint {
  margin-top: 6px;
  font-size: var(--text-xs);
  color: var(--text-faint);
}
</style>
