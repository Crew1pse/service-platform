<script setup lang="ts">
import { computed, onMounted, ref } from "vue";
import { factorNames } from "./matching";
import { displayDate } from "./planning";
import { request } from "./api";
const props = defineProps<{ detailed?: boolean }>();
const historyFeatureNames: Record<string, string> = {
  ...factorNames, eta_minutes: "Минуты в пути", recent_jobs: "Заказов за неделю",
  successful: "Успешные предложения", decided: "Предложения с исходом",
  on_time: "Вовремя", arrivals: "Учтённые прибытия",
  reserved_minutes: "Зарезервировано минут",
};
type Sample = { features: Record<string, number>; completed: boolean; observed_at: string };
type Export = { schema_version: number; samples: Sample[] };
const data = ref<Export | null>(null), busy = ref(false), error = ref("");
const filter = ref("");
const observed = computed(() => (data.value?.samples ?? []).filter(s => !filter.value || (filter.value === "completed") === s.completed));
const page = ref(0);
const pageSize = 15;
const visible = computed(() => observed.value.slice(page.value * pageSize, (page.value + 1) * pageSize));
async function refresh() {
  busy.value = true; error.value = ""; page.value = 0;
  try { data.value = await request<Export>("/admin/matching/history"); }
  catch(e) { error.value = e instanceof Error ? e.message : String(e); }
  finally { busy.value = false; }
}
function download() {
  if (!data.value) return;
  const url = URL.createObjectURL(new Blob([JSON.stringify(data.value, null, 2)], {type:"application/json"}));
  const link = document.createElement("a");
  link.href = url; link.download = "matching-history.json"; link.click();
  window.setTimeout(() => URL.revokeObjectURL(url), 1000);
}
onMounted(() => { if (props.detailed) void refresh(); });
</script>
<template>
  <div class="subpanel">
    <h3>{{ detailed ? "Журнал наблюдаемых исходов" : "Данные для обучения" }}</h3>
    <p class="muted">История завершённых, отклонённых и просроченных предложений. Без имён, адресов и текстов заказов. Для обучения требуется как минимум 80 наблюдений и достаточное число исходов обоих классов.</p>
    <p v-if="error" class="error" role="alert">{{ error }}</p>
    <p v-if="data">Наблюдений: {{ data.samples.length }} · завершено: {{ data.samples.filter(s=>s.completed).length }} · не завершено: {{ data.samples.filter(s=>!s.completed).length }}</p>
    <div class="actions"><button :disabled="busy" @click="refresh">Загрузить статистику</button><button :disabled="!data || !data.samples.length || busy" @click="download">Экспорт JSON</button></div>
    <template v-if="detailed && data">
      <div class="filters"><label>Исход<select v-model="filter" @change="page = 0"><option value="">Все</option><option value="completed">Завершено</option><option value="other">Не завершено</option></select></label></div>
      <div v-if="visible.length" class="table-scroll"><table class="data-table"><thead><tr><th>Дата наблюдения</th><th>Исход</th><th>Признаки</th></tr></thead><tbody><tr v-for="(sample,index) in visible" :key="index"><td>{{ displayDate(sample.observed_at) }}</td><td><span class="status-pill" :data-tone="sample.completed ? 'success' : 'warning'">{{ sample.completed ? 'Завершено' : 'Не завершено' }}</span></td><td><details><summary>Посмотреть значения</summary><p v-for="(value,key) in sample.features" :key="key">{{ historyFeatureNames[key] || key }}: {{ value }}</p></details></td></tr></tbody></table></div>
      <p v-else class="muted">Подходящих наблюдений пока нет.</p>
      <div v-if="observed.length > pageSize" class="actions"><button :disabled="!page" @click="page--">Назад</button><span>{{ page+1 }} / {{ Math.ceil(observed.length/pageSize) }}</span><button :disabled="(page+1)*pageSize >= observed.length" @click="page++">Далее</button></div>
      <p class="muted">Здесь показана обезличенная история исходов, а не полный аудит действий администратора.</p>
    </template>
    <p class="muted">Модель не обучается без проверки качества на отложенных данных. По умолчанию действует математическая модель.</p>
  </div>
</template>
