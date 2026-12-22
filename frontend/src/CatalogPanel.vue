<script setup lang="ts">
import { computed, onMounted, ref } from "vue";
import { request } from "./api";
import { money, minorUnits, type Service } from "./commerce";
import { skills, type Skill } from "./planning";
import { filterServices } from "./serviceSearch";

const props = defineProps<{ admin: boolean; tariffs?: boolean }>();
const emit = defineEmits<{ selected: [service: Service] }>();
const entries = ref<Service[]>([]);
const category = ref<Skill | "">("");
const query = ref("");
const busy = ref(false), error = ref(""), notice = ref("");
const editor = ref<Service | null>(null);
const base = ref(0), hourly = ref(0);
const filtered = computed(() => filterServices(
  props.admin ? entries.value : entries.value.filter(s => s.active), query.value, category.value,
));
function clearFilters() { query.value = ""; category.value = ""; }
async function run(action: () => Promise<void>) {
  if (busy.value) return;
  busy.value = true; error.value = ""; notice.value = "";
  try { await action(); } catch (e) { error.value = e instanceof Error ? e.message : String(e); }
  finally { busy.value = false; }
}
async function load() { entries.value = await request<Service[]>("/catalog"); }
function edit(s?: Service) {
  editor.value = s ? { ...s } : { id: 0, name: "", description: "", skill: "general", base_minor: 0, hourly_minor: 0, active: true, revision: 0 };
  base.value = (s?.base_minor ?? 0) / 100;
  hourly.value = (s?.hourly_minor ?? 0) / 100;
}
function save() {
  const s = editor.value;
  if (!s) return;
  void run(async () => {
    await request(s.id ? "/catalog/" + s.id : "/catalog", s.id ? "PUT" : "POST", {
      ...s, base_minor: minorUnits(base.value), hourly_minor: minorUnits(hourly.value),
    });
    editor.value = null;
    await load();
    notice.value = "Услуга сохранена";
  });
}
onMounted(() => run(load));
</script>
<template>
  <section>
    <div class="section-title">
      <h2>{{ tariffs ? "Тарифы услуг" : "Каталог услуг" }}</h2>
      <button v-if="admin && !tariffs" :disabled="busy" class="primary" @click="edit()">Добавить услугу</button>
    </div>
    <p v-if="tariffs" class="muted">Цена = базовая стоимость + почасовой тариф × длительность. Изменения не влияют на оформленные заказы.</p>
    <p v-if="error" class="error" role="alert">{{ error }}</p>
    <p v-if="notice" class="notice" role="status">{{ notice }}</p>
    <form v-if="editor" class="subpanel" @submit.prevent="save">
      <h3>{{ editor.id ? "Редактирование" : "Новая услуга" }}</h3>
      <template v-if="!tariffs">
        <label>Название<input v-model.trim="editor.name" maxlength="120" required /></label>
        <label>Описание<textarea v-model.trim="editor.description" maxlength="1000" /></label>
        <label>Категория<select v-model="editor.skill"><option v-for="(label, key) in skills" :key="key" :value="key">{{ label }}</option></select></label>
        <label class="inline-check"><input v-model="editor.active" type="checkbox" /> Доступна для заказа</label>
      </template>
      <p v-else>{{ editor.name }}</p>
      <div class="form-grid">
        <label>Базовая стоимость, ₽<input v-model.number="base" type="number" min="0" max="1000000" step="0.01" required /></label>
        <label>Стоимость часа, ₽<input v-model.number="hourly" type="number" min="0" max="1000000" step="0.01" required /></label>
      </div>
      <div class="actions"><button class="primary" :disabled="busy">Сохранить</button><button type="button" :disabled="busy" @click="editor = null">Отмена</button></div>
    </form>
    <div class="filters">
      <input v-model="query" placeholder="Поиск услуг" aria-label="Поиск услуг" />
      <select v-model="category" aria-label="Категория"><option value="">Все категории</option><option v-for="(label,key) in skills" :key="key" :value="key">{{ label }}</option></select>
      <button v-if="query || category" @click="clearFilters">Сбросить</button>
      <button :disabled="busy" @click="run(load)">Обновить</button>
    </div>
    <p v-if="!busy && !error" class="muted" role="status">Найдено услуг: {{ filtered.length }}</p>
    <div class="service-grid">
      <div v-for="s in filtered" :key="s.id" class="service-card">
        <div class="muted">{{ skills[s.skill] }}{{ s.active ? "" : " · скрыта" }}</div>
        <h3>{{ s.name }}</h3>
        <p>{{ s.description }}</p>
        <p class="service-price">{{ money(s.base_minor + s.hourly_minor) }} <small>за 60 мин</small></p>
        <p class="muted">{{ money(s.base_minor) }} базово + {{ money(s.hourly_minor) }}/час</p>
        <button v-if="admin" :disabled="busy" @click="edit(s)">{{ tariffs ? "Изменить тариф" : "Редактировать" }}</button>
        <button v-else class="primary" @click="emit('selected',s)">Заказать</button>
      </div>
    </div>
    <p v-if="busy" role="status" class="muted">Загрузка каталога…</p>
    <div v-else-if="!filtered.length && !error" class="empty-state"><h3>Услуги не найдены</h3><button v-if="query || category" @click="clearFilters">Очистить фильтры</button></div>
  </section>
</template>
