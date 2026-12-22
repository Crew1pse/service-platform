<script setup lang="ts">
import { ref, watch } from "vue";
import { request } from "./api";
import { orderLabels } from "./orders";
import { displayDate } from "./planning";
interface Event { id: number; status: string; created_at: string }
const props = defineProps<{ orderId: number; status: string }>();
const opened = ref(false);
const events = ref<Event[]>([]);
const busy = ref(false);
const error = ref("");
let version = 0;
async function load() {
  const current = ++version;
  busy.value = true; error.value = "";
  try {
    const data = await request<Event[]>("/orders/" + props.orderId + "/history");
    if (current === version) events.value = data;
  } catch (e) { if (current === version) error.value = e instanceof Error ? e.message : String(e); }
  finally { if (current === version) busy.value = false; }
}
function toggle() { opened.value = !opened.value; if (opened.value) void load(); }
watch(() => props.status, () => { if (opened.value) void load(); });
</script>
<template>
  <div class="detail-block">
    <div class="section-title"><h3>История статусов</h3><button class="text-button" :aria-expanded="opened" @click="toggle">{{ opened ? "Свернуть" : "Открыть" }}</button></div>
    <template v-if="opened">
      <p v-if="busy" class="muted" role="status">Загрузка истории…</p>
      <p v-if="error" class="error" role="alert">{{ error }} <button @click="load">Повторить</button></p>
      <ol v-if="events.length" class="event-timeline"><li v-for="event in events" :key="event.id"><strong>{{ orderLabels[event.status] || event.status }}</strong><span class="muted">{{ displayDate(event.created_at) }}</span></li></ol>
      <p v-if="!busy && !error && !events.length" class="muted">Событий пока нет.</p>
    </template>
  </div>
</template>
