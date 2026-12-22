<script setup lang="ts">
import { computed, onMounted, ref } from "vue";
import { request } from "./api";
import { displayDate } from "./planning";
import type { Conversation, Ticket } from "./support";

const props = defineProps<{ admin: boolean; initialId?: number; orders: { id: number; title: string; status: string }[] }>();
const entries = ref<Ticket[]>([]), conversation = ref<Conversation | null>(null);
const filter = ref("all"), kind = ref<"support" | "dispute">("support"), subject = ref(""), body = ref(""), reply = ref("");
const orderId = ref<number | null>(null);
const busy = ref(false), error = ref(""), creating = ref(false);
const filtered = computed(() => entries.value.filter(t =>
  filter.value === "all" || t.kind === filter.value || t.status === filter.value));
async function run(fn: () => Promise<void>) {
  if (busy.value) return;
  busy.value = true; error.value = "";
  try { await fn(); } catch (e) { error.value = e instanceof Error ? e.message : String(e); }
  finally { busy.value = false; }
}
async function load() { entries.value = await request<Ticket[]>("/tickets"); }
async function open(id: number) {
  conversation.value = await request<Conversation>("/tickets/" + id);
  reply.value = "";
  creating.value = false;
}
function create() {
  void run(async () => {
    const data = await request<{id: number}>("/tickets", "POST", {
      kind: kind.value, subject: subject.value, body: body.value, order_id: orderId.value,
    });
    subject.value = ""; body.value = ""; orderId.value = null;
    await load(); await open(data.id);
  });
}
function send() {
  if (!conversation.value) return;
  const id = conversation.value.ticket.id;
  void run(async () => {
    await request("/tickets/" + id + "/messages", "POST", { body: reply.value });
    await open(id); await load();
  });
}
function close() {
  if (!conversation.value || !confirm("Закрыть обращение? После этого отправлять сообщения нельзя.")) return;
  const id = conversation.value.ticket.id;
  void run(async () => {
    await request("/tickets/" + id + "/close", "POST");
    await open(id); await load();
  });
}
function refresh() {
  void run(async () => { await load(); if (conversation.value) {
    conversation.value = await request<Conversation>("/tickets/" + conversation.value.ticket.id);
  } });
}
onMounted(() => run(async () => { await load(); if (props.initialId) await open(props.initialId); }));
</script>
<template>
  <section>
    <div class="section-title"><h2>{{ admin ? "Обращения пользователей" : "Мои обращения" }}</h2><div class="actions">
      <button v-if="!admin" class="primary" :disabled="busy" @click="creating = !creating; conversation = null">Новое обращение</button>
      <button :disabled="busy" @click="refresh">Обновить</button>
    </div></div>
    <p v-if="error" class="error" role="alert">{{ error }}</p>
    <form v-if="creating && !admin" class="subpanel" @submit.prevent="create">
      <label>Тип<select v-model="kind"><option value="support">Вопрос поддержки</option><option value="dispute">Спор по заказу</option></select></label>
      <label>Заказ<select v-model="orderId" :required="kind === 'dispute'">
        <option :value="null" :disabled="kind === 'dispute'">Без заказа</option>
        <option v-for="o in orders" :key="o.id" :value="o.id">#{{ o.id }} {{ o.title }}</option>
      </select></label>
      <label>Тема<input v-model.trim="subject" required maxlength="160" /></label>
      <label>Описание<textarea v-model.trim="body" required maxlength="3000" rows="4" /></label>
      <button class="primary" :disabled="busy || (kind === 'dispute' && orderId == null)">Отправить</button>
    </form>
    <template v-if="conversation">
      <div class="subpanel">
        <div class="section-title"><h3>#{{ conversation.ticket.id }} {{ conversation.ticket.subject }}</h3>
          <button type="button" :disabled="busy" @click="conversation = null">К списку</button>
        </div>
        <p class="muted">{{ conversation.ticket.kind === 'dispute' ? "Спор" : "Поддержка" }} · {{ conversation.ticket.status === 'open' ? "Открыто" : "Закрыто" }} · {{ conversation.ticket.order_id ? "Заказ #"+conversation.ticket.order_id : "Без заказа" }}</p>
        <div class="ticket-thread">
          <div v-for="item in conversation.messages" :key="item.id" class="ticket-message" :class="{ 'staff-message': item.role === 'admin' }">
            <strong>{{ item.sender }}{{ item.role === 'admin' ? " · Поддержка" : "" }}</strong>
            <p class="muted">{{ displayDate(item.created_at) }}</p>
            <p class="ticket-body">{{ item.body }}</p>
          </div>
        </div>
        <form v-if="conversation.ticket.status === 'open'" @submit.prevent="send">
          <label>Сообщение<textarea v-model.trim="reply" required maxlength="3000" rows="3" /></label>
          <div class="actions"><button class="primary" :disabled="busy">Отправить</button>
            <button type="button" v-if="admin" :disabled="busy" @click="close">Закрыть обращение</button>
          </div>
        </form>
        <p v-else class="muted">Обращение закрыто.</p>
      </div>
    </template>
    <template v-else>
      <label>Фильтр<select v-model="filter"><option value="all">Все</option><option value="open">Открытые</option><option value="closed">Закрытые</option><option value="dispute">Споры</option><option value="support">Поддержка</option></select></label>
      <article v-for="t in filtered" :key="t.id">
        <div><strong>#{{ t.id }} {{ t.subject }}</strong><p>{{ admin ? t.owner+" · " : "" }}{{ t.kind === "dispute" ? "Спор" : "Поддержка" }} · {{ t.status === "open" ? "Открыто" : "Закрыто" }}</p><p class="muted">{{ displayDate(t.updated_at) }}</p></div>
        <button :disabled="busy" @click="run(() => open(t.id))">Открыть</button>
      </article>
      <p v-if="!filtered.length && !busy" class="muted">Обращений пока нет.</p>
    </template>
  </section>
</template>
