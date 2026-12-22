<script setup lang="ts">
import { computed, nextTick, onUnmounted, ref, watch } from "vue";
import { ApiError, request } from "./api";
import { liveConnected, subscribeLive } from "./liveEvents";
import { displayDate } from "./planning";
import { newRequestKey } from "./orderDraft";
import { chatPath, mergeChatMessages, type ChatDraft, type ChatMessage, type ChatPage } from "./orderChat";

const props = defineProps<{ orderId: number; initiallyOpen?: boolean }>();
const open = ref(false);
const messages = ref<ChatMessage[]>([]);
const writable = ref(false);
const ready = ref(false);
const hasHistory = ref(false);
const loading = ref(false);
const sending = ref(false);
const unavailable = ref(false);
const error = ref("");
const sendError = ref("");
const body = ref("");
const draft = ref<ChatDraft>();
const stream = ref<HTMLElement>();
const length = computed(() => Array.from(body.value.trim()).length);
let disposed = false;
let generation = 0;
let cursor = 0;
let refreshPending = false;
let timer: ReturnType<typeof setTimeout> | undefined;

function stopTimer() {
  if (timer !== undefined) clearTimeout(timer);
  timer = undefined;
}
function schedule(delay = writable.value && !liveConnected() ? 3000 : 15000) {
  stopTimer();
  if (open.value && !disposed && !unavailable.value) timer = setTimeout(() => { void refresh(); }, delay);
}
function nearBottom() {
  const node = stream.value;
  return !node || node.scrollHeight - node.clientHeight - node.scrollTop < 80;
}
async function scrollBottom() {
  await nextTick();
  if (stream.value && typeof stream.value.scrollTo === "function") stream.value.scrollTo({ top: stream.value.scrollHeight });
}
function revoke() {
  stopTimer();
  generation++;
  messages.value = []; body.value = ""; draft.value = undefined;
  ready.value = false; hasHistory.value = false; writable.value = false;
  unavailable.value = true; loading.value = false; sending.value = false;
}
function errorText(e: unknown) { return e instanceof Error ? e.message : "Не удалось связаться с сервером"; }

async function refresh(older = false) {
  if (disposed || !open.value || loading.value || unavailable.value || (older && !hasHistory.value)) return;
  stopTimer();
  if (!older && ready.value && typeof document !== "undefined" && document.hidden) { schedule(); return; }
  const token = generation;
  const first = !ready.value;
  const follow = first || (!older && nearBottom());
  const oldHeight = stream.value?.scrollHeight ?? 0;
  let delay: number | undefined;
  loading.value = true;
  try {
    const page = await request<ChatPage>(chatPath(props.orderId, older ? { before: messages.value[0].id } : cursor ? { after: cursor } : undefined));
    if (disposed || token !== generation) return;
    if (first || older || cursor === 0) hasHistory.value = page.has_more;
    if (!older && page.messages.length) cursor = Math.max(cursor, ...page.messages.map(m => m.id));
    messages.value = mergeChatMessages(messages.value, page.messages);
    writable.value = page.writable;
    ready.value = true;
    error.value = "";
    if (!older && !first && page.has_more) delay = 50;
    if (follow) await scrollBottom();
    else if (older) {
      await nextTick();
      if (stream.value) stream.value.scrollTop += stream.value.scrollHeight - oldHeight;
    }
  } catch (e) {
    if (disposed || token !== generation) return;
    error.value = errorText(e);
    if (e instanceof ApiError && [401,403,404,409].includes(e.status)) revoke();
  } finally {
    if (!disposed && token === generation) {
      loading.value = false;
      if (refreshPending) { refreshPending = false; delay = 50; }
      schedule(delay);
    }
  }
}

async function send() {
  if (disposed || !open.value || !ready.value || !writable.value || sending.value || length.value < 1 || length.value > 2000) return;
  sendError.value = "";
  if (!draft.value) {
    try { draft.value = { request_key: newRequestKey(), body: body.value.trim() }; }
    catch { sendError.value = "Не удалось создать безопасный ключ сообщения."; return; }
  }
  const token = generation;
  sending.value = true;
  try {
    const sent = await request<ChatMessage>(chatPath(props.orderId), "POST", draft.value);
    if (disposed || token !== generation) return;
    messages.value = mergeChatMessages(messages.value, [sent]);
    // The polling cursor advances only from GET responses: an incoming
    // message committed before this POST must never be skipped.
    body.value = ""; draft.value = undefined;
    await scrollBottom();
    void refresh();
  } catch (e) {
    if (disposed || token !== generation) return;
    sendError.value = errorText(e);
    if (e instanceof ApiError) {
      if ([401,403,404].includes(e.status)) revoke();
      if ([400,409,422].includes(e.status)) {
        draft.value = undefined;
        if (e.status === 409) void refresh();
      }
    }
  } finally {
    if (!disposed && token === generation) sending.value = false;
  }
}
function toggle(value: boolean) {
  if (disposed || value === open.value) return;
  open.value = value;
  if (value) {
    if (unavailable.value) { unavailable.value = false; cursor = 0; }
    void refresh();
  } else stopTimer();
}
watch(() => props.initiallyOpen, value => { if (value) toggle(true); }, { immediate: true });
const unsubscribe = subscribeLive(() => {
  if (!open.value || unavailable.value || disposed) return;
  if (loading.value) refreshPending = true;
  else void refresh();
});
onUnmounted(() => { disposed = true; generation++; unsubscribe(); stopTimer(); });
</script>

<template>
  <div class="detail-block order-chat">
    <div class="section-title chat-heading">
      <div><h3>Чат по заказу</h3><p class="muted">Переписку видят только клиент и назначенный мастер.</p></div>
      <button type="button" :aria-expanded="open" @click="toggle(!open)">{{ open ? 'Свернуть' : 'Открыть чат' }}</button>
    </div>
    <template v-if="open">
      <p v-if="error" class="error" role="alert">{{ error }}</p>
      <div v-if="unavailable" class="actions"><button type="button" @click="unavailable = false; cursor = 0; refresh()">Проверить доступ</button></div>
      <p v-else-if="!ready && loading" class="muted" role="status">Загрузка переписки…</p>
      <template v-if="ready">
        <p v-if="!writable" class="muted">Заказ закрыт. История доступна для чтения.</p>
        <div ref="stream" class="chat-stream" aria-label="Сообщения по заказу" role="log" aria-live="polite">
          <button v-if="hasHistory" class="chat-history" :disabled="loading" @click="refresh(true)">Предыдущие сообщения</button>
          <p v-if="!messages.length" class="chat-empty muted">Сообщений пока нет. Здесь можно согласовать детали визита.</p>
          <div v-for="message in messages" :key="message.id" class="chat-bubble" :class="{ mine: message.mine }">
            <div class="chat-meta"><strong>{{ message.mine ? 'Вы' : message.sender }}</strong><time :datetime="message.created_at">{{ displayDate(message.created_at) }}</time></div>
            <p>{{ message.body }}</p>
          </div>
        </div>
        <form v-if="writable" class="chat-compose" @submit.prevent="send">
          <label>Сообщение<textarea v-model="body" rows="2" maxlength="2000" placeholder="Напишите сообщение…" :disabled="sending || !!draft" required /></label>
          <p v-if="sendError" role="alert" class="error">{{ sendError }}</p>
          <p v-if="draft && !sending" class="muted">Отправка не подтверждена. Повторите её с тем же ключом.</p>
          <div class="actions chat-send"><span class="muted">{{ length }}/2000</span><button class="primary" :disabled="sending || length < 1 || length > 2000">{{ sending ? 'Отправка…' : draft ? 'Повторить отправку' : 'Отправить' }}</button></div>
        </form>
        <button type="button" class="text-button chat-refresh" :disabled="loading" @click="refresh()">Обновить сообщения</button>
      </template>
    </template>
  </div>
</template>
