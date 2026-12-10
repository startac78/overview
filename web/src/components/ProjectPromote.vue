<script setup lang="ts">
import { computed, ref } from "vue";
import { api } from "../api";
import type { Conversation, ProjectCreated, ProjectPreview, ProjectType } from "../api";
import { utcOffsetMinutes } from "../workspace/projects";

// Turns a conversation into a project: a folder of Markdown documents in the
// vault. The person fills in (or asks a model to draft) the starting text,
// looks at exactly what will be written, then creates it. Nothing is written
// before that last button, and an existing project is never overwritten.
const props = defineProps<{
  conversation: Conversation;
  model: string;
  root: string;
}>();
const emit = defineEmits<{ close: []; created: [result: ProjectCreated] }>();

const types: { id: ProjectType; label: string; hint: string }[] = [
  { id: "general", label: "일반", hint: "목적·범위·현재 상태" },
  { id: "system", label: "시스템", hint: "구조도(Mermaid)·ER·네트워크 구조" },
  { id: "study", label: "학습", hint: "개념·수식(KaTeX)·정리" },
  { id: "investment", label: "투자", hint: "출처·가정·검증 상태 표" },
];

const form = ref({
  name: props.conversation.title === "New conversation" ? "" : props.conversation.title,
  type: "general" as ProjectType,
  root: props.root,
  purpose: "",
  done: "",
  doing: "",
  next: "",
  questions: "",
  saveConversation: true,
});
const busy = ref(false);
const drafting = ref(false);
const error = ref("");
const note = ref("");
const preview = ref<ProjectPreview | null>(null);
const previewTab = ref(0);
let draftController: AbortController | undefined;

const hasMessages = computed(() => props.conversation.messages.length > 0);
const canSubmit = computed(() => form.value.name.trim() !== "" && !busy.value && !drafting.value);

function input() {
  const f = form.value;
  return {
    name: f.name.trim(),
    type: f.type,
    root: f.root.trim() || undefined,
    purpose: f.purpose.trim() || undefined,
    done: f.done.trim() || undefined,
    doing: f.doing.trim() || undefined,
    next: f.next.trim() || undefined,
    questions: f.questions.trim() || undefined,
    conversationId: props.conversation.id,
    saveConversation: f.saveConversation && hasMessages.value,
    utcOffsetMinutes: utcOffsetMinutes(),
  };
}

function message(e: unknown): string {
  return e instanceof Error ? e.message : String(e);
}

async function draft() {
  if (drafting.value || busy.value) return;
  drafting.value = true;
  error.value = "";
  note.value = "";
  draftController = new AbortController();
  try {
    const d = await api.draftProject(props.conversation.id, props.model, draftController.signal);
    const f = form.value;
    // A field the person already wrote is kept; the draft only fills gaps.
    if (!f.name.trim()) f.name = d.name;
    if (!f.purpose.trim()) f.purpose = d.purpose;
    if (!f.done.trim()) f.done = d.done;
    if (!f.doing.trim()) f.doing = d.doing;
    if (!f.next.trim()) f.next = d.next;
    if (!f.questions.trim()) f.questions = d.questions;
    preview.value = null;
    note.value = `${d.model}이(가) 초안을 작성했습니다. 내용을 확인하고 고쳐 쓰세요.`;
  } catch (e) {
    if (!(e instanceof DOMException && e.name === "AbortError")) error.value = message(e);
  } finally {
    drafting.value = false;
    draftController = undefined;
  }
}

async function showPreview() {
  if (!canSubmit.value) return;
  busy.value = true;
  error.value = "";
  note.value = "";
  try {
    preview.value = await api.previewProject(input());
    previewTab.value = 0;
  } catch (e) {
    error.value = message(e);
  } finally {
    busy.value = false;
  }
}

async function create() {
  if (!canSubmit.value) return;
  busy.value = true;
  error.value = "";
  try {
    emit("created", await api.createProject(input()));
  } catch (e) {
    error.value = message(e);
  } finally {
    busy.value = false;
  }
}

function close() {
  draftController?.abort();
  emit("close");
}

// Any change after a preview makes that preview stale.
function edited() {
  preview.value = null;
}
</script>

<template>
  <div class="pp-backdrop" @mousedown.self="close" @keydown.esc="close">
    <div class="pp" role="dialog" aria-modal="true" aria-labelledby="pp-title">
      <header class="pp-head">
        <h2 id="pp-title">프로젝트로 승격</h2>
        <button type="button" class="pp-x" aria-label="Close" @click="close">×</button>
      </header>

      <div class="pp-body">
        <p class="pp-lead">
          이 대화를 프로젝트 폴더로 만듭니다. 이후 이 프로젝트에 속한 대화에는 PROJECT·CURRENT-STATE·HANDOFF 문서가 자동으로 모델에 전달됩니다.
        </p>

        <label class="pp-field">
          <span>프로젝트 이름</span>
          <input v-model="form.name" maxlength="80" placeholder="예: 노후 투자 리서치" @input="edited" />
        </label>

        <div class="pp-field">
          <span>유형</span>
          <div class="pp-types">
            <label v-for="t in types" :key="t.id" class="pp-type" :class="{ on: form.type === t.id }">
              <input v-model="form.type" type="radio" name="pp-type" :value="t.id" @change="edited" />
              <strong>{{ t.label }}</strong>
              <small>{{ t.hint }}</small>
            </label>
          </div>
        </div>

        <label class="pp-field">
          <span>저장 위치 (Overview 폴더)</span>
          <input v-model="form.root" @input="edited" />
        </label>

        <div class="pp-draftbar">
          <button type="button" class="pp-btn" :disabled="drafting || busy || !hasMessages" @click="draft">
            {{ drafting ? "작성 중…" : "AI로 초안 작성" }}
          </button>
          <span class="pp-small">대화 내용으로 아래 칸을 채웁니다. 이미 쓴 칸은 바꾸지 않습니다. ({{ model || "기본 모델" }})</span>
        </div>

        <label class="pp-field">
          <span>목적</span>
          <textarea v-model="form.purpose" rows="2" @input="edited"></textarea>
        </label>
        <div class="pp-grid">
          <label class="pp-field">
            <span>완료한 것</span>
            <textarea v-model="form.done" rows="3" placeholder="한 줄에 하나" @input="edited"></textarea>
          </label>
          <label class="pp-field">
            <span>진행 중</span>
            <textarea v-model="form.doing" rows="3" placeholder="한 줄에 하나" @input="edited"></textarea>
          </label>
          <label class="pp-field">
            <span>다음 할 일</span>
            <textarea v-model="form.next" rows="3" placeholder="한 줄에 하나" @input="edited"></textarea>
          </label>
          <label class="pp-field">
            <span>열린 질문</span>
            <textarea v-model="form.questions" rows="3" placeholder="한 줄에 하나" @input="edited"></textarea>
          </label>
        </div>

        <label class="pp-check">
          <input v-model="form.saveConversation" type="checkbox" :disabled="!hasMessages" @change="edited" />
          이 대화도 work-history에 저장 (첨부와 참조 문서의 내용은 복사하지 않음)
        </label>

        <div v-if="preview" class="pp-preview">
          <div class="pp-small">
            만들어질 문서 {{ preview.files.length }}개 — <code>{{ preview.project }}/</code>
          </div>
          <div class="pp-tabs" role="tablist">
            <button
              v-for="(f, i) in preview.files"
              :key="f.path"
              type="button"
              role="tab"
              :aria-selected="i === previewTab"
              :class="{ on: i === previewTab }"
              @click="previewTab = i"
            >
              {{ f.path }}
            </button>
          </div>
          <pre class="pp-code">{{ preview.files[previewTab]?.body }}</pre>
        </div>

        <div v-if="error" class="pp-error" role="alert">{{ error }}</div>
        <div v-else-if="note" class="pp-note" role="status">{{ note }}</div>
      </div>

      <footer class="pp-foot">
        <button type="button" class="pp-btn" @click="close">취소</button>
        <span class="pp-spacer"></span>
        <button type="button" class="pp-btn" :disabled="!canSubmit" @click="showPreview">
          {{ preview ? "미리보기 새로고침" : "미리보기" }}
        </button>
        <button type="button" class="pp-btn primary" :disabled="!canSubmit" @click="create">
          {{ busy ? "처리 중…" : "프로젝트 만들기" }}
        </button>
      </footer>
    </div>
  </div>
</template>

<style scoped>
.pp-backdrop {
  position: fixed;
  inset: 0;
  z-index: 50;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 16px;
  background: rgba(0, 0, 0, 0.45);
}
.pp {
  display: flex;
  flex-direction: column;
  width: min(760px, 100%);
  max-height: 92vh;
  border: 1px solid var(--border-strong);
  border-radius: 12px;
  background: var(--bg, #fff);
  color: var(--text);
}
.pp-head,
.pp-foot {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 12px 16px;
}
.pp-head {
  border-bottom: 1px solid var(--border-strong);
}
.pp-foot {
  border-top: 1px solid var(--border-strong);
}
.pp-head h2 {
  margin: 0;
  font-size: 1.05rem;
}
.pp-x {
  margin-left: auto;
  border: 0;
  background: transparent;
  color: var(--text-muted);
  font-size: 20px;
  cursor: pointer;
}
.pp-spacer {
  flex: 1;
}
.pp-body {
  display: flex;
  flex-direction: column;
  gap: 12px;
  padding: 14px 16px;
  overflow-y: auto;
}
.pp-lead {
  margin: 0;
  color: var(--text-muted);
  font-size: var(--text-sm);
}
.pp-field {
  display: flex;
  flex-direction: column;
  gap: 4px;
  font-size: var(--text-sm);
}
.pp-field > span {
  color: var(--text-muted);
  font-size: var(--text-xs);
}
.pp-field input,
.pp-field textarea {
  padding: 7px 9px;
  border: 1px solid var(--border-strong);
  border-radius: 8px;
  background: transparent;
  color: var(--text);
  font: inherit;
  resize: vertical;
}
.pp-grid {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 10px;
}
@media (max-width: 640px) {
  .pp-grid {
    grid-template-columns: 1fr;
  }
}
.pp-types {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(150px, 1fr));
  gap: 8px;
}
.pp-type {
  display: flex;
  flex-direction: column;
  gap: 2px;
  padding: 8px 10px;
  border: 1px solid var(--border-strong);
  border-radius: 8px;
  cursor: pointer;
}
.pp-type.on {
  background: var(--accent-soft);
  border-color: var(--accent);
}
.pp-type input {
  position: absolute;
  opacity: 0;
  pointer-events: none;
}
.pp-type small,
.pp-small {
  color: var(--text-faint);
  font-size: var(--text-xs);
}
.pp-draftbar {
  display: flex;
  align-items: center;
  gap: 10px;
  flex-wrap: wrap;
}
.pp-check {
  display: flex;
  gap: 8px;
  align-items: center;
  font-size: var(--text-sm);
}
.pp-btn {
  padding: 6px 12px;
  border: 1px solid var(--border-strong);
  border-radius: 8px;
  background: transparent;
  color: var(--text);
  font-size: var(--text-sm);
  cursor: pointer;
}
.pp-btn.primary {
  background: var(--accent);
  border-color: var(--accent);
  color: #fff;
}
.pp-btn:disabled {
  opacity: 0.5;
  cursor: default;
}
.pp-preview {
  display: flex;
  flex-direction: column;
  gap: 6px;
}
.pp-tabs {
  display: flex;
  gap: 4px;
  flex-wrap: wrap;
}
.pp-tabs button {
  padding: 3px 9px;
  border: 1px solid var(--border-strong);
  border-radius: 6px;
  background: transparent;
  color: var(--text-muted);
  font-size: var(--text-xs);
  cursor: pointer;
}
.pp-tabs button.on {
  background: var(--accent-soft);
  color: var(--text);
}
.pp-code {
  max-height: 260px;
  margin: 0;
  padding: 9px 11px;
  border: 1px solid var(--border-strong);
  border-radius: 8px;
  overflow: auto;
  font-size: 0.8rem;
  white-space: pre-wrap;
}
.pp-error {
  padding: 8px 10px;
  border: 1px solid #c0392b;
  border-radius: 8px;
  color: #c0392b;
  font-size: var(--text-sm);
}
.pp-note {
  color: var(--text-muted);
  font-size: var(--text-sm);
}
</style>
