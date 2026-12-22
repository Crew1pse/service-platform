<script setup lang="ts">
import { onMounted, ref } from "vue";
import { request } from "./api";
import type { Commission, OrganizationRate } from "./commerce";
const settings = ref<Commission | null>(null), percent = ref(0);
const crewRate = ref<OrganizationRate | null>(null), orgPercent = ref(0);
const busy = ref(false), error = ref(""), notice = ref("");
async function run(fn: () => Promise<void>) {
  if (busy.value) return;
  busy.value = true; error.value = ""; notice.value = "";
  try { await fn(); } catch (e) { error.value = e instanceof Error ? e.message : String(e); }
  finally { busy.value = false; }
}
async function load() {
  settings.value = await request<Commission>("/commerce/commission");
  percent.value = settings.value.commission_bps / 100;
  crewRate.value = await request<OrganizationRate>("/commerce/crew-rate");
  orgPercent.value = crewRate.value.organization_bps / 100;
}
function save() {
  void run(async () => {
    if (!settings.value) return;
    settings.value = await request<Commission>("/commerce/commission", "PUT",
      { commission_bps: Math.round(percent.value * 100), revision: settings.value.revision });
    notice.value = "Комиссия сохранена";
  });
}
function saveOrgRate() {
  void run(async () => {
    if (!crewRate.value) return;
    crewRate.value = await request<OrganizationRate>("/commerce/crew-rate", "PUT",
      { organization_bps: Math.round(orgPercent.value*100), revision: crewRate.value.revision });
    notice.value = "Доля организации сохранена";
  });
}
onMounted(() => run(load));
</script>
<template>
  <section>
    <h2>Комиссия платформы</h2>
    <p class="muted">Доля стоимости нового заказа. Заказы с уже рассчитанной стоимостью не пересчитываются.</p>
    <p class="error" v-if="error" role="alert">{{ error }}</p><p v-if="notice" class="notice">{{ notice }}</p>
    <form v-if="settings" @submit.prevent="save">
      <label>Комиссия, %<input v-model.number="percent" type="number" min="0" max="50" step="0.01" required /></label>
      <div class="actions"><button class="primary" :disabled="busy">Сохранить</button><button type="button" @click="run(load)" :disabled="busy">Обновить</button></div>
    </form>
    <button v-else @click="run(load)" :disabled="busy">Загрузить настройки</button>
    <form v-if="crewRate" class="subpanel" @submit.prevent="saveOrgRate">
      <h3>Доля организации по бригадным заказам</h3>
      <p class="muted">Процент от остатка после комиссии платформы. Остальную сумму получает мастер соответствующей позиции.</p>
      <label>Доля организации, %<input v-model.number="orgPercent" type="number" min="0" max="50" step="0.01" required /></label>
      <button class="primary" :disabled="busy">Сохранить долю</button>
    </form>
  </section>
</template>
