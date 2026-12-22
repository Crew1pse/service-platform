<script setup lang="ts">
import { computed, onUnmounted, ref, watch } from "vue";
import { request } from "./api";
import { skills, type Skill } from "./planning";
import type { DemandForecast } from "./forecast";

const category = ref<Skill | "">("");
const report = ref<DemandForecast>();
const busy = ref(false);
const error = ref("");
let generation = 0;
const maxDemand = computed(() => Math.max(1,...(report.value?.days.map(day => day.expected) || [])));
function reset() {
  generation++;
  report.value = undefined;
  busy.value = false;
  error.value = "";
}
watch(category, reset, { flush: "sync" });
onUnmounted(reset);
async function load() {
  if (busy.value) return;
  const stamp = ++generation;
  busy.value = true; report.value = undefined; error.value = "";
  try {
    const data = await request<DemandForecast>("/admin/demand-forecast?" + new URLSearchParams({skill:category.value}));
    if (stamp === generation) report.value = data;
  } catch (e) {
    if (stamp === generation) error.value = e instanceof Error ? e.message : "Не удалось рассчитать спрос.";
  } finally {
    if (stamp === generation) busy.value = false;
  }
}
function number(value: number) {
  return value.toLocaleString("ru-RU",{maximumFractionDigits:1});
}
</script>
<template>
  <div class="subpanel demand-forecast">
    <div class="section-title"><div><h3>Оценка спроса на 7 дней</h3><p class="muted">Создание заявок, включая сложные заказы. Даты в UTC.</p></div></div>
    <div class="filters">
      <select v-model="category" aria-label="Категория прогноза"><option value="">Все категории</option><option v-for="(label,key) in skills" :key="key" :value="key">{{ label }}</option></select>
      <button class="primary" type="button" :disabled="busy" @click="load">{{ busy ? "Расчёт…" : "Оценить спрос" }}</button>
    </div>
    <p v-if="error" class="error" role="alert">{{ error }}</p>
    <p v-if="busy" role="status" class="muted">Анализ завершённых календарных недель…</p>
    <p v-if="report?.status === 'insufficient'" class="notice" role="status">Недостаточно истории для оценки: нужно не менее четырёх полных недель и 20 заявок в выбранной категории.</p>
    <template v-else-if="report?.status === 'available'">
      <p class="muted">Среднее по одноимённым дням {{ report.weeks }} предыдущих полных недель. Диапазон — наблюдавшиеся минимум и максимум, не границы гарантированного прогноза.</p>
      <div class="demand-bars" role="list" aria-label="Ожидаемое число заявок">
        <div v-for="day in report.days" :key="day.date" role="listitem" class="demand-row">
          <span>{{ day.date.slice(5) }}</span>
          <div class="factor-track"><div :style="{width: day.expected/maxDemand*100+'%'}"></div></div>
          <strong>{{ number(day.expected) }}</strong>
          <span class="muted">{{ day.observed_min }}–{{ day.observed_max }}</span>
        </div>
      </div>
      <p class="muted">Используйте как ориентир для планирования смен. Праздники, погода и маркетинговые кампании не учитываются.</p>
    </template>
  </div>
</template>
