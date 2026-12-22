<script setup lang="ts">
import { computed, onUnmounted, ref, watch } from "vue";
import { request } from "./api";
import { money } from "./commerce";
import type { ProviderPreference } from "./providers";
import type { DurationForecast } from "./forecast";

const props = defineProps<{
  serviceId: number;
  competency: string;
  providerPreference: ProviderPreference;
  disabled?: boolean;
}>();
const emit = defineEmits<{ apply: [minutes: number] }>();
const result = ref<DurationForecast | null>(null);
const loading = ref(false);
const error = ref("");
const key = computed(() => [props.serviceId, props.competency, props.providerPreference].join(":"));
let generation = 0;
function reset() {
  generation++;
  loading.value = false;
  error.value = "";
  result.value = null;
}
watch(key, reset, { flush: "sync" });
onUnmounted(reset);

async function estimate() {
  if (loading.value || props.disabled || !props.serviceId) return;
  const stamp = ++generation;
  loading.value = true;
  error.value = "";
  result.value = null;
  try {
    const data = await request<DurationForecast>("/catalog/forecast","POST", {
      service_id: props.serviceId, competency: props.competency,
      provider_preference: props.providerPreference,
    });
    if (stamp === generation) result.value = data;
  } catch (e) {
    if (stamp === generation) error.value = e instanceof Error ? e.message : "Не удалось получить прогноз.";
  } finally {
    if (stamp === generation) loading.value = false;
  }
}
function apply() {
  const minutes = result.value?.suggested_minutes;
  if (!props.disabled && !loading.value && result.value?.status === "available" &&
      typeof minutes === "number" && Number.isInteger(minutes) && minutes >= 15 && minutes <= 480) {
    emit("apply", minutes);
  }
}
</script>
<template>
  <div class="duration-forecast subpanel">
    <div class="section-title">
      <div>
        <h3>Оценка времени и стоимости</h3>
        <p class="muted">По фактически завершённым похожим работам.</p>
      </div>
      <button type="button" :disabled="disabled || loading || !serviceId" @click="estimate">{{ loading ? "Расчёт…" : "Получить прогноз" }}</button>
    </div>
    <p v-if="error" class="error" role="alert">{{ error }}</p>
    <p v-if="loading" role="status" class="muted">Анализ завершённых работ…</p>
    <template v-if="result">
      <p v-if="result.status === 'insufficient'" class="notice" role="status">Недостаточно похожих завершённых заказов. Укажите длительность вручную.</p>
      <template v-else>
        <p class="muted">За {{ result.history_days }} дней · работ: {{ result.samples }} · {{ result.scope === "competency" ? "по выбранной компетенции" : "по услуге в целом" }}.</p>
        <dl class="detail-grid forecast-metrics">
          <div><dt>Типичное время (медиана)</dt><dd>{{ result.median_minutes }} мин</dd></div>
          <div><dt>Средние 50% наблюдений</dt><dd>{{ result.lower_minutes }}–{{ result.upper_minutes }} мин</dd></div>
          <div><dt>Рекомендованная запись</dt><dd>{{ result.suggested_minutes ? result.suggested_minutes + " мин" : "Вне лимита" }}</dd></div>
          <div><dt>Цена записи по тарифу</dt><dd>{{ result.price_suggested_minor === undefined ? "—" : money(result.price_suggested_minor) }}</dd></div>
        </dl>
        <p v-if="result.price_low_minor !== undefined && result.price_high_minor !== undefined" class="muted">Диапазон по текущему тарифу: {{ money(result.price_low_minor) }} — {{ money(result.price_high_minor) }}.</p>
        <p v-if="result.status === 'outside_limit' || (result.upper_minutes ?? 0) > 480" class="notice">Часть похожих работ длится более 8 часов. Уточните объём работ; автоматическая оценка ограничена возможностями формы.</p>
        <p class="muted">Это ориентир, а не гарантия времени или цены. Рекомендованная запись округляется вверх до 15 минут. Итоговый расчёт выполняется после выбора длительности.</p>
        <button v-if="result.status === 'available' && result.suggested_minutes" type="button" class="primary" :disabled="disabled || loading" @click="apply">Использовать {{ result.suggested_minutes }} мин</button>
      </template>
    </template>
  </div>
</template>
