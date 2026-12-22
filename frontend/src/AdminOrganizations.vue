<script setup lang="ts">
import { onMounted, ref } from "vue";
import { request } from "./api";
import { appendPage, emptyPage, organizationNames, type Organization, type Page } from "./organizations";
const data = ref(emptyPage<Organization>()), busy = ref(false), error = ref("");
async function load(after = 0) {
  if (busy.value) return;
  busy.value = true; error.value = "";
  try {
    const page = await request<Page<Organization>>("/admin/organizations?after_id=" + after);
    data.value = after ? appendPage(data.value, page) : page;
  } catch (e) { error.value = e instanceof Error ? e.message : String(e); }
  finally { busy.value = false; }
}
onMounted(() => load());
</script>
<template>
  <section>
    <div class="section-title"><h2>Компании и бригады</h2><button :disabled="busy" @click="load()">Обновить</button></div>
    <p v-if="error" class="error" role="alert">{{ error }}</p>
    <p v-if="!busy && !data.items.length" class="muted">Организаций пока нет.</p>
    <article v-for="o in data.items" :key="o.id"><div><strong>{{ o.name }}</strong><p>{{ organizationNames[o.kind] }} · №{{ o.id }}</p></div><span>{{ o.status === 'active' ? "Активна" : "В архиве" }}</span></article>
    <button v-if="data.next_after_id" :disabled="busy" @click="load(data.next_after_id)">Загрузить ещё</button>
  </section>
</template>
