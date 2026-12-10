<script setup lang="ts">
import { nextTick, ref, watch } from "vue";
import { renderMermaid } from "../markdown/diagrams";
import { previewHtml } from "../workspace/preview";

// Read-only view of Markdown: tables, math and Mermaid diagrams are drawn.
const props = defineProps<{ source: string }>();
const root = ref<HTMLElement | null>(null);
const html = ref("");

watch(
  () => props.source,
  async (s) => {
    html.value = previewHtml(s);
    await nextTick();
    await renderMermaid(root.value);
  },
  { immediate: true },
);
</script>

<template>
  <!-- previewHtml sanitizes: scripts, forms, frames and remote styles are removed. -->
  <div ref="root" class="md-preview" v-html="html"></div>
</template>

<style scoped>
.md-preview {
  font-size: var(--text-sm);
  line-height: 1.6;
  overflow-wrap: anywhere;
}
.md-preview :deep(h1),
.md-preview :deep(h2),
.md-preview :deep(h3) {
  margin: 1em 0 0.4em;
  line-height: 1.3;
}
.md-preview :deep(pre) {
  padding: 9px 11px;
  border: 1px solid var(--border-strong);
  border-radius: 8px;
  overflow-x: auto;
}
.md-preview :deep(table) {
  display: block;
  max-width: 100%;
  overflow-x: auto;
  border-collapse: collapse;
}
.md-preview :deep(th),
.md-preview :deep(td) {
  padding: 4px 9px;
  border: 1px solid var(--border-strong);
}
.md-preview :deep(.mermaid) {
  padding: 8px;
  overflow-x: auto;
  text-align: center;
}
.md-preview :deep(.mermaid:not(.mermaid-rendered)) {
  white-space: pre;
  text-align: left;
  font-family: var(--font-mono, monospace);
  font-size: 0.85em;
}
.md-preview :deep(img) {
  max-width: 100%;
}
</style>
