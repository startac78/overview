<script setup lang="ts">
import { computed } from "vue";
import type { ConversationSummary, ProjectInfo } from "../api";
import { formatClock, groupByDay, historyFiles, noteHref } from "../workspace/projects";

// The record of a project: its conversations by day, and the conversations
// that were saved to its work-history folder.
const props = defineProps<{
  conversations: ConversationSummary[];
  projects: ProjectInfo[];
  selected: string; // "" = every conversation
}>();
const emit = defineEmits<{ select: [path: string]; open: [id: string] }>();

const project = computed(() => props.projects.find((p) => p.path === props.selected) ?? null);
const items = computed(() =>
  props.conversations
    .filter((c) => !props.selected || c.project === props.selected)
    .slice()
    .sort((a, b) => (Date.parse(b.updated) || 0) - (Date.parse(a.updated) || 0)),
);
const days = computed(() => groupByDay(items.value));
const saved = computed(() => (project.value ? historyFiles(project.value) : []));
</script>

<template>
  <div class="ph">
    <div class="ph-bar">
      <label for="ph-project">Project</label>
      <select id="ph-project" :value="selected" @change="emit('select', ($event.target as HTMLSelectElement).value)">
        <option value="">전체 대화</option>
        <option v-for="p in projects" :key="p.path" :value="p.path">{{ p.name }}</option>
      </select>
    </div>

    <div v-if="items.length === 0" class="ph-faint">대화가 없습니다.</div>
    <section v-for="d in days" :key="d.label" class="ph-day">
      <h3>{{ d.label }}</h3>
      <ul>
        <li v-for="c in d.items" :key="c.id">
          <button type="button" @click="emit('open', c.id)">
            <span class="ph-title">{{ c.title }}</span>
            <span class="ph-time">{{ formatClock(c.updated) }}</span>
          </button>
        </li>
      </ul>
    </section>

    <section v-if="project" class="ph-day">
      <h3>저장된 기록 (work-history)</h3>
      <div v-if="saved.length === 0" class="ph-faint">
        아직 없습니다. 대화 위쪽의 "work-history에 저장"으로 남길 수 있습니다.
      </div>
      <ul>
        <li v-for="f in saved" :key="f.path">
          <router-link :to="noteHref(f.path)">{{ f.path.slice(f.path.lastIndexOf("/") + 1) }}</router-link>
        </li>
      </ul>
    </section>
  </div>
</template>

<style scoped>
.ph {
  display: flex;
  flex-direction: column;
  gap: 12px;
  overflow-y: auto;
  height: 100%;
}
.ph-bar {
  display: flex;
  gap: 8px;
  align-items: center;
  font-size: var(--text-sm);
}
.ph-bar select {
  padding: 4px 8px;
  border: 1px solid var(--border-strong);
  border-radius: 8px;
  background: transparent;
  color: var(--text);
}
.ph-day h3 {
  margin: 0 0 4px;
  font-size: var(--text-xs);
  color: var(--text-faint);
  letter-spacing: 0.04em;
}
.ph-day ul {
  list-style: none;
  margin: 0;
  padding: 0;
}
.ph-day li button {
  display: flex;
  width: 100%;
  justify-content: space-between;
  gap: 12px;
  padding: 6px 9px;
  border: 0;
  border-radius: 8px;
  background: transparent;
  color: var(--text);
  font-size: var(--text-sm);
  cursor: pointer;
  text-align: left;
}
.ph-day li button:hover {
  background: var(--bg-hover);
}
.ph-title {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.ph-time {
  color: var(--text-faint);
  font-size: var(--text-xs);
  flex: none;
}
.ph-day li a {
  display: block;
  padding: 5px 9px;
  color: var(--accent);
  font-size: var(--text-sm);
}
.ph-faint {
  color: var(--text-faint);
  font-size: var(--text-sm);
}
</style>
