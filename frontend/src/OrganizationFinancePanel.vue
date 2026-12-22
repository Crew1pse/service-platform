<script setup lang="ts">
import { computed, onMounted, ref } from "vue";
import { request } from "./api";
import { money, minorUnits, type OrganizationFinance } from "./commerce";
import { displayDate } from "./planning";
import { payoutReceiptMessage, usePayoutRequest } from "./payoutDraft";

const props = defineProps<{ organizationId?: number; accountId?: number; admin?: boolean; owner?: boolean; payoutsOnly?: boolean }>();
const data = ref<OrganizationFinance | null>(null);
const amount = ref(0), busy = ref(false), error = ref(""), notice = ref("");
const base = computed(() => "/organizations/" + props.organizationId);
const { pending, submit } = usePayoutRequest(props.owner && props.organizationId !== undefined ? props.accountId : undefined, props.organizationId);
const stateNames = { requested: "На рассмотрении", paid: "Отмечена выплаченной", rejected: "Отклонена" };
async function load() {
  data.value = await request<OrganizationFinance>(props.admin ? "/organization-finance" : base.value + "/finance");
}
async function run(action: () => Promise<void>) {
  if (busy.value) return;
  busy.value = true; error.value = ""; notice.value = "";
  try { await action(); }
  catch (e) { error.value = e instanceof Error ? e.message : String(e); }
  finally { busy.value = false; }
}
function create() {
  void run(async () => {
    const receipt = await submit(minorUnits(amount.value));
    amount.value = 0;
    notice.value = payoutReceiptMessage(receipt);
    await load();
  });
}
function resolve(id: number, status: "paid" | "rejected") {
  if (!confirm(status === "paid" ? "Учесть выплату без реального перевода?" : "Отклонить заявку и освободить сумму?")) return;
  void run(async () => {
    await request("/organization-payouts/" + id, "PATCH", {status});
    await load(); notice.value = "Решение сохранено";
  });
}
onMounted(() => run(load));
</script>
<template>
  <section class="organization-finance">
    <div class="section-title"><h2>{{ admin ? "Финансы организаций" : "Финансы организации" }}</h2><button :disabled="busy" @click="run(load)">Обновить</button></div>
    <p class="notice">Демонстрационные начисления по завершённым бригадным заказам. Реальных переводов нет.</p>
    <p v-if="error" class="error" role="alert">{{ error }}</p><p v-if="notice" class="notice" role="status">{{ notice }}</p>
    <p v-if="busy && !data" class="muted">Загрузка…</p>
    <div v-if="owner && pending" class="notice pending-payout" role="status">
      <p>Проверка отправленной заявки организации на {{ money(pending.amount_minor) }}.</p>
      <button type="button" class="primary" :disabled="busy" @click="create">Повторить отправку выплаты</button>
    </div>
    <template v-if="data">
      <div class="metrics finance-metrics">
        <div><p>Начислено</p><strong>{{ money(data.totals.net_minor) }}</strong></div>
        <div><p>Доступно</p><strong>{{ money(data.totals.available_minor) }}</strong></div>
        <div><p>Зарезервировано</p><strong>{{ money(data.totals.requested_minor) }}</strong></div>
        <div><p>Учтено как выплаченное</p><strong>{{ money(data.totals.paid_minor) }}</strong></div>
      </div>
      <template v-if="!payoutsOnly">
        <h3>Начисления (последние 200)</h3>
        <article v-for="e in data.entries" :key="e.request_id">
          <div><strong>Бригадная заявка №{{ e.request_id }} · {{ e.provider_name }}</strong><p>{{ displayDate(e.created_at) }}</p><p class="muted">Стоимость {{ money(e.gross_minor) }}</p></div><strong>{{ money(e.net_minor) }}</strong>
        </article>
        <p v-if="!data.entries.length" class="muted">Начислений пока нет.</p>
      </template>
      <template v-if="!admin || payoutsOnly">
        <form v-if="owner && !pending" class="subpanel" @submit.prevent="create">
          <h3>Запросить выплату организации</h3>
          <label>Сумма, ₽<input type="number" min="0.01" step="0.01" :max="data.totals.available_minor/100" v-model.number="amount" required /></label>
          <button class="primary" :disabled="busy || data.totals.available_minor <= 0">Создать заявку</button>
        </form>
        <h3>Заявки на выплаты</h3>
        <article v-for="p in data.payouts" :key="p.id">
          <div><strong>№{{ p.id }} · {{ money(p.amount_minor) }}</strong><p>{{ admin ? p.organization_name + " · " : "" }}{{ stateNames[p.status] }}</p><p class="muted">{{ displayDate(p.created_at) }}</p></div>
          <div v-if="admin && p.status === 'requested'" class="actions"><button class="primary" :disabled="busy" @click="resolve(p.id,'paid')">Учесть выплату</button><button :disabled="busy" @click="resolve(p.id,'rejected')">Отклонить</button></div>
        </article>
        <p v-if="!data.payouts.length" class="muted">Заявок пока нет.</p>
      </template>
    </template>
  </section>
</template>
<style scoped>
.organization-finance { margin-top: 16px; }
.organization-finance .metrics { grid-template-columns: repeat(auto-fit,minmax(min(100%,150px),1fr)); }
</style>
