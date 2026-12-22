<script setup lang="ts">
import { computed, nextTick, onUnmounted, ref, watch } from "vue";
import type { Account } from "./accounts";
import { money } from "./commerce";
import { competencies } from "./matching";
import { displayDate, skills } from "./planning";
import { orderLabels, progress, statusTone, offerSeconds, type Order } from "./orders";
import ReviewForm from "./ReviewForm.vue";
import OrderHistory from "./OrderHistory.vue";
import OrderChat from "./OrderChat.vue";
import OrderPhotos from "./OrderPhotos.vue";
import ProgressEstimate from "./ProgressEstimate.vue";
import { chatAvailable } from "./orderChat";
import { providerLabels } from "./providers";

const props = defineProps<{
  orders: Order[];
  role: Account["role"];
  busy: boolean;
  requestedId?: number;
  requestedChatId?: number;
}>();
const emit = defineEmits<{
  change: [order: Order, status: string, executorEmail?: string];
  automatic: [order: Order];
  refresh: [];
}>();
const selectedId = ref<number | null>(null);
const executorEmail = ref("");
watch(selectedId, () => { executorEmail.value = ""; }, { flush: "sync" });
const mobileDetail = ref(false);
const detailHeading = ref<HTMLElement | null>(null);
const list = ref<HTMLElement | null>(null);
function onSmallScreen() { return typeof window !== "undefined" && window.matchMedia("(max-width: 900px)").matches; }
function selectOrder(id: number) {
  selectedId.value = id;
  mobileDetail.value = true;
  if (onSmallScreen()) void nextTick(() => detailHeading.value?.focus());
}
function backToList() {
  mobileDetail.value = false;
  void nextTick(() => list.value?.querySelector<HTMLElement>('[aria-pressed="true"]')?.focus());
}
watch(() => props.requestedId, id => {
  if (id) selectOrder(id);
}, { immediate: true });
watch(() => props.orders, orders => {
  if (!orders.some(o => o.id === selectedId.value)) {
    if (orders.some(o => o.id === props.requestedId)) selectOrder(props.requestedId!);
    else { selectedId.value = orders[0]?.id ?? null; mobileDetail.value = false; }
  }
}, { immediate: true });
const selected = computed(() => props.orders.find(o => o.id === selectedId.value));
watch([() => selected.value?.status, () => selected.value?.offer_attempts], () => { executorEmail.value = ""; }, { flush: "sync" });
const now = ref(Date.now());
let countdown: ReturnType<typeof setInterval> | undefined;
const deadline = computed(() => props.role === "executor" && selected.value?.status === "offered" ? selected.value.offer_expires_at : null);
const secondsLeft = computed(() => offerSeconds(deadline.value, now.value));
watch(deadline, value => {
  if (countdown !== undefined) clearInterval(countdown);
  countdown = undefined;
  now.value = Date.now();
  if (value) countdown = setInterval(() => { now.value = Date.now(); }, 1000);
}, { immediate: true });
onUnmounted(() => { if (countdown !== undefined) clearInterval(countdown); });
const expired = computed(() => secondsLeft.value === 0);
const deadlineText = computed(() => {
  const seconds = secondsLeft.value ?? 0;
  return Math.floor(seconds / 60) + ":" + String(seconds % 60).padStart(2, "0");
});
const canAssign = computed(() => /^[^\s@]+@[^\s@]+$/.test(executorEmail.value.trim()));
const stage = computed(() => selected.value ? progress.indexOf(selected.value.status) : -1);
const stages = [
  { title: "Заявка", at: 0 }, { title: "Назначение", at: 2 },
  { title: "Выезд", at: 3 }, { title: "Работы", at: 5 }, { title: "Готово", at: 7 },
];
const nextAction = computed(() => {
  if (!selected.value) return null;
  const status = selected.value.status;
  if (props.role === "executor") {
    const transitions: Record<string, [string, string]> = {
      offered: ["accepted", "Принять заявку"], accepted: ["on_the_way", "Выехать"],
      on_the_way: ["arrived", "Подтвердить прибытие"], arrived: ["in_progress", "Начать работы"],
      in_progress: ["awaiting_confirmation", "Завершить работы"]
    };
    return transitions[status] ?? null;
  }
  if (props.role === "client" && status === "awaiting_confirmation") return ["completed", "Подтвердить выполнение"];
  if (props.role === "admin" && status === "created") return ["offered", "Назначить мастера"];
  return null;
});
function performAction() {
  const order = selected.value;
  const action = nextAction.value;
  if (!order || !action || props.busy || expired.value) return;
  if (props.role === "admin") {
    if (!canAssign.value) return;
    emit("change", order, action[0], executorEmail.value.trim());
  } else emit("change", order, action[0]);
}
</script>

<template>
  <div v-if="orders.length && selected" class="order-workspace" :class="{ 'mobile-detail-open': mobileDetail }">
    <div ref="list" class="order-list" aria-label="Список заявок">
      <button v-for="order in orders" :key="order.id" class="order-row"
              :class="{ 'is-selected': selectedId === order.id }" :aria-pressed="selectedId === order.id"
              @click="selectOrder(order.id)">
        <span class="order-row-top"><span class="muted">#{{ order.id }} · {{ skills[order.skill] }}</span><span class="status-pill" :data-tone="statusTone(order.status)">{{ orderLabels[order.status] || order.status }}</span></span>
        <strong>{{ order.title }}</strong>
        <span class="order-address">{{ order.address }}</span>
        <span class="order-row-bottom"><span class="muted">{{ displayDate(order.planned_start || order.window_start) }}</span><b>{{ money(order.price_minor) }}</b></span>
      </button>
    </div>
    <div :key="selected.id" class="order-detail">
      <button class="text-button mobile-order-back" @click="backToList">← К списку заявок</button>
      <div class="section-title">
        <div><p class="muted">Заявка #{{ selected.id }}</p><h2 ref="detailHeading" tabindex="-1">{{ selected.title }}</h2></div>
        <span class="status-pill" :data-tone="statusTone(selected.status)">{{ orderLabels[selected.status] || selected.status }}</span>
      </div>
      <ol v-if="stage >= 0" class="order-progress" aria-label="Этапы работы">
        <li v-for="(step, index) in stages" :key="step.at" :class="{ done: stage >= step.at }" :aria-current="stage >= step.at && (index === stages.length-1 || stage < stages[index+1].at) ? 'step' : undefined"><span></span>{{ step.title }}</li>
      </ol>
      <div class="detail-block">
        <h3>Детали заказа</h3>
        <dl class="detail-grid">
          <div><dt>Адрес</dt><dd>{{ selected.address }}</dd></div>
          <div><dt>Категория</dt><dd>{{ skills[selected.skill] }}</dd></div>
          <div><dt>Начало окна</dt><dd>{{ displayDate(selected.window_start) }}</dd></div>
          <div><dt>Конец окна</dt><dd>{{ displayDate(selected.window_end) }}</dd></div>
          <div><dt>Длительность</dt><dd>{{ selected.duration_minutes }} мин</dd></div>
          <div><dt>Время визита</dt><dd>{{ displayDate(selected.planned_start) }}</dd></div>
          <div><dt>Мастер</dt><dd>{{ selected.executor || "Не назначен" }}</dd></div>
          <div><dt>Предпочтение клиента</dt><dd>{{ providerLabels[selected.provider_preference || "solo"] }}</dd></div>
          <div><dt>Тип назначенного исполнителя</dt><dd>{{ selected.provider_kind ? providerLabels[selected.provider_kind] : (selected.executor ? "Не указан" : "Не назначен") }}</dd></div>
          <div v-if="selected.provider_kind && selected.provider_kind !== 'solo' && selected.provider_name"><dt>Поставщик</dt><dd>{{ selected.provider_name }}</dd></div>
          <div v-if="selected.competency"><dt>Компетенция</dt><dd>{{ competencies[selected.competency]?.label || selected.competency }}</dd></div>
        </dl>
        <p v-if="selected.description" class="order-description">{{ selected.description }}</p>
      </div>
      <div v-if="selected.status === 'created'" class="detail-block matching-callout">
        <h3>Подбор мастера</h3>
        <p>{{ selected.auto_match ? 'Автоматический подбор включён' : 'Ручное назначение' }}</p>
        <p v-if="selected.auto_match" class="muted">Попытки: {{ selected.offer_attempts }}/5 · проверка {{ displayDate(selected.last_match_attempt) }}</p>
        <p v-if="selected.auto_match && selected.offer_attempts >= 5" class="notice">Лимит предложений достигнут. Ожидается ручное назначение диспетчером.</p>
        <p v-else-if="selected.auto_match && selected.last_match_attempt" class="muted">Подходящий мастер пока не подтвердил заказ. При необходимости обратитесь в поддержку.</p>
        <p v-else-if="selected.auto_match" class="muted">Заявка поставлена в очередь автоматического подбора.</p>
        <button v-if="role !== 'executor'" :disabled="busy" @click="emit('automatic', selected)">{{ selected.auto_match ? "Остановить автоподбор" : "Включить автоподбор" }}</button>
      </div>
      <div v-if="selected.status === 'offered' && selected.offer_expires_at" :class="expired ? 'error' : 'notice'">
        <p>{{ role === "executor" ? "Ответить до" : "Ожидается ответ мастера до" }} {{ displayDate(selected.offer_expires_at) }}</p>
        <p v-if="secondsLeft !== null && !expired">Осталось: <strong>{{ deadlineText }}</strong></p>
        <p v-if="expired" role="status">Время предложения истекло. Обновите заявку.</p>
        <button v-if="expired" :disabled="busy" @click="emit('refresh')">Обновить статус</button>
      </div>
      <div class="detail-block amount-line">
        <div><span class="muted">Стоимость</span><strong>{{ money(selected.price_minor) }}</strong></div>
        <div v-if="role === 'executor' && selected.net_minor != null"><span class="muted">Начисление после подтверждения</span><strong>{{ money(selected.net_minor) }}</strong></div>
      </div>
      <label v-if="role === 'admin' && selected.status === 'created'">Email исполнителя
        <input v-model.trim="executorEmail" type="email" placeholder="Email исполнителя" maxlength="120" autocomplete="off" :disabled="busy" />
      </label>
      <p v-if="role === 'executor' && selected.status === 'accepted'" class="notice">Выполняйте визиты по расписанию. Для выезда сначала завершите предыдущий заказ.</p>
      <div class="actions order-actions">
        <button v-if="role === 'admin' && selected.status === 'offered'" :disabled="busy" @click="emit('change', selected, 'created')">Вернуть в подбор</button>
        <button v-if="role === 'executor' && selected.status === 'offered'" :disabled="busy" @click="emit('change', selected, 'created')">Отклонить</button>
        <button v-if="(role === 'admin' && ['created', 'offered', 'accepted'].includes(selected.status)) || (role === 'client' && ['created', 'offered'].includes(selected.status))" class="danger-button" :disabled="busy" @click="emit('change', selected, 'cancelled')">Отменить</button>
        <button v-if="nextAction" class="primary" :disabled="busy || (role === 'admin' && !canAssign) || (role === 'executor' && selected.status === 'offered' && expired)" @click="performAction">{{ nextAction[1] }}</button>
      </div>
      <ProgressEstimate v-if="role === 'executor' && selected.status === 'in_progress'" :key="selected.id" :order-id="selected.id" :initial="selected.estimated_finish_at" @saved="emit('refresh')" />
      <p v-else-if="selected.status === 'in_progress' && selected.estimated_finish_at" class="notice">Ориентировочное окончание: {{ displayDate(selected.estimated_finish_at) }}</p>
      <OrderChat v-if="role !== 'admin' && selected.executor && chatAvailable(selected.status)" :key="selected.id" :order-id="selected.id" :initially-open="requestedChatId === selected.id" />
      <OrderPhotos :key="'photos-'+selected.id" :order-id="selected.id" :status="selected.status" />
      <OrderHistory :order-id="selected.id" :status="selected.status" />
      <p v-if="selected.review_rating != null">Отзыв: {{ selected.review_rating }}/5 · {{ selected.review_comment }}</p>
      <ReviewForm v-if="role === 'client' && selected.status === 'completed' && selected.review_rating == null" :order-id="selected.id" @saved="emit('refresh')" />

    </div>
  </div>
  <div v-else class="empty-state" role="status">
    <span class="empty-symbol" aria-hidden="true">▤</span><h3>{{ busy ? "Загрузка заявок…" : "Нет подходящих заявок" }}</h3>
    <p v-if="!busy" class="muted">Попробуйте изменить фильтры или обновить список.</p>
  </div>
</template>
