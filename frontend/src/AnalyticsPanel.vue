<script setup lang="ts">
import { computed, onMounted, ref } from "vue";
import DemandForecast from "./DemandForecast.vue";
import { request } from "./api";
import { money } from "./commerce";
import { crewStatus, type CrewStatus } from "./crew";
import { orderLabels } from "./orders";
import { skills } from "./planning";

interface Count { key: string; count: number }
interface Day { date: string; created: number; settled: number }
interface Report {
  total: number;
  statuses: Count[];
  skills: Count[];
  daily: Day[];
  finance: { gross_minor: number; commission_minor: number; net_minor: number; organization_minor: number };
}
const today = new Date().toISOString().slice(0, 10);
const from = ref(today), to = ref(today);
const report = ref<Report>();
const loadedPeriod = ref("");
const busy = ref(false), error = ref("");
const completed = computed(() => report.value?.statuses.find(s => s.key === "completed")?.count ?? 0);
const cancelled = computed(() => report.value?.statuses.find(s => s.key === "cancelled")?.count ?? 0);
const max = computed(() => Math.max(1, ...(report.value?.daily.flatMap(d => [d.created, d.settled]) ?? [])));
function setPeriod(days: number) {
  const start = new Date(today + "T00:00:00Z");
  start.setUTCDate(start.getUTCDate() - days + 1);
  from.value = start.toISOString().slice(0, 10);
  to.value = today;
}
async function load() {
  if (busy.value) return;
  busy.value = true; error.value = "";
  const period = from.value + " — " + to.value;
  try {
    report.value = await request<Report>("/admin/analytics?" + new URLSearchParams({ from: from.value, to: to.value }));
    loadedPeriod.value = period;
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e);
  } finally { busy.value = false; }
}
function preset(days: number) { setPeriod(days); void load(); }
onMounted(() => preset(30));
</script>
<template>
  <section :aria-busy="busy">
    <div class="section-title"><h2>Показатели платформы</h2><span class="muted">Даты в UTC</span></div>
    <form class="order-filters" @submit.prevent="load">
      <label>С<input type="date" v-model="from" required /></label>
      <label>По<input type="date" v-model="to" :min="from" required /></label>
      <button class="primary" :disabled="busy">Применить</button>
    </form>
    <div class="actions report-presets"><button v-for="d in [7,30,90]" :key="d" :disabled="busy" @click="preset(d)">{{ d }} дней</button></div>
    <p v-if="error" class="error" role="alert">{{ error }}</p>
    <p v-if="busy" class="muted" role="status">Загрузка отчёта…</p>
    <template v-if="report">
      <p class="muted">Отчёт за {{ loadedPeriod }}</p>
      <div class="metrics">
        <div><strong>{{ report.total }}</strong><p>Создано заявок</p></div>
        <div><strong>{{ completed }}</strong><p>Из них завершены</p></div>
        <div><strong>{{ cancelled }}</strong><p>Из них отменены</p></div>
        <div><strong>{{ report.total ? (100 * completed / report.total).toFixed(1) + '%' : '—' }}</strong><p>Доля завершения</p></div>
      </div>
      <div class="subpanel">
        <h3>Динамика заявок и расчётов</h3>
        <div class="report-legend"><span><i></i> Создано</span><span><i class="settled"></i> Начислено по завершённым</span></div>
        <div v-if="report.daily.some(d => d.created || d.settled)" class="report-chart" aria-label="Столбчатая диаграмма по дням">
          <div class="report-column" v-for="d in report.daily" :key="d.date" :title="d.date + ': создано ' + d.created + ', начислений ' + d.settled">
            <div class="report-bars"><div :style="{height: d.created / max * 100 + '%'}"></div><div class="settled" :style="{height: d.settled / max * 100 + '%'}"></div></div>
            <span>{{ d.date.slice(5) }}</span>
          </div>
        </div>
        <p v-else class="muted">За выбранный период операций нет.</p>
        <details><summary>Числа по дням</summary>
          <div class="report-table"><table><thead><tr><th>Дата</th><th>Создано</th><th>Начислений</th></tr></thead><tbody><tr v-for="d in report.daily" :key="d.date"><td>{{ d.date }}</td><td>{{ d.created }}</td><td>{{ d.settled }}</td></tr></tbody></table></div>
        </details>
      </div>
      <div class="report-split">
        <div class="subpanel"><h3>Статусы созданных заявок</h3>
          <div v-for="s in report.statuses" :key="s.key" class="report-breakdown"><div><span>{{ orderLabels[s.key] || crewStatus[s.key as CrewStatus] || s.key }}</span><strong>{{ s.count }}</strong></div><div class="factor-track"><div :style="{width: s.count / (report.total || 1) * 100 + '%'}"></div></div></div>
          <p v-if="!report.statuses.length" class="muted">Нет заявок</p>
        </div>
        <div class="subpanel"><h3>Основные категории заявок</h3>
          <div v-for="s in report.skills" :key="s.key" class="report-breakdown"><div><span>{{ skills[s.key as keyof typeof skills] || s.key }}</span><strong>{{ s.count }}</strong></div><div class="factor-track"><div :style="{width: s.count / (report.total || 1) * 100 + '%'}"></div></div></div>
          <p v-if="!report.skills.length" class="muted">Нет заявок</p>
        </div>
      </div>
      <h3>Начисления за выбранный период</h3>
      <div class="metrics"><div><strong>{{ money(report.finance.gross_minor) }}</strong><p>Объём работ</p></div><div><strong>{{ money(report.finance.commission_minor) }}</strong><p>Комиссия</p></div><div><strong>{{ money(report.finance.net_minor) }}</strong><p>Доход мастеров</p></div><div><strong>{{ money(report.finance.organization_minor ?? 0) }}</strong><p>Доход организаций</p></div></div>
      <p class="muted">Статусы отражают текущее состояние заявок, созданных в периоде. Начисления учитываются по дате записи в финансовом журнале, независимо от даты создания заявки.</p>
    </template>
    <DemandForecast />
  </section>
</template>
