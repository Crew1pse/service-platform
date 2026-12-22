<script setup lang="ts">
import { onMounted, ref } from "vue";
import OrganizationFinancePanel from "./OrganizationFinancePanel.vue";
import IncomeChart from "./IncomeChart.vue";
import { request } from "./api";
import { money, minorUnits, type Finance, type Payout } from "./commerce";
import { displayDate } from "./planning";
import { payoutReceiptMessage, usePayoutRequest } from "./payoutDraft";
const props = defineProps<{ admin: boolean; payouts: boolean; accountId: number }>();
const finance = ref<Finance | null>(null), requests = ref<Payout[]>([]);
const amount = ref(0), busy = ref(false), error = ref(""), notice = ref("");
const { pending, submit } = usePayoutRequest(props.admin ? undefined : props.accountId);
const stateNames = { requested: "На рассмотрении", paid: "Отмечена выплаченной", rejected: "Отклонена" };
async function load() {
  const [f, p] = await Promise.all([request<Finance>("/finance"), request<Payout[]>("/payouts")]);
  finance.value = f;
  requests.value = p;
}
async function run(fn: () => Promise<void>) {
  if (busy.value) return;
  busy.value = true; error.value = ""; notice.value = "";
  try { await fn(); } catch (e) { error.value = e instanceof Error ? e.message : String(e); }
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
function resolve(p: Payout, status: "paid" | "rejected") {
  if (!confirm(status === "paid" ? "Отметить выплату в демонстрационном учёте? Реальный перевод не будет выполнен." : "Отклонить заявку и вернуть сумму на доступный баланс?")) return;
  void run(async () => {
    await request("/payouts/" + p.id, "PATCH", { status });
    await load(); notice.value = "Решение сохранено";
  });
}
onMounted(() => run(load));
</script>
<template>
  <section>
    <div class="section-title"><h2>{{ payouts ? "Заявки на выплаты" : "Начисления" }}</h2><button @click="run(load)" :disabled="busy">Обновить</button></div>
    <p class="notice">Демонстрационный учёт: реальная оплата и банковские переводы не подключены.</p>
    <p v-if="error" class="error" role="alert">{{ error }}</p><p v-if="notice" class="notice">{{ notice }}</p>
    <p v-if="busy && !finance" role="status" class="muted">Загрузка финансовых данных…</p>
    <div v-if="payouts && pending" class="notice pending-payout" role="status">
      <p>Проверка отправленной заявки на {{ money(pending.amount_minor) }}. Повторный запрос с тем же ключом не создаст новую выплату.</p>
      <button type="button" class="primary" :disabled="busy" @click="create">Повторить отправку выплаты</button>
    </div>
    <template v-if="finance">
      <div class="metrics finance-metrics">
        <div><p>Стоимость выполненных заказов</p><strong>{{ money(finance.totals.gross_minor) }}</strong></div>
        <div><p>Комиссия платформы</p><strong>{{ money(finance.totals.commission_minor) }}</strong></div>
        <div><p>Доля организаций</p><strong>{{ money(finance.totals.organization_minor ?? 0) }}</strong></div>
        <div><p>Начислено исполнителям</p><strong>{{ money(finance.totals.net_minor) }}</strong></div>
        <div><p>Доступно к выплате</p><strong>{{ money(finance.totals.available_minor) }}</strong></div>
        <div><p>Зарезервировано</p><strong>{{ money(finance.totals.requested_minor) }}</strong></div>
        <div><p>Учтено как выплаченное</p><strong>{{ money(finance.totals.paid_minor) }}</strong></div>
      </div>
      <template v-if="payouts">
        <form v-if="!admin && !pending" class="subpanel" @submit.prevent="create">
          <h3>Запросить выплату</h3>
          <label>Сумма, ₽<input type="number" step="0.01" min="0.01" :max="finance.totals.available_minor/100" v-model.number="amount" required /></label>
          <button :disabled="busy || finance.totals.available_minor <= 0" class="primary">Создать заявку</button>
        </form>
        <article v-for="p in requests" :key="p.id">
          <div><strong>#{{ p.id }} · {{ money(p.amount_minor) }}</strong><p>{{ admin ? p.executor + " · " : "" }}{{ stateNames[p.status] }}</p><p class="muted">{{ displayDate(p.created_at) }}</p></div>
          <div v-if="admin && p.status === 'requested'" class="actions">
            <button :disabled="busy" class="primary" @click="resolve(p, 'paid')">Учесть выплату</button>
            <button :disabled="busy" @click="resolve(p, 'rejected')">Отклонить</button>
          </div>
        </article>
        <p v-if="!requests.length" class="muted">Заявок пока нет.</p>
      </template>
      <template v-else>
        <IncomeChart :entries="finance.entries" />
        <h3>История начислений (до 200 последних)</h3>
        <article v-for="s in finance.entries" :key="`${s.source ?? 'order'}:${s.order_id}:${s.position ?? 0}`">
          <div><strong>{{ s.source === "crew" ? "Бригадная заявка" : "Заказ" }} №{{ s.order_id }} {{ s.title }}</strong><p>{{ admin ? s.executor + " · " : "" }}{{ displayDate(s.created_at) }}</p><p class="muted">Стоимость {{ money(s.gross_minor) }} · комиссия {{ money(s.commission_minor) }}<template v-if="s.organization_minor"> · организации {{ money(s.organization_minor) }}</template></p></div>
          <strong>{{ money(s.net_minor) }}</strong>
        </article>
        <p v-if="!finance.entries.length" class="muted">Начислений пока нет.</p>
      </template>
    </template>
  </section>
  <OrganizationFinancePanel v-if="admin" :admin="true" :payouts-only="payouts" />
</template>
