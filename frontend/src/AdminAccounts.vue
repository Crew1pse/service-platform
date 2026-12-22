<script setup lang="ts">
import { computed, onMounted, ref } from "vue";
import { request } from "./api";
import { roleNames, type AccountSummary } from "./accounts";
const accounts = ref<AccountSummary[]>([]);
const filter = ref("all"), query = ref(""), busy = ref(false), error = ref(""), notice = ref("");
const shown = computed(() => accounts.value.filter(a =>
  (filter.value === "all" || (filter.value === "pending" ? a.role === "executor" && !a.approved : a.role === filter.value)) &&
  (a.name + " " + a.email).toLowerCase().includes(query.value.toLowerCase())));
async function run(action: () => Promise<void>) {
  if (busy.value) return;
  busy.value = true; error.value = ""; notice.value = "";
  try { await action(); } catch (e) { error.value = e instanceof Error ? e.message : String(e); }
  finally { busy.value = false; }
}
async function load() { accounts.value = await request<AccountSummary[]>("/admin/accounts"); }
function approve(a: AccountSummary) {
  void run(async () => {
    await request("/admin/accounts/" + a.id + "/approve", "POST");
    await load();
    notice.value = "Доступ исполнителя одобрен";
  });
}
onMounted(() => run(load));
</script>
<template>
  <section>
    <h2>Пользователи и доступ</h2>
    <p class="muted">Показано до 200 аккаунтов. Роли фиксированы; создание администраторов через регистрацию недоступно.</p>
    <p class="error" v-if="error" role="alert">{{ error }}</p>
    <p class="notice" v-if="notice" role="status">{{ notice }}</p>
    <div class="filters">
      <input v-model="query" placeholder="Поиск по имени или почте" aria-label="Поиск пользователей" />
      <select v-model="filter" aria-label="Фильтр по роли">
        <option value="all">Все аккаунты</option><option value="pending">Ожидают одобрения</option>
        <option v-for="(label, key) in roleNames" :key="key" :value="key">{{ label }}</option>
      </select>
      <button :disabled="busy" @click="run(load)">Обновить список</button>
    </div>
    <article v-for="a in shown" :key="a.id">
      <div><strong>{{ a.name }}</strong><p>{{ a.email }} · {{ roleNames[a.role] }}</p>
        <p class="muted">{{ a.email_verified ? "Почта подтверждена" : "Почта не подтверждена" }} · {{ a.approved ? "Доступ разрешён" : "Ожидает одобрения" }}</p>
      </div>
      <button v-if="a.role === 'executor' && a.email_verified && !a.approved" :disabled="busy" class="primary" @click="approve(a)">Одобрить</button>
    </article>
    <p v-if="!shown.length && !busy" class="muted">Нет подходящих аккаунтов.</p>
  </section>
</template>
