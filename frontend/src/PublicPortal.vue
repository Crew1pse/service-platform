<script setup lang="ts">
import { computed, ref, watch } from "vue";
import { request } from "./api";
import { money, type PublicService } from "./commerce";
import { skills, type Skill } from "./planning";
import { filterServices } from "./serviceSearch";
import type { PublicRoute } from "./publicRoutes";

const props = defineProps<{ route: Exclude<PublicRoute, { kind: "auth" }> }>();
const emit = defineEmits<{ navigate: [hash: string]; authenticate: [mode: "login" | "register", role: "client" | "executor", serviceId?: number] }>();
const services = ref<PublicService[]>([]);
const busy = ref(false);
let loaded = false;
const error = ref("");
const query = ref("");
const category = ref<Skill | "">("");
const filtered = computed(() => filterServices(services.value, query.value, category.value));
const categories = computed(() => Object.entries(skills).map(([key, label]) => ({
  key: key as Skill, label, count: services.value.filter(s => s.skill === key).length,
})).filter(item => item.count > 0));
const hasFilter = computed(() => !!category.value || !!query.value.trim());
const visible = computed(() => props.route.kind === "home" && !hasFilter.value ? filtered.value.slice(0, 6) : filtered.value);
function clearFilters() { query.value = ""; category.value = ""; }
function openCatalog() { clearFilters(); emit("navigate", "#catalog"); }
function browseCategory(key: Skill) {
  const deselect = props.route.kind === "catalog" && category.value === key;
  clearFilters();
  if (!deselect) category.value = key;
  emit("navigate", "#catalog");
}
const selected = computed(() => {
  const route = props.route;
  return route.kind === "service" ? services.value.find(s => s.id === route.id) : undefined;
});
async function load() {
  if (busy.value) return;
  error.value = ""; busy.value = true;
  try { services.value = await request<PublicService[]>("/public/catalog"); loaded = true; }
  catch (e) { error.value = e instanceof Error ? e.message : "Не удалось загрузить каталог"; }
  finally { busy.value = false; }
}
const book = (id?: number) => emit("authenticate", "login", "client", id);
watch(() => props.route.kind, kind => {
  if (kind !== "masters" && !loaded) void load();
}, { immediate: true });
</script>
<template>
  <div class="public-portal">
    <header class="public-header">
      <button class="brand brand-button" @click="clearFilters(); emit('navigate','#home')"><span class="brand-mark">П</span>Платформа услуг</button>
      <nav aria-label="Публичная навигация">
        <button class="text-button" :aria-current="route.kind === 'catalog' ? 'page' : undefined" @click="openCatalog">Услуги</button>
        <button class="text-button" :aria-current="route.kind === 'masters' ? 'page' : undefined" @click="emit('navigate','#masters')">Исполнителям</button>
      </nav>
      <button class="primary" @click="emit('authenticate','login','client')">Войти</button>
    </header>
    <main class="public-main">
      <section v-if="route.kind === 'masters'" class="public-hero">
        <h1>Работа для мастеров</h1>
        <p>Получайте заявки по своим подтверждённым компетенциям, отмечайте рабочие смены и отслеживайте начисления.</p>
        <div class="actions"><button class="primary" @click="emit('authenticate','register','executor')">Стать исполнителем</button><button @click="emit('authenticate','login','executor')">Уже есть аккаунт</button></div>
        <div class="public-steps">
          <div><h3>Зарегистрируйтесь</h3><p>Подтвердите почту и дождитесь одобрения администратора.</p></div>
          <div><h3>Укажите доступность</h3><p>Обновите координаты, перейдите на линию и создайте смену.</p></div>
          <div><h3>Принимайте заявки</h3><p>Выполняйте заказ и получайте начисление после подтверждения клиентом.</p></div>
        </div>
      </section>
      <template v-else-if="route.kind === 'service'">
        <button class="text-button" @click="emit('navigate','#catalog')">← К каталогу</button>
        <p v-if="busy" role="status">Загрузка услуги…</p>
        <section v-else-if="selected" class="public-service-detail">
          <div><p class="muted">{{ skills[selected.skill] }}</p><h1>{{ selected.name }}</h1><p class="public-description">{{ selected.description }}</p><h2>Как оформить заказ</h2><p>Войдите, опишите задачу, укажите длительность работ и удобное время. Окончательная цена фиксируется после расчёта в форме заказа.</p></div>
          <div class="quote-summary"><h3>Стоимость тарифа</h3><strong>{{ money(selected.base_minor) }}</strong><p class="muted">Базовая часть</p><strong>{{ money(selected.hourly_minor) }} / час</strong><p class="muted">Итог зависит от выбранной длительности.</p><button class="primary" @click="book(selected.id)">Заказать услугу</button></div>
        </section>
        <p v-else-if="error" class="error" role="alert">{{ error }} <button @click="load">Повторить</button></p>
        <p v-else class="notice">Услуга не найдена или больше недоступна.</p>
      </template>
      <template v-else>
        <section v-if="route.kind === 'home'" class="public-hero public-home-hero">
          <div class="hero-copy"><h1>Найдите мастера<br>для вашей задачи</h1>
          <p>Опишите, что нужно сделать, выберите время и получите предварительную стоимость. Платформа подберёт доступного исполнителя.</p>
          <div class="actions"><button class="primary" @click="openCatalog">Выбрать услугу</button><button @click="book()">Оформить заявку</button></div></div>
          <div v-if="categories.length && !busy && !error" class="hero-categories">
            <h2>Что нужно сделать?</h2>
            <div class="category-grid">
              <button v-for="item in categories.slice(0, 4)" :key="item.key" class="category-tile" @click="browseCategory(item.key)">
                <strong>{{ item.label }}</strong><span class="muted">Услуг: {{ item.count }}</span>
              </button>
            </div>
          </div>
        </section>
        <section class="public-catalog">
          <div class="section-title"><h1 v-if="route.kind === 'catalog'">Каталог услуг</h1><h2 v-else>Каталог услуг</h2><button v-if="route.kind === 'home'" class="text-button" @click="openCatalog">Все услуги →</button></div>
          <div v-if="route.kind === 'catalog' && !busy && !error && categories.length" class="category-grid">
            <button v-for="item in categories" :key="item.key" class="category-tile" :aria-pressed="category === item.key" @click="browseCategory(item.key)">
              <strong>{{ item.label }}</strong><span class="muted">Услуг: {{ item.count }}</span>
            </button>
          </div>
          <div class="filters public-filters">
            <input v-model="query" type="search" maxlength="120" aria-label="Поиск услуги" placeholder="Поиск по названию, описанию или категории">
            <select v-model="category" aria-label="Категория"><option value="">Все категории</option><option v-for="(label,key) in skills" :key="key" :value="key">{{ label }}</option></select>
            <button v-if="hasFilter" @click="clearFilters">Сбросить</button>
          </div>
          <p v-if="busy" role="status">Загрузка каталога…</p>
          <p v-else-if="error" class="error" role="alert">{{ error }} <button @click="load">Повторить</button></p>
          <template v-else>
            <p class="muted" role="status">Найдено услуг: {{ filtered.length }}<span v-if="visible.length < filtered.length"> · показано {{ visible.length }}</span></p>
            <div class="service-grid public-services">
            <article v-for="s in visible" :key="s.id" class="service-card">
              <p class="muted">{{ skills[s.skill] }}</p><h3>{{ s.name }}</h3><p>{{ s.description }}</p>
              <p class="public-price">{{ money(s.base_minor + s.hourly_minor) }} <span class="muted">за 60 мин.</span></p>
              <div class="actions"><button class="text-button" @click="emit('navigate','#service/'+s.id)">Подробнее</button><button class="primary" @click="book(s.id)">Заказать</button></div>
            </article>
            </div>
            <div v-if="!filtered.length" class="empty-state"><h3>{{ hasFilter ? "Нет подходящих услуг" : "Каталог пока пуст" }}</h3>
              <button v-if="hasFilter" @click="clearFilters">Показать все услуги</button>
            </div>
            <button v-if="visible.length < filtered.length" class="catalog-more" @click="openCatalog">Открыть весь каталог</button>
          </template>
        </section>
        <section v-if="route.kind === 'home'" class="public-steps-section">
          <h2>Как это работает</h2><div class="public-steps">
            <div><h3>1. Заявка</h3><p>Выберите услугу, опишите проблему и задайте время визита.</p></div>
            <div><h3>2. Подбор</h3><p>Сервис учитывает специализацию, доступность и маршрут мастера.</p></div>
            <div><h3>3. Выполнение</h3><p>Отслеживайте этапы, подтвердите работу и оставьте отзыв.</p></div>
          </div>
        </section>
      </template>
    </main>
    <footer class="public-footer"><span>Платформа услуг</span><span class="muted">Демонстрационная версия. Реальная оплата и карты пока не подключены.</span><button class="text-button" @click="emit('authenticate','register','client')">Регистрация</button></footer>
  </div>
</template>
