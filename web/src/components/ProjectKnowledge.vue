<script setup lang="ts">
import { computed, ref, watch } from "vue";
import { api } from "../api";
import type { ProjectFile, ProjectInfo } from "../api";
import { historyFiles, noteHref } from "../workspace/projects";
import { stripFrontmatter } from "../workspace/previewutil";
import MarkdownPreview from "./MarkdownPreview.vue";

// The documents of one project: read them here, put one into the chat as a
// reference, or open it in Overview to edit.
const props = defineProps<{ projects: ProjectInfo[]; selected: string }>();
const emit = defineEmits<{ select: [path: string]; reference: [file: ProjectFile] }>();

const project = computed(() => props.projects.find((p) => p.path === props.selected) ?? null);
const docs = computed(() => (project.value ? project.value.files.filter((f) => !historyFiles(project.value!).includes(f)) : []));
const open = ref("");
const text = ref("");
const loading = ref(false);
const error = ref("");
let seq = 0;

async function show(path: string) {
  open.value = path;
  const mine = ++seq;
  loading.value = true;
  error.value = "";
  try {
    const raw = await api.noteRaw(path);
    if (mine === seq) text.value = stripFrontmatter(raw.content);
  } catch (e) {
    if (mine === seq) {
      text.value = "";
      error.value = e instanceof Error ? e.message : String(e);
    }
  } finally {
    if (mine === seq) loading.value = false;
  }
}

watch(
  () => [props.selected, project.value?.files.length],
  () => {
    seq++;
    open.value = "";
    text.value = "";
    error.value = "";
    const first = docs.value[0];
    if (first) void show(first.path);
  },
  { immediate: true },
);

function label(f: ProjectFile): string {
  return f.path.slice(f.path.lastIndexOf("/") + 1);
}
</script>

<template>
  <div class="pk">
    <div v-if="projects.length === 0" class="pk-empty">
      <h2>Knowledge</h2>
      <p>아직 프로젝트가 없습니다.</p>
      <span>대화 위쪽의 "프로젝트로 승격"으로 첫 프로젝트를 만드세요.</span>
    </div>
    <template v-else>
      <div class="pk-bar">
        <label for="pk-project">Project</label>
        <select id="pk-project" :value="selected" @change="emit('select', ($event.target as HTMLSelectElement).value)">
          <option v-for="p in projects" :key="p.path" :value="p.path">{{ p.name }}</option>
        </select>
        <span v-if="project?.type" class="pk-tag">{{ project.type }}</span>
        <span v-if="project?.status" class="pk-tag">{{ project.status }}</span>
      </div>
      <div v-if="project" class="pk-cols">
        <ul class="pk-files">
          <li v-for="f in docs" :key="f.path">
            <button type="button" :class="{ on: open === f.path }" :title="f.path" @click="show(f.path)">{{ label(f) }}</button>
          </li>
          <li v-if="docs.length === 0" class="pk-faint">문서가 없습니다.</li>
        </ul>
        <section class="pk-doc">
          <div v-if="open" class="pk-actions">
            <button type="button" @click="emit('reference', { path: open, title: label({ path: open, title: '' }) })">
              채팅에서 참조
            </button>
            <router-link :to="noteHref(open)">Overview에서 열기</router-link>
          </div>
          <div v-if="loading" class="pk-faint">불러오는 중…</div>
          <div v-else-if="error" class="pk-error" role="alert">{{ error }}</div>
          <MarkdownPreview v-else-if="open" :source="text" />
        </section>
      </div>
    </template>
  </div>
</template>

<style scoped>
.pk {
  display: flex;
  flex-direction: column;
  gap: 10px;
  height: 100%;
  min-height: 420px;
}
.pk-empty {
  margin: auto;
  text-align: center;
  color: var(--text-muted);
}
.pk-bar {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: var(--text-sm);
}
.pk-bar select {
  padding: 4px 8px;
  border: 1px solid var(--border-strong);
  border-radius: 8px;
  background: transparent;
  color: var(--text);
}
.pk-tag {
  padding: 1px 8px;
  border: 1px solid var(--border-strong);
  border-radius: 999px;
  color: var(--text-muted);
  font-size: var(--text-xs);
}
.pk-cols {
  display: flex;
  gap: 14px;
  flex: 1;
  min-height: 0;
}
.pk-files {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
  width: 190px;
  flex: none;
}
.pk-files button {
  width: 100%;
  padding: 6px 9px;
  border: 0;
  border-radius: 8px;
  background: transparent;
  color: var(--text);
  text-align: left;
  font-size: var(--text-sm);
  cursor: pointer;
}
.pk-files button:hover,
.pk-files button.on {
  background: var(--accent-soft);
}
.pk-doc {
  flex: 1;
  min-width: 0;
  overflow-y: auto;
}
.pk-actions {
  display: flex;
  gap: 12px;
  margin-bottom: 8px;
  font-size: var(--text-sm);
}
.pk-actions button {
  border: 0;
  background: transparent;
  color: var(--accent);
  cursor: pointer;
  padding: 0;
  font: inherit;
}
.pk-actions a {
  color: var(--accent);
}
.pk-faint {
  color: var(--text-faint);
  font-size: var(--text-sm);
}
.pk-error {
  color: #c0392b;
  font-size: var(--text-sm);
}
</style>
