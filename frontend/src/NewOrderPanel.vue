<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from "vue";
import DurationForecast from "./DurationForecast.vue";
import { request, ApiError } from "./api";
import { money, type Quote, type Service } from "./commerce";
import { competencies, type Analysis } from "./matching";
import { skills, localDate, displayDate } from "./planning";
import { providerLabels, type ProviderPreference } from "./providers";
import { newRequestKey, validateAppointment, readPendingOrder, rememberPendingOrder, clearPendingOrder, type Coordinate, type OrderDraft } from "./orderDraft";

const props = defineProps<{ initialServiceId: number; accountId: number }>();
const emit = defineEmits<{ created: [id: number]; cancel: [] }>();
const labels = ["Услуга", "Адрес и время", "Подтверждение"];
const step = ref(0);
const catalog = ref<Service[]>([]);
const serviceId = ref(props.initialServiceId);
const description = ref("");
const competency = ref("");
const autoMatch = ref(true);
const providerPreference = ref<ProviderPreference>("solo");
const analysis = ref<Analysis | null>(null);
const quote = ref<Quote | null>(null);
const address = ref("");
const latitude = ref<Coordinate>(null);
const longitude = ref<Coordinate>(null);
const windowStart = ref(localDate(new Date(Date.now() + 15 * 60000)));
const windowEnd = ref(localDate(new Date(Date.now() + 4 * 3600000)));
const duration = ref(60);
const busy = ref(false);
const error = ref("");
const pending = ref<OrderDraft | null>(null);
const confirmed = ref(false);
let disposed = false;
onUnmounted(() => { disposed = true; });
const selectedService = computed(() => catalog.value.find(s => s.id === serviceId.value));
const availableCompetencies = computed(() => Object.entries(competencies).filter(([,item]) => item.skill === selectedService.value?.skill));
const appointment = () => validateAppointment({
  address: address.value, latitude: latitude.value, longitude: longitude.value, autoMatch: autoMatch.value,
  windowStart: windowStart.value, windowEnd: windowEnd.value, duration: duration.value,
});
watch([serviceId, duration], () => { if (!pending.value) quote.value = null; confirmed.value = false; });
watch(serviceId, () => { if (!pending.value) competency.value = ""; }, { flush: "sync" });
watch(description, () => { analysis.value = null; });
watch([address, latitude, longitude, windowStart, windowEnd, autoMatch, competency, description, providerPreference], () => { confirmed.value = false; });

async function run(action: () => Promise<void>) {
  if (busy.value) return;
  busy.value = true; error.value = "";
  try { await action(); }
  catch (e) { error.value = e instanceof Error ? e.message : "Не удалось выполнить запрос"; }
  finally { busy.value = false; }
}
async function loadCatalog() {
  await run(async () => {
    catalog.value = await request<Service[]>("/catalog");
    if (!pending.value && !selectedService.value) serviceId.value = catalog.value[0]?.id ?? 0;
  });
}
async function analyzeDescription() {
  const text = description.value.trim();
  if (!text) return;
  await run(async () => {
    const data = await request<Analysis>("/catalog/analyze", "POST", { description: text });
    if (description.value.trim() === text) analysis.value = data;
  });
}
function applyAnalysis() {
  const suggestion = analysis.value;
  if (!suggestion?.skill) return;
  const service = catalog.value.find(s => s.skill === suggestion.skill);
  if (!service) return;
  if (selectedService.value?.skill !== suggestion.skill) serviceId.value = service.id;
  competency.value = suggestion.competency;
}
async function calculateQuote() {
  await run(async () => {
    const id = serviceId.value, minutes = duration.value;
    const data = await request<Quote>("/catalog/quote", "POST", { service_id: id, duration_minutes: minutes });
    if (serviceId.value === id && duration.value === minutes) {
      quote.value = data;
      confirmed.value = false;
    }
  });
}
function back() {
  if (busy.value || pending.value || step.value === 0) return;
  confirmed.value = false;
  error.value = "";
  step.value--;
}
async function next() {
  if (busy.value || pending.value) return;
  error.value = "";
  if (step.value === 0) {
    if (!selectedService.value) { error.value = "Выберите услугу."; return; }
    if (Array.from(description.value).length > 1500) { error.value = "Описание до 1500 символов."; return; }
    step.value = 1;
  } else if (step.value === 1) {
    const result = appointment();
    if (!result.ok) { error.value = result.error; return; }
    step.value = 2;
    if (!quote.value) await calculateQuote();
  }
}
function restoreDraft(draft: OrderDraft) {
  pending.value = draft;
  serviceId.value = draft.service_id;
  description.value = draft.description;
  competency.value = draft.competency;
  autoMatch.value = draft.auto_match;
  providerPreference.value = draft.provider_preference ?? "solo";
  address.value = draft.address;
  latitude.value = draft.latitude; longitude.value = draft.longitude;
  windowStart.value = localDate(new Date(draft.window_start)); windowEnd.value = localDate(new Date(draft.window_end));
  duration.value = draft.duration_minutes;
  quote.value = { service_id: draft.service_id, duration_minutes: draft.duration_minutes, revision: draft.quote_revision, price_minor: draft.quote_price_minor };
  step.value = 2;
}

async function submit() {
  if (busy.value) return;
  if (!pending.value) {
    if (!confirmed.value || !quote.value) return;
    if (!selectedService.value || quote.value.service_id !== serviceId.value || quote.value.duration_minutes !== duration.value) {
      error.value = "Рассчитайте стоимость снова."; quote.value = null; return;
    }
    const result = appointment();
    if (!result.ok) { error.value = result.error; step.value = 1; return; }
    let key: string;
    try { key = newRequestKey(); } catch { error.value = "Не удалось получить безопасный ключ отправки. Откройте приложение через HTTPS или localhost."; return; }
    pending.value = {
      request_key: key, service_id: serviceId.value,
      description: description.value.trim(), competency: competency.value, auto_match: autoMatch.value, provider_preference: providerPreference.value,
      quote_revision: quote.value.revision, quote_price_minor: quote.value.price_minor,
      address: address.value.trim(), latitude: result.latitude, longitude: result.longitude,
      window_start: result.start, window_end: result.end, duration_minutes: duration.value,
    };
    if (!rememberPendingOrder(props.accountId, pending.value)) {
      // Do not create an order that cannot be retried after a lost response.
      pending.value = null;
      error.value = "Не удалось сохранить ключ запроса. Заявка не отправлена. Разрешите хранилище вкладки и повторите.";
      return;
    }
  }
  const draft = pending.value;
  await run(async () => {
    try {
      const order = await request<{ id: number }>("/orders", "POST", draft);
      if (!Number.isSafeInteger(order?.id) || order.id <= 0) throw new Error("Сервер не подтвердил номер заявки.");
      clearPendingOrder(props.accountId, draft.request_key);
      pending.value = null;
      if (!disposed) emit("created", order.id);
    } catch (e) {
      // Only a definitive rejection lets us discard the original request.
      if (e instanceof ApiError && [400, 403, 409, 422].includes(e.status) && e.code !== "request_key_conflict") {
        clearPendingOrder(props.accountId, draft.request_key);
        pending.value = null; confirmed.value = false;
        if (e.status === 409) quote.value = null;
        if (e.status === 400 || e.status === 422) step.value = 1;
      }
      throw e;
    }
  });
}
function handleForm() { return step.value === 2 ? submit() : next(); }
function cancel() {
  if (pending.value && !confirm("Ответ о создании ещё не получен. Перед новой заявкой проверьте список заказов или вернитесь сюда для повторной отправки.")) return;
  emit("cancel");
}
onMounted(() => {
  const draft = readPendingOrder(props.accountId);
  if (draft) restoreDraft(draft);
  void loadCatalog();
});
</script>

<template>
  <section class="new-order-panel">
    <div class="section-title"><h2>Оформление заявки</h2><button @click="cancel" :disabled="busy">{{ pending ? 'Закрыть' : 'Отмена' }}</button></div>
    <ol class="booking-steps" aria-label="Шаги оформления">
      <li v-for="(label, i) in labels" :key="label" :class="{ current: step === i, done: step > i }" :aria-current="step === i ? 'step' : undefined">
        <span>{{ i + 1 }}</span><strong>{{ label }}</strong>
      </li>
    </ol>
    <p v-if="error" role="alert" class="error">{{ error }}</p>
    <div v-if="pending" class="notice pending-order" role="status">
      <strong>Подтверждение отправки</strong>
      <p>Если ответ сервера потерялся, повторите ту же отправку. Новая заявка с тем же ключом не создастся.</p>
    </div>
    <p v-if="busy && !catalog.length && !pending" role="status" class="muted">Загрузка каталога…</p>
    <button v-if="!busy && !catalog.length && !pending" @click="loadCatalog">Повторить загрузку каталога</button>
    <form class="new-order-form" @submit.prevent="handleForm">
      <div class="new-order-fields">
        <template v-if="step === 0">
          <h3>Что нужно сделать?</h3>
          <label>Опишите задачу<textarea v-model.trim="description" rows="4" maxlength="1500" placeholder="Например: протекает труба под раковиной" :disabled="busy" /></label>
          <button type="button" :disabled="busy || !description" @click="analyzeDescription">Подсказать специализацию</button>
          <div v-if="analysis" class="subpanel">
            <p v-if="analysis.skill">Предлагаем: {{ skills[analysis.skill] }}{{ analysis.competency ? " · " + competencies[analysis.competency]?.label : "" }}</p>
            <p v-else>Не удалось однозначно определить услугу. Выберите её вручную.</p>
            <p v-if="analysis.evidence.length" class="muted">Учтены слова: {{ analysis.evidence.join(", ") }}</p>
            <p v-if="analysis.ambiguous" class="muted">Проверьте подсказку перед созданием заказа.</p>
            <button v-if="analysis.skill" type="button" :disabled="busy || !catalog.some(s => s.skill === analysis?.skill)" @click="applyAnalysis">Использовать подсказку</button>
          </div>
          <label>Услуга<select aria-label="Услуга" v-model.number="serviceId" required :disabled="busy">
            <option :value="0" disabled>Выберите услугу</option><option v-for="s in catalog" :key="s.id" :value="s.id">{{ s.name }}</option>
          </select></label>
          <label>Обязательная компетенция<select aria-label="Обязательная компетенция" v-model="competency" :disabled="busy">
            <option value="">Достаточно общей квалификации</option><option v-for="[code,item] in availableCompetencies" :key="code" :value="code">{{ item.label }}</option>
          </select></label>
          <label>Тип исполнителя<select v-model="providerPreference" :disabled="busy"><option v-for="(label,kind) in providerLabels" :key="kind" :value="kind">{{ label }}</option></select></label>
        </template>
        <template v-else-if="step === 1">
          <h3>Где и когда провести работы?</h3>
          <label class="inline-check"><input v-model="autoMatch" type="checkbox" :disabled="busy" /> Автоматически подобрать мастера</label>
          <label>Адрес<input v-model.trim="address" required maxlength="500" placeholder="Улица, дом, квартира" :disabled="busy" /></label>
          <p class="muted">Карта пока не подключена. Для расчёта маршрута при любом способе назначения укажите координаты вручную.</p>
          <div class="form-grid">
            <label>Широта<input v-model.number="latitude" type="number" step="any" min="-90" max="90" required :disabled="busy" /></label>
            <label>Долгота<input v-model.number="longitude" type="number" step="any" min="-180" max="180" required :disabled="busy" /></label>
          </div>
          <div class="form-grid">
            <label>Начало окна<input v-model="windowStart" type="datetime-local" required :disabled="busy" /></label>
            <label>Конец окна<input v-model="windowEnd" type="datetime-local" required :disabled="busy" /></label>
          </div>
          <label>Длительность, мин<input v-model.number="duration" type="number" min="15" max="480" required :disabled="busy" /></label>
          <DurationForecast :service-id="serviceId" :competency="competency" :provider-preference="providerPreference" :disabled="busy || !!pending" @apply="duration = $event" />
        </template>
        <template v-else>
          <h3>Проверьте заказ</h3>
          <dl class="detail-grid booking-review">
            <div><dt>Услуга</dt><dd>{{ selectedService?.name || 'Услуга #' + serviceId }}</dd></div>
            <div><dt>Компетенция</dt><dd>{{ competencies[competency]?.label || 'Общая квалификация' }}</dd></div>
            <div><dt>Тип исполнителя</dt><dd>{{ providerLabels[providerPreference] }}</dd></div>
            <div><dt>Адрес</dt><dd>{{ address }}</dd></div>
            <div><dt>Начало окна</dt><dd>{{ displayDate(windowStart) }}</dd></div>
            <div><dt>Конец окна</dt><dd>{{ displayDate(windowEnd) }}</dd></div>
            <div><dt>Длительность</dt><dd>{{ duration }} мин</dd></div>
            <div><dt>Назначение</dt><dd>{{ autoMatch ? 'Автоматическое' : 'Ручное' }}</dd></div>
            <div><dt>Координаты</dt><dd>{{ latitude ?? '—' }} / {{ longitude ?? '—' }}</dd></div>
          </dl>
          <p v-if="description" class="order-description">{{ description }}</p>
          <label v-if="!pending" class="inline-check booking-confirm"><input v-model="confirmed" type="checkbox" required :disabled="busy || !quote" /> Данные и итоговая стоимость проверены</label>
        </template>
        <div class="actions booking-actions">
          <button v-if="step > 0 && !pending" type="button" :disabled="busy" @click="back">← Назад</button>
          <button v-if="step < 2" class="primary" type="submit" :disabled="busy || !selectedService">Далее →</button>
        </div>
      </div>
      <aside class="quote-summary">
        <h3>Стоимость заказа</h3>
        <p v-if="selectedService" class="muted">{{ selectedService.name }} · {{ duration }} мин</p>
        <strong class="quote-total" aria-live="polite">{{ quote ? money(quote.price_minor) : "—" }}</strong>
        <p class="muted">{{ step < 2 ? 'Перед подтверждением рассчитаем цену по действующему тарифу.' : 'Цена фиксируется при создании. Оплата пока демонстрационная.' }}</p>
        <template v-if="step === 2">
          <button v-if="!pending" type="button" :disabled="busy" @click="calculateQuote">Рассчитать стоимость</button>
          <button class="primary" type="submit" :disabled="busy || (!pending && (!quote || !confirmed))">{{ busy ? 'Подождите…' : pending ? 'Повторить отправку' : 'Создать заявку' }}</button>
        </template>
      </aside>
    </form>
  </section>
</template>
