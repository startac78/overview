<script setup lang="ts">
import { computed, ref, watch } from "vue";
import { api } from "../api";
import type { ProjectInfo } from "../api";
import { briefingText, projectDoc } from "../workspace/projects";
import { stripFrontmatter } from "../workspace/previewutil";

// The Agent tab does not run anything yet. What it gives today is the
// briefing a new session or an outside agent needs to take the project over:
// where the documents are, the reading order, and the current handoff.
const props = defineProps<{ projects: ProjectInfo[]; selected: string }>();
const emit = defineEmits<{ select: [path: string] }>();

const project = computed(() => props.projects.find((p) => p.path === props.selected) ?? null);
const briefing = ref("");
const loading = ref(false);
const error = ref("");
const copied = ref(false);
let seq = 0;

async function read(path: string | undefined): Promise<string | undefined> {
  if (!path) return undefined;
  return stripFrontmatter((await api.noteRaw(path)).content);
}

async function build() {
  const p = project.value;
  const mine = ++seq;
  briefing.value = "";
  error.value = "";
  copied.value = false;
  if (!p) return;
  loading.value = true;
  try {
    const [state, handoff] = await Promise.all([
      read(projectDoc(p, "CURRENT-STATE.md")?.path),
      read(projectDoc(p, "HANDOFF.md")?.path),
    ]);
    if (mine === seq) briefing.value = briefingText(p, { state, handoff });
  } catch (e) {
    if (mine === seq) error.value = e instanceof Error ? e.message : String(e);
  } finally {
    if (mine === seq) loading.value = false;
  }
}

watch(() => [props.selected, project.value?.files.length], build, { immediate: true });

async function copy() {
  try {
    await navigator.clipboard.writeText(briefing.value);
    copied.value = true;
  } catch {
    error.value = "복사하지 못했습니다. 아래 텍스트를 직접 선택해 복사하세요.";
  }
}
</script>

<template>
  <div class="pa">
    <h2>Agent</h2>
    <p class="pa-lead">
      에이전트 실행은 다음 단계에서 연결됩니다. 지금은 새 세션이나 다른 에이전트가 이 프로젝트를 이어받을 수 있는 브리핑을 만들어 줍니다.
    </p>
    <div v-if="projects.length === 0" class="pa-faint">프로젝트가 없습니다. 대화를 프로젝트로 승격하면 여기에 브리핑이 생깁니다.</div>
    <template v-else>
      <div class="pa-bar">
        <label for="pa-project">Project</label>
        <select id="pa-project" :value="selected" @change="emit('select', ($event.target as HTMLSelectElement).value)">
          <option v-for="p in projects" :key="p.path" :value="p.path">{{ p.name }}</option>
        </select>
        <button type="button" :disabled="!briefing" @click="copy">{{ copied ? "복사됨" : "브리핑 복사" }}</button>
      </div>
      <div v-if="loading" class="pa-faint">불러오는 중…</div>
      <div v-else-if="error" class="pa-error" role="alert">{{ error }}</div>
      <pre v-if="briefing" class="pa-text">{{ briefing }}</pre>
    </template>
  </div>
</template>

<style scoped>
.pa {
  display: flex;
  flex-direction: column;
  gap: 10px;
  height: 100%;
  min-height: 0;
}
.pa h2 {
  margin: 0;
}
.pa-lead,
.pa-faint {
  margin: 0;
  color: var(--text-muted);
  font-size: var(--text-sm);
}
.pa-bar {
  display: flex;
  gap: 8px;
  align-items: center;
  font-size: var(--text-sm);
}
.pa-bar select,
.pa-bar button {
  padding: 4px 10px;
  border: 1px solid var(--border-strong);
  border-radius: 8px;
  background: transparent;
  color: var(--text);
  cursor: pointer;
}
.pa-text {
  flex: 1;
  min-height: 0;
  margin: 0;
  padding: 10px 12px;
  border: 1px solid var(--border-strong);
  border-radius: 8px;
  overflow: auto;
  font-size: 0.82rem;
  white-space: pre-wrap;
}
.pa-error {
  color: #c0392b;
  font-size: var(--text-sm);
}
</style>
