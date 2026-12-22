<script setup lang="ts">
import {computed, onMounted, ref, watch} from "vue";
import DurationForecast from "./DurationForecast.vue";
import {providerLabels, type ProviderPreference} from "./providers";
import {request} from "./api";
import {money, type Quote, type Service} from "./commerce";
import {competencies, type Analysis} from "./matching";
import {skills} from "./planning";
const services = ref<Service[]>([]);
const description = ref("");
const analysis = ref<Analysis | null>(null);
const serviceId = ref(0);
const duration = ref(60);
const providerPreference = ref<ProviderPreference>("any");
const quote = ref<Quote | null>(null);
const busy = ref(false);
const error = ref("");
const candidates = computed(() => services.value.filter(s => s.active && (!analysis.value?.skill || s.skill === analysis.value.skill)));
const chosen = computed(() => services.value.find(s => s.id === serviceId.value && s.active));
const forecastCompetency = computed(() => !analysis.value?.ambiguous && analysis.value?.skill === chosen.value?.skill ? analysis.value?.competency || "" : "");
watch([description, serviceId, duration], () => { quote.value = null; });
watch(description, () => { analysis.value = null; serviceId.value = 0; });
async function run(action: () => Promise<void>) {
  if (busy.value) return;
  busy.value = true; error.value = "";
  try { await action(); } catch (e) { error.value = e instanceof Error ? e.message : String(e); }
  finally { busy.value = false; }
}
async function load() { await run(async () => { services.value = await request<Service[]>("/catalog"); quote.value = null; }); }
async function analyze() {
  const text = description.value.trim();
  if (!text) return;
  await run(async () => {
    const data = await request<Analysis>("/catalog/analyze", "POST", {description: text});
    if (text !== description.value.trim()) return;
    analysis.value = data;
    const matches = services.value.filter(s => s.active && s.skill === data.skill);
    serviceId.value = !data.ambiguous && matches.length === 1 ? matches[0].id : 0;
  });
}
async function calculate() {
  if (!chosen.value || !Number.isInteger(duration.value) || duration.value < 15 || duration.value > 480) {
    error.value = "Выберите услугу и длительность 15–480 минут.";
    return;
  }
  await run(async () => {
    const id = serviceId.value, minutes = duration.value;
    const result = await request<Quote>("/catalog/quote", "POST", { service_id: id, duration_minutes: minutes });
    if (id === serviceId.value && minutes === duration.value) quote.value = result;
  });
}
onMounted(load);
</script>
<template>
  <section class="price-analysis">
    <div class="section-title"><h2>Расчёт цены по описанию</h2><button :disabled="busy" @click="load">Обновить тарифы</button></div>
    <p class="muted">Анализ определяет специализацию. Прогноз использует историю фактического времени, а цена рассчитывается по текущему тарифу. Заказ здесь не создаётся.</p>
    <p v-if="error" class="error" role="alert">{{ error }}</p>
    <div class="new-order-form">
      <div>
        <label>Описание задачи<textarea v-model="description" rows="5" maxlength="1500" :disabled="busy" placeholder="Например: устранить протечку под раковиной"></textarea></label>
        <button class="primary" :disabled="busy || !description.trim()" @click="analyze">Определить специализацию</button>
        <div v-if="analysis" class="subpanel"><h3>Результат анализа</h3><p>{{ analysis.skill ? skills[analysis.skill] : "Специализация не определена" }}</p><p v-if="analysis.competency">{{ competencies[analysis.competency]?.label }}</p><p v-if="analysis.ambiguous" class="notice">Обнаружены признаки нескольких задач. Проверьте специализацию вручную.</p><p v-if="analysis.evidence.length" class="muted">Признаки: {{ analysis.evidence.join(", ") }}</p><button v-if="analysis.skill" :disabled="busy" @click="analysis = null; serviceId = 0">Выбрать из всего каталога</button></div>
        <label>Услуга<select v-model.number="serviceId" :disabled="busy"><option :value="0" disabled>Выберите услугу</option><option v-for="s in candidates" :key="s.id" :value="s.id">{{ s.name }}</option></select></label>
        <label>Тип исполнителя<select v-model="providerPreference" :disabled="busy"><option v-for="(label, kind) in providerLabels" :key="kind" :value="kind">{{ label }}</option></select></label>
        <label>Длительность, мин<input v-model.number="duration" type="number" min="15" max="480" :disabled="busy"></label>
        <DurationForecast :key="(chosen?.id || 0) + ':' + (chosen?.revision || 0)" :service-id="chosen?.id || 0" :competency="forecastCompetency" :provider-preference="providerPreference" :disabled="busy" @apply="duration = $event" />
      </div>
      <aside class="quote-summary"><h3>Расчёт стоимости</h3><p v-if="chosen">{{ chosen.name }}</p><p v-if="chosen" class="muted">Базовая часть: {{ money(chosen.base_minor) }}<br>Почасовой тариф: {{ money(chosen.hourly_minor) }}</p><strong class="quote-total" aria-live="polite">{{ quote ? money(quote.price_minor) : "—" }}</strong><button class="primary" :disabled="busy || !chosen" @click="calculate">Рассчитать цену</button></aside>
    </div>
  </section>
</template>
