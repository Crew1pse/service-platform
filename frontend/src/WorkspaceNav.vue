<script setup lang="ts">
import { computed, nextTick, onMounted, onUnmounted, ref, watch } from "vue";
import type { Account } from "./accounts";
import { roleNames } from "./accounts";
import { matchesTerms, searchTerms } from "./serviceSearch";

const props = defineProps<{
  account: Account;
  items: [string, string][];
  page: string;
  unread: number;
  busy: boolean;
}>();
const emit = defineEmits<{ navigate: [key: string]; logout: []; drawer: [open: boolean] }>();
const open = ref(false);
const search = ref("");
const toggle = ref<HTMLButtonElement | null>(null);
const sidebar = ref<HTMLElement | null>(null);
const navigation = ref<HTMLElement | null>(null);
const terms = computed(() => searchTerms(search.value));
const groups: Record<string, string[][]> = {
  client: [["home", "services", "new", "orders", "crew"], ["organizations", "profiles", "support", "notifications"]],
  executor: [["available", "active", "crew", "schedule", "history"], ["income", "payouts", "teams", "organizations"], ["profiles", "support", "notifications"]],
  admin: [["dispatch", "crew", "planner", "map", "analytics", "executors", "admin-organizations"], ["services", "optimization", "decisions", "experiment", "zones", "tariffs", "price-analysis", "commissions"], ["finance", "payouts", "disputes", "roles", "integrations", "notifications", "profiles"]],
};
const groupNames: Record<string, string[]> = {
  client: ["Услуги", "Аккаунт"], executor: ["Работа", "Финансы и команда", "Аккаунт"],
  admin: ["Управление", "Настройки сервиса", "Администрирование"],
};
const grouped = computed(() => groups[props.account.role].map((keys, index) => ({
  title: groupNames[props.account.role][index],
  links: keys.map(key => props.items.find(i => i[0] === key)).filter((i): i is [string, string] => !!i && matchesTerms(i[1], terms.value))
})).filter(group => group.links.length));
const initials = computed(() => props.account.name.trim().split(/\s+/).slice(0, 2).map(s => s[0]?.toUpperCase()).join(""));
const glyphs: Record<string, string> = {
  crew: "♧", home: "⌂", services: "▦", new: "+", orders: "▤", available: "▤", active: "◉",
  schedule: "▦", history: "↺", income: "₽", payouts: "↗", teams: "♧", organizations: "▦", "admin-organizations": "▦", support: "?",
  notifications: "◌", profiles: "○", dispatch: "▤", planner: "▦", map: "⊙",
  analytics: "▥", executors: "♧", optimization: "⇄", decisions: "▤", experiment: "▥", disputes: "?", zones: "⊚",
  tariffs: "₽", "price-analysis": "₽", commissions: "%", finance: "₽", roles: "⊞", integrations: "↔",
};
const quickLinks = computed(() => {
  const options: Record<string, [string, string][]> = {
    client: [["home", "Главная"], ["services", "Услуги"], ["new", "Заявка"], ["orders", "Заказы"], ["profiles", "Профиль"]],
    executor: [["available", "Заявки"], ["active", "Работа"], ["schedule", "График"], ["income", "Доход"], ["profiles", "Профиль"]],
  };
  return (options[props.account.role] || []).filter(([key]) => props.items.some(([item]) => item === key));
});
function revealActive() {
  const nav = navigation.value;
  const active = nav?.querySelector?.<HTMLElement>('[aria-current="page"]');
  if (!nav || !active) return;
  const viewport = nav.getBoundingClientRect();
  const link = active.getBoundingClientRect();
  if (link.top < viewport.top) nav.scrollTop += link.top - viewport.top - 4;
  else if (link.bottom > viewport.bottom) nav.scrollTop += link.bottom - viewport.bottom + 4;
}
function close(restoreFocus = false) {
  const wasOpen = open.value;
  open.value = false;
  search.value = "";
  if (wasOpen) emit("drawer", false);
  if (wasOpen && restoreFocus) void nextTick(() => toggle.value?.focus?.({ preventScroll: true }));
}
function toggleMenu() {
  if (open.value) { close(true); return; }
  open.value = true;
  emit("drawer", true);
  void nextTick(() => {
    revealActive();
    const active = sidebar.value?.querySelector?.<HTMLElement>('[aria-current="page"]');
    active?.focus({ preventScroll: true });
  });
}
function navigate(key: string) {
  close(key === props.page);
  emit("navigate", key);
}
function handleMenuKeys(event: KeyboardEvent) {
  if (!open.value) return;
  if (event.key === "Escape") {
    event.preventDefault();
    close(true);
  } else if (event.key === "Tab" && sidebar.value && toggle.value) {
    const controls = Array.from(sidebar.value.querySelectorAll<HTMLElement>("button:not(:disabled), input:not(:disabled)"))
      .filter(el => el.getClientRects().length > 0);
    const last = controls[controls.length - 1];
    if (event.shiftKey && event.target === toggle.value && last) {
      event.preventDefault();
      last.focus();
    } else if (!event.shiftKey && event.target === last) {
      event.preventDefault();
      toggle.value.focus({ preventScroll: true });
    }
  }
}
let mobile: MediaQueryList | undefined;
function onResize(event: MediaQueryListEvent) {
  if (!event.matches) {
    const wasOpen = open.value;
    close();
    if (wasOpen) void nextTick(() => {
      revealActive();
      sidebar.value?.querySelector<HTMLElement>('[aria-current="page"]')?.focus({ preventScroll: true });
    });
  }
}
onMounted(() => {
  if (typeof window !== "undefined" && window.matchMedia) {
    mobile = window.matchMedia("(max-width: 900px)");
    mobile.addEventListener("change", onResize);
  }
  revealActive();
});
onUnmounted(() => {
  mobile?.removeEventListener("change", onResize);
  if (open.value) emit("drawer", false);
});
watch(() => props.page, () => { close(); void nextTick(revealActive); });
</script>

<template>
  <div class="mobile-topbar" @keydown="handleMenuKeys">
    <button class="brand brand-button" :tabindex="open ? -1 : undefined" @click="navigate(items[0][0])"><span class="brand-mark">П</span> Платформа</button>
    <button ref="toggle" class="menu-toggle" :aria-expanded="open" aria-controls="workspace-sidebar" @click="toggleMenu">{{ open ? 'Закрыть' : 'Меню' }}</button>
  </div>
  <button v-if="open" type="button" class="drawer-backdrop" tabindex="-1" aria-hidden="true" @click="close(true)"></button>
  <aside ref="sidebar" id="workspace-sidebar" class="sidebar" @keydown="handleMenuKeys" :class="{ 'mobile-open': open }">
    <button class="brand brand-button desktop-brand" @click="navigate(items[0][0])"><span class="brand-mark">П</span><span>Платформа<small>{{ roleNames[account.role] }}</small></span></button>
    <div v-if="items.length > 10" class="nav-search">
      <input v-model="search" type="search" maxlength="80" aria-label="Поиск раздела" placeholder="Найти раздел">
    </div>
    <nav ref="navigation" aria-label="Основная навигация">
      <p v-if="!grouped.length" class="nav-empty muted" role="status">Разделы не найдены.</p>
      <div v-for="group in grouped" :key="group.title" class="nav-group">
        <p>{{ group.title }}</p>
        <button v-for="[key, label] in group.links" :key="key" class="nav-link" :class="{ active: page === key }" :aria-current="page === key ? 'page' : undefined" @click="navigate(key)">
          <span class="nav-icon" aria-hidden="true">{{ glyphs[key] || "·" }}</span><span>{{ label }}</span>
          <span v-if="key === 'notifications' && unread" class="notification-count">{{ unread }}</span>
        </button>
      </div>
    </nav>
    <div class="sidebar-account">
      <button class="account-button" @click="navigate('profiles')"><span class="avatar">{{ initials }}</span><span><strong>{{ account.name }}</strong><small>{{ roleNames[account.role] }}</small></span></button>
      <button class="logout-button" :disabled="busy" @click="close(); emit('logout')">Выйти из аккаунта</button>
    </div>
  </aside>
  <nav v-if="quickLinks.length" class="mobile-quick-nav" :inert="open" aria-label="Быстрые разделы">
    <button v-for="[key, label] in quickLinks" :key="key" :aria-current="page === key ? 'page' : undefined" @click="navigate(key)">
      <span class="quick-icon" aria-hidden="true">{{ glyphs[key] }}</span><span>{{ label }}</span>
    </button>
  </nav>
</template>
