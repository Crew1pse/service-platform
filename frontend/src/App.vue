<script setup lang="ts">
import { ref, computed, onMounted, onUnmounted, nextTick } from "vue";
import AnalyticsPanel from "./AnalyticsPanel.vue";
import { orderPages, pageSize, orderPageUrl, type OrderPage, type OrderSummary } from "./orderSearch";
import { skills } from "./planning";
import PlanningPanel from "./PlanningPanel.vue";
import ScheduleMonitor from "./ScheduleMonitor.vue";
import AuthPanel from "./AuthPanel.vue";
import PublicPortal from "./PublicPortal.vue";
import PriceAnalysisPanel from "./PriceAnalysisPanel.vue";
import { parsePublicRoute, authHash } from "./publicRoutes";
import { parseWorkspaceRoute, workspaceHash } from "./workspaceRoutes";
import ProfilePanel from "./ProfilePanel.vue";
import AdminAccounts from "./AdminAccounts.vue";
import CatalogPanel from "./CatalogPanel.vue";
import CommissionPanel from "./CommissionPanel.vue";
import FinancePanel from "./FinancePanel.vue";
import SupportPanel from "./SupportPanel.vue";
import TeamPanel from "./TeamPanel.vue";
import CrewPanel from "./CrewPanel.vue";
import OrganizationPanel from "./OrganizationPanel.vue";
import AdminOrganizations from "./AdminOrganizations.vue";
import IntegrationsPanel from "./IntegrationsPanel.vue";
import CandidateRanking from "./CandidateRanking.vue";
import MatchingHistory from "./MatchingHistory.vue";
import OptimizationPanel from "./OptimizationPanel.vue";
import { scoreText, matchingFactors, type MatchingCandidate, type Factors } from "./matching";
import NotificationPanel from "./NotificationPanel.vue";
import type { Inbox, Notification } from "./support";
import { type Service } from "./commerce";
import { accountLink, type Account } from "./accounts";
import { request, advanceSession, ApiError } from "./api";
import { startLive, stopLive, subscribeLive } from "./liveEvents";
import { displayDate } from "./planning";
import WorkspaceNav from "./WorkspaceNav.vue";
import { clearPendingOrder, clearOtherPendingOrders, readPendingOrder } from "./orderDraft";
import { clearOtherPendingCrews, clearPendingCrew, readCrewDraft } from "./crewDraft";
import { clearPendingPayouts, clearOtherPendingPayouts, hasPendingPayout } from "./payoutDraft";
import { clearOtherSolveDrafts } from "./optimizationDraft";
import NewOrderPanel from "./NewOrderPanel.vue";
import HomePanel from "./HomePanel.vue";
import OrderWorkspace from "./OrderWorkspace.vue";
import { orderLabels as labels, type Order } from "./orders";
type Entry = { id: number; name: string; detail: string };
const menus: Record<string, [string, string][]> = {
  Клиент: [
    ["home", "Главная"],
    ["services", "Каталог услуг"],
    ["new", "Оформление заказа"],
    ["orders", "Мои заказы"],
    ["crew", "Сложные заказы"],
    ["organizations", "Организации"],
    ["profiles", "Профиль"],
    ["support", "Поддержка"],
    ["notifications", "Уведомления"],
  ],
  Исполнитель: [
    ["available", "Доступные заявки"],
    ["active", "Активные заказы"],
    ["crew", "Работа в бригаде"],
    ["schedule", "Расписание"],
    ["income", "Доходы"],
    ["history", "История заказов"],
    ["payouts", "Выплаты"],
    ["teams", "Бригада"],
    ["organizations", "Организации"],
    ["support", "Поддержка"],
    ["notifications", "Уведомления"],
    ["profiles", "Профиль"],
  ],
  Администратор: [
    ["dispatch", "Диспетчерская"],
    ["crew", "Сложные заказы"],
    ["planner", "Планировщик"],
    ["map", "Живая карта"],
    ["analytics", "Аналитика"],
    ["executors", "Исполнители"],
    ["admin-organizations", "Компании и бригады"],
    ["services", "Услуги"],
    ["optimization", "Алгоритмы"],
    ["decisions", "Журнал решений"],
    ["experiment", "Эксперимент"],
    ["disputes", "Обращения и споры"],
    ["notifications", "Уведомления"],
    ["zones", "Зоны покрытия"],
    ["tariffs", "Тарифы"],
    ["price-analysis", "Цена по описанию"],
    ["commissions", "Комиссии"],
    ["finance", "Финансовый учёт"],
    ["payouts", "Выплаты"],
    ["roles", "Роли и доступ"],
    ["profiles", "Профиль"],
    ["integrations", "Интеграции"],
  ],
};
const records = [
  "zones",
];
const guestRoute = ref(parsePublicRoute(location.hash));
const demoMode = ref(false);
const drawerOpen = ref(false);
const account = ref<Account | null>(null),
  starting = ref(true),
  startupError = ref(""),
  authNotice = ref(""),
  role = ref("Клиент"),
  page = ref("home"),
  orders = ref<Order[]>([]),
  entries = ref<Entry[]>([]),
  catalog = ref<Service[]>([]),
  serviceId = ref(0),
  name = ref(""),
  detail = ref(""),
  query = ref(""),
  filter = ref(""),
  error = ref(""),
  message = ref(""),
  busy = ref(false),
  skillFilter = ref(""),
  offset = ref(0),
  total = ref(0);
const appliedFilters = ref({ query: "", status: "", skill: "" });
const focusId = ref<number>();
const summary = ref<OrderSummary>();
const inbox = ref<Inbox>({ unread: 0, entries: [] });
const inboxError = ref("");
const ticketId = ref<number | undefined>();
const selectedOrder = ref<number | undefined>();
const selectedChatOrder = ref<number>();
let inboxTimer: number | undefined;
let unsubscribeLive: (() => void) | undefined;
let inboxVersion = 0;
const latitude = ref<number | null>(null),
  longitude = ref<number | null>(null);
async function saveLocation() {
  await run(async stillHere => {
    await request("/location", "PUT", {
      latitude: latitude.value,
      longitude: longitude.value,
    });
    if (stillHere()) message.value = "Координаты сохранены";
  });
}
const heading = computed(
  () => menus[role.value]?.find((x) => x[0] === page.value)?.[1] || "Главная",
);
const section = computed(() =>
  page.value === "planner" ? "schedule" : page.value,
);
function pageEndpoint() {
  return orderPageUrl({ page: page.value, ...appliedFilters.value, offset: offset.value, id: focusId.value });
}
const scopeStatuses: Record<string, string[]> = {
  available: ["offered"], active: ["accepted", "on_the_way", "arrived", "in_progress", "awaiting_confirmation"],
  history: ["completed", "cancelled"],
};
const selectableStatuses = computed(() => Object.entries(labels).filter(([key]) =>
  !scopeStatuses[page.value] || scopeStatuses[page.value].includes(key)));
const filteredOrders = computed(() => Boolean(appliedFilters.value.query.trim() || appliedFilters.value.status || appliedFilters.value.skill));
function resetFilters() {
  query.value = ""; filter.value = ""; skillFilter.value = "";
  applyFilters();
}
function applyFilters() {
  navigationVersion++;
  if (focusId.value) history.pushState(null, "", workspaceHash(role.value, page.value));
  focusId.value = undefined;
  selectedOrder.value = undefined;
  selectedChatOrder.value = undefined;
  offset.value = 0;
  appliedFilters.value = { query: query.value, status: filter.value, skill: skillFilter.value };
  orders.value = []; total.value = 0;
  void load();
}
function movePage(delta: number) {
  navigationVersion++;
  offset.value = Math.max(0, offset.value + delta * pageSize);
  selectedOrder.value = undefined;
  selectedChatOrder.value = undefined;
  orders.value = [];
  void load();
}
async function loadCurrentOrders(): Promise<{ items: Order[]; total: number }> {
  if (orderPages.includes(page.value)) return request<OrderPage>(pageEndpoint());
  if (["home", "support", "disputes"].includes(page.value)) {
    const items = await request<Order[]>("/orders");
    return { items, total: items.length };
  }
  return { items: [], total: 0 };
}
let pending = 0;
let navigationVersion = 0;
let accountVersion = 0;

function workspaceGuard(accountWide = false) {
  const identity = accountVersion;
  const route = navigationVersion;
  return () => identity === accountVersion && (accountWide || route === navigationVersion);
}
async function run(fn: (stillHere: () => boolean) => Promise<void>, accountWide = false) {
  const stillHere = workspaceGuard(accountWide);
  pending++;
  busy.value = true;
  error.value = "";
  message.value = "";
  try {
    await fn(stillHere);
  } catch (e) {
    if (stillHere()) error.value = e instanceof Error ? e.message : String(e);
  } finally {
    pending--;
    busy.value = pending > 0;
  }
}
let loadVersion = 0;
const scheduleRevision = ref(0);
async function load() {
  const version = ++loadVersion;
  const requestedPage = page.value;
  pending++;
  busy.value = true;
  error.value = "";
  try {
    const [data, serviceList, nextEntries, nextSummary] = await Promise.all([
      loadCurrentOrders(),
      requestedPage === "home" ? request<Service[]>("/catalog") : Promise.resolve(null),
      records.includes(requestedPage) ? request<Entry[]>("/records/" + section.value) : Promise.resolve([]),
      requestedPage === "home" ? request<OrderSummary>("/orders/summary") : Promise.resolve(undefined),
    ]);
    if (version === loadVersion && account.value) {
      if (orderPages.includes(requestedPage) && offset.value > 0 && data.total <= offset.value) {
        offset.value = Math.max(0, Math.floor((data.total - 1) / pageSize) * pageSize);
        await load();
        return;
      }
      orders.value = data.items;
      total.value = data.total;
      summary.value = nextSummary;
      entries.value = nextEntries;
      if (serviceList) catalog.value = serviceList;
      scheduleRevision.value++;
    }
  } catch (e) {
    if (version === loadVersion && account.value) error.value = e instanceof Error ? e.message : String(e);
  } finally {
    pending--;
    busy.value = pending > 0;
  }
}
function navigate(p: string, orderId?: number, replace = false, openChat = false) {
  if (!menus[role.value]?.some(([key]) => key === p)) return;
  navigationVersion++;
  error.value = ""; message.value = "";
  if (!orderPages.includes(p)) orderId = undefined;
  selectedOrder.value = orderId;
  selectedChatOrder.value = openChat ? orderId : undefined;
  focusId.value = orderId;
  offset.value = 0;
  total.value = 0;
  orders.value = [];
  const changedPage = page.value !== p;
  page.value = p;
  if (p !== "new") serviceId.value = 0;
  if (p !== "support" && p !== "disputes") ticketId.value = undefined;
  if (p === "notifications") void refreshInbox();
  query.value = "";
  filter.value = "";
  skillFilter.value = "";
  appliedFilters.value = {query:"",status:"",skill:""};
  entries.value = [];
  name.value = "";
  detail.value = "";
  plan.value = null;
  const hash = workspaceHash(role.value, p, p === "new" ? serviceId.value : orderId, openChat);
  if (location.hash !== hash)
    replace ? history.replaceState(null, "", hash) : history.pushState(null, "", hash);
  if (changedPage) {
    window.scrollTo({ top: 0 });
    void nextTick(() => document.getElementById("workspace-title")?.focus({ preventScroll: true }));
  }
  void load();
}
function focusContent() { document.getElementById("workspace-content")?.focus(); }
function guestNavigate(hash: string) {
  if (location.hash !== hash) history.pushState(null, "", hash);
  guestRoute.value = parsePublicRoute(hash);
  authNotice.value = "";
  window.scrollTo({ top: 0 });
}
function authenticate(mode: "login" | "register", type: "client" | "executor", id?: number) {
  guestNavigate(authHash(mode, type, id));
}
let expiredWorkspace: { accountId: number; hash: string } | undefined;
function signedIn(user: Account) {
  const requested = guestRoute.value.kind === "auth" ? guestRoute.value.serviceId : 0;
  const resume = expiredWorkspace?.accountId === user.id ? expiredWorkspace.hash : undefined;
  expiredWorkspace = undefined;
  accountVersion++;
  advanceSession(user.id);
  clearOtherPendingOrders(user.id);
  clearOtherPendingCrews(user.id);
  clearOtherPendingPayouts(user.id);
  clearOtherSolveDrafts(user.id);
  if (resume && !requested) history.replaceState(null, "", resume);
  authNotice.value = ""; account.value = user; applyAccount();
  if (user.role === "client") {
    const draft = readPendingOrder(user.id);
    // A previous POST may have committed; recover it before starting a new order.
    if (draft && (requested || !resume || page.value === "new")) {
      serviceId.value = draft.service_id; navigate("new", undefined, true);
    } else if (requested) { serviceId.value = requested; navigate("new"); }
  }
  startInbox();
}
function applyAccount() {
  if (!account.value) return;
  role.value = (
    {
      client: "Клиент",
      executor: "Исполнитель",
      admin: "Администратор",
    } as Record<string, string>
  )[account.value.role];
  const resume = parseWorkspaceRoute(location.hash, role.value, menus[role.value].map(([key]) => key));
  serviceId.value = resume?.serviceId ?? 0;
  navigate(resume?.page ?? menus[role.value][0][0], resume?.orderId, true, resume?.chat);
}
async function refreshInbox() {
  const identity = account.value?.id;
  if (!identity) return;
  const seq = ++inboxVersion;
  try {
    const data = await request<Inbox>("/notifications");
    if (seq === inboxVersion && account.value?.id === identity) { inbox.value = data; inboxError.value = ""; }
  } catch (e) {
    if (seq === inboxVersion && account.value?.id === identity) inboxError.value = e instanceof Error ? e.message : String(e);
  }
}
let quietVersion = 0;
async function refreshOrdersQuiet() {
  const identity = account.value?.id;
  if (!identity || busy.value || !["home",...orderPages].includes(page.value)) return;
  const version = loadVersion;
  const sequence = ++quietVersion;
  try {
    const [data, nextSummary] = await Promise.all([loadCurrentOrders(), page.value === "home" ? request<OrderSummary>("/orders/summary") : Promise.resolve(undefined)]);
    if (identity === account.value?.id && version === loadVersion && sequence === quietVersion && !busy.value) {
      if (offset.value > 0 && data.total <= offset.value) { offset.value = 0; await load(); return; }
      orders.value = data.items;
      total.value = data.total;
      summary.value = nextSummary;
    }
  } catch { /* the visible refresh action reports network failures */ }
}
function stopInbox() {
  unsubscribeLive?.(); unsubscribeLive = undefined; stopLive();
  if (inboxTimer !== undefined) window.clearInterval(inboxTimer);
  inboxVersion++; inboxTimer = undefined; inbox.value = { unread: 0, entries: [] }; inboxError.value = "";
}
function startInbox() {
  stopInbox();
  const refresh = () => { void refreshInbox(); void refreshOrdersQuiet(); };
  unsubscribeLive = subscribeLive(refresh);
  startLive();
  void refreshInbox();
  inboxTimer = window.setInterval(refresh, 15000);
}
async function markInbox(through: number) {
  const stillHere = workspaceGuard(true);
  try {
    await request("/notifications/read", "POST", { through_id: through });
    if (stillHere()) await refreshInbox();
  } catch(e) {
    if (stillHere()) inboxError.value = e instanceof Error ? e.message : String(e);
  }
}
async function openNotification(n: Notification) {
  if (n.kind === "ticket") { ticketId.value = n.entity_id; navigate(role.value === "Администратор" ? "disputes" : "support"); }
  else if (n.kind === "payout") navigate("payouts");
  else if (n.kind === "team") navigate("teams");
  else if (n.kind === "organization") navigate("organizations");
  else if (n.kind === "crew") navigate("crew");
  else if (role.value === "Администратор") navigate("dispatch", n.entity_id);
  else if (role.value === "Клиент") navigate("orders", n.entity_id, false, n.kind === "chat");
  else {
    const stillHere = workspaceGuard();
    try {
      const order = await request<Order>("/orders/" + n.entity_id);
      if (!stillHere()) return;
      navigate(order.status === "offered" ? "available" : ["completed","cancelled"].includes(order.status) ? "history" : "active", n.entity_id, false, n.kind === "chat");
    } catch (e) {
      if (stillHere()) { error.value = e instanceof Error ? e.message : String(e); }
    }
  }
}
function clearAccount(preserveHash = false, preservePending = false) {
  if (account.value && !preservePending) {
    clearPendingOrder(account.value.id);
    clearPendingCrew(account.value.id);
    clearPendingPayouts(account.value.id);
  }
  stopInbox();
  navigationVersion++; accountVersion++;
  advanceSession();
  ticketId.value = undefined;
  loadVersion++;
  account.value = null;
  drawerOpen.value = false;
  summary.value = undefined;
  orders.value = [];
  entries.value = [];
  plan.value = null;
  serviceId.value = 0;
  catalog.value = [];
  latitude.value = null;
  longitude.value = null;
  error.value = ""; message.value = "";
  query.value = ""; filter.value = ""; selectedOrder.value = undefined; selectedChatOrder.value = undefined;
  skillFilter.value = ""; focusId.value = undefined; offset.value = 0; total.value = 0;
  appliedFilters.value = {query:"",status:"",skill:""};
  if (!preserveHash) history.replaceState(null, "", location.pathname);
  guestRoute.value = parsePublicRoute(location.hash);
}
function sessionExpired(notice = "Сессия истекла. Войдите снова.") {
  if (account.value) expiredWorkspace = { accountId: account.value.id, hash: location.hash };
  clearAccount(false, true);
  guestNavigate("#login");
  authNotice.value = notice;
}
function passwordChanged() { sessionExpired("Пароль изменён. Войдите снова."); }
function onSessionExpired(event: Event) {
  if (!account.value) return;
  const accountChanged = (event as CustomEvent<unknown>).detail === "account_changed";
  sessionExpired(accountChanged ? "В другой вкладке изменился аккаунт. Войдите снова." : undefined);
}
async function logout() {
  if (account.value && (readPendingOrder(account.value.id) || readCrewDraft(account.value.id) || hasPendingPayout(account.value.id)) &&
      !confirm("Есть операция без подтверждения (заказ или выплата). При выходе черновик будет удалён из этой вкладки. Сначала можно проверить историю и повторить исходный запрос. Выйти?")) return;
  await run(async stillHere => {
    await request("/logout", "POST");
    if (!stillHere()) return;
    expiredWorkspace = undefined;
    clearAccount();
  }, true);
}
function restore() {
  if (account.value && accountLink()) { clearAccount(true); return; }
  if (account.value) applyAccount();
  else guestRoute.value = parsePublicRoute(location.hash);
}
async function toggleAutomatic(o: Order) {
  await run(async stillHere => { await request("/orders/"+o.id+"/automatic","PUT",{enabled:!o.auto_match}); if (stillHere()) await load(); });
}
function chooseService(service: Service) { serviceId.value = service.id; navigate("new"); }
async function change(o: Order, status: string, executorEmail = "") {
  if (busy.value) return;
  if (status === "cancelled" && !confirm("Отменить заявку?")) return;
  if (status === "created" && !confirm(account.value?.role === "admin" ? "Снять предложение и вернуть заказ в подбор?" : "Отклонить предложение?")) return;
  await run(async stillHere => {
    try {
      await request("/orders/" + o.id, "PATCH", {
        status,
        executor: executorEmail,
        expected_status: o.status,
        expected_offer_attempts: o.offer_attempts,
      });
    } catch (e) {
      // A stale action is not retried automatically: show the latest order
      // and leave the decision to the user.
      if (e instanceof ApiError && e.status === 409 && stillHere()) await load();
      throw e;
    }
    if (!stillHere()) return;
    if (account.value?.role === "executor" && status === "accepted" && page.value === "available") navigate("active", o.id);
    else {
      await load();
      if (stillHere()) message.value = "Статус обновлён";
    }
  });
}
async function add() {
  const path = "/records/" + section.value;
  await run(async stillHere => {
    await request(path, "POST", {
      name: name.value,
      detail: detail.value,
    });
    if (!stillHere()) return;
    name.value = "";
    detail.value = "";
    const rows = await request<Entry[]>(path);
    if (stillHere()) entries.value = rows;
  });
}
async function remove(e: Entry) {
  if (!confirm("Удалить запись?")) return;
  const path = "/records/" + section.value;
  await run(async stillHere => {
    await request(path + "/" + e.id, "DELETE");
    if (!stillHere()) return;
    const rows = await request<Entry[]>(path);
    if (stillHere()) entries.value = rows;
  });
}
type DispatchPlan = {
  plan_id: number;
  status: string;
  routing_source?: string;
  assignments: {
    order_id: number;
    executor_id: number;
    executor_name: string;
    provider_id?: number;
    provider_kind?: string;
    provider_name?: string;
    eta_minutes: number;
    planned_start: string;
    duration_minutes: number;
    sequence: number;
    penalty: number;
    score: number | null;
    factors?: Factors;
  }[];
  unassigned: number[];
  explanations: Record<string, string>;
  candidates: Record<number, MatchingCandidate[]>;
  policy_version: string;
  expires_at: string | null;
};
const plan = ref<DispatchPlan | null>(null);
const routeGroups = computed(() => {
  const groups = new Map<number, { name: string; jobs: DispatchPlan["assignments"] }>();
  for (const job of plan.value?.assignments ?? []) {
    if (!groups.has(job.executor_id)) groups.set(job.executor_id, { name: job.executor_name, jobs: [] });
    groups.get(job.executor_id)!.jobs.push(job);
  }
  return [...groups.entries()].map(([id, group]) => ({
    id, ...group, jobs: [...group.jobs].sort((a,b) => a.sequence-b.sequence),
  }));
});
function finishDate(job: DispatchPlan["assignments"][number]) {
  return displayDate(new Date(new Date(job.planned_start).getTime() + job.duration_minutes * 60000).toISOString());
}
async function previewPlan() {
  await run(async stillHere => {
    plan.value = null;
    const next = await request<DispatchPlan>("/dispatch/preview", "POST");
    if (stillHere()) plan.value = next;
  });
}
async function applyPlan() {
  if (!plan.value || !confirm("Подтвердить назначения?")) return;
  const planId = plan.value.plan_id;
  await run(async stillHere => {
    await request("/dispatch/apply", "POST", { plan_id: planId });
    if (!stillHere()) return;
    plan.value = null;
    await load();
    if (stillHere()) message.value = "Назначения сохранены";
  });
}
async function initialize() {
  starting.value = true; startupError.value = "";
  const configReady = request<{demo_mode: boolean}>("/config").then(config => {
    demoMode.value = config.demo_mode;
  }).catch(() => { /* Keep demo hints hidden if configuration is unavailable. */ });
  try {
    if (!accountLink()) {
      const user = await request<Account>("/me");
      await configReady;
      accountVersion++;
      advanceSession(user.id);
      clearOtherPendingOrders(user.id);
      clearOtherPendingCrews(user.id);
      clearOtherPendingPayouts(user.id);
      clearOtherSolveDrafts(user.id);
      account.value = user; applyAccount(); startInbox();
    }
  } catch (e) {
    // An unavailable database/API is not an expired login.
    if (!(e instanceof ApiError && e.status === 401)) {
      startupError.value = e instanceof Error ? e.message : "Не удалось проверить сессию.";
    }
  } finally { starting.value = false; }
}
onMounted(() => {
  window.addEventListener("hashchange", restore);
  window.addEventListener("platform-session-expired", onSessionExpired);
  void initialize();
});
onUnmounted(() => {
  stopInbox();
  window.removeEventListener("hashchange", restore);
  window.removeEventListener("platform-session-expired", onSessionExpired);
});
</script>
<template>
  <main v-if="starting" class="starting-page"><p role="status">Загрузка платформы…</p></main>
  <main v-else-if="startupError" class="starting-page">
    <section class="startup-recovery">
      <h1>Не удалось подключиться</h1>
      <p class="error" role="alert">{{ startupError }}</p>
      <p>Ваш вход не сброшен. Проверьте подключение и повторите проверку.</p>
      <button class="primary" @click="initialize">Повторить подключение</button>
    </section>
  </main>
  <template v-else-if="!account">
    <AuthPanel :demo-mode="demoMode" v-if="guestRoute.kind === 'auth'" :key="guestRoute.mode+':'+guestRoute.role" :initial-notice="authNotice" :initial-mode="guestRoute.mode" :initial-role="guestRoute.role" @signed-in="signedIn" @back="guestNavigate('#home')" />
    <PublicPortal v-else :route="guestRoute" @navigate="guestNavigate" @authenticate="authenticate" />
  </template>
  <div v-else class="shell" :class="{ 'has-quick-nav': account.role !== 'admin' }">
    <a class="skip-link" :inert="drawerOpen" href="#workspace-content" @click.prevent="focusContent">К содержанию</a>
    <WorkspaceNav :account="account" :items="menus[role]" :page="page" :unread="inbox.unread" :busy="busy" @navigate="navigate" @logout="logout" @drawer="drawerOpen = $event" />
    <main id="workspace-content" tabindex="-1" class="workspace-main" :inert="drawerOpen" :aria-busy="busy">
      <header class="workspace-header">
        <div><p class="muted breadcrumb">{{ role }} <span>/</span> {{ heading }}</p><h1 id="workspace-title" tabindex="-1">{{ heading }}</h1></div>
        <div class="header-actions">
          <button class="header-notifications" @click="navigate('notifications')" :aria-label="'Уведомления: ' + inbox.unread"><span aria-hidden="true">◌</span> <span v-if="inbox.unread" class="notification-count">{{ inbox.unread }}</span></button>
          <button v-if="['home','orders','available','active','history','dispatch','zones'].includes(page)" :disabled="busy" @click="load">{{ busy ? 'Загрузка…' : '↻ Обновить' }}</button>
          <button v-if="role === 'Клиент' && page !== 'new'" class="primary header-create" @click="navigate('new')">+ Новая заявка</button>
        </div>
      </header>
      <div v-if="demoMode" class="workspace-notice"><span class="demo-dot"></span> Локальная демонстрация · не вводите реальные персональные данные.</div>
      <p v-if="error" class="error" role="alert">{{ error }}</p>
      <p v-if="message" class="notice" role="status">{{ message }}</p>
      <section v-if="role === 'Исполнитель' && page === 'schedule'">
        <form @submit.prevent="saveLocation">
          <label
            >Широта<input
              v-model.number="latitude"
              type="number"
              step="any"
              required /></label
          ><label
            >Долгота<input
              v-model.number="longitude"
              type="number"
              step="any"
              required /></label
          ><button :disabled="busy">Сохранить координаты</button>
        </form>
        <p class="muted">Для автоматического назначения координаты мастера должны быть обновлены за последние 60 минут.</p>
      </section>
      <HomePanel v-if="page === 'home'" :account="account" :orders="orders" :summary="summary" :catalog="catalog" :busy="busy" @navigate="navigate" @service="chooseService" @order="id => navigate('orders', id)" />
      <CrewPanel v-else-if="page === 'crew'" :account="account" />
      <IntegrationsPanel v-else-if="page === 'integrations'" />
      <OrganizationPanel v-else-if="page === 'organizations'" :account-role="account.role" :account-id="account.id" />
      <AdminOrganizations v-else-if="page === 'admin-organizations'" />
      <TeamPanel v-else-if="page === 'teams'" :account-id="account.id" />
      <NotificationPanel v-else-if="page === 'notifications'" :inbox="inbox" :error="inboxError" @refresh="refreshInbox" @read="markInbox" @opened="openNotification" />
      <SupportPanel v-else-if="page === 'support' || page === 'disputes'" :key="page+':'+ticketId" :initial-id="ticketId" :admin="role === 'Администратор'" :orders="orders" />
      <ProfilePanel v-else-if="page === 'profiles'" :account="account" @updated="account = $event" @signed-out="passwordChanged" />
      <AdminAccounts v-else-if="page === 'roles'" />
      <PlanningPanel
        v-else-if="['schedule', 'planner', 'executors'].includes(page)"
        :key="page"
        :admin="role === 'Администратор'"
        :account-id="account.id"
        :mode="page === 'executors' ? 'workers' : 'schedule'"
        @open-order="(id, status) => navigate(role === 'Администратор' ? 'dispatch' : status === 'offered' ? 'available' : 'active', id)"
        @open-crew="navigate('crew')"
      />
      <CatalogPanel v-else-if="page === 'services' || page === 'tariffs'" :key="page" :admin="role === 'Администратор'" :tariffs="page === 'tariffs'" @selected="chooseService" />
      <CommissionPanel v-else-if="page === 'commissions'" />
      <FinancePanel v-else-if="['finance','income','payouts'].includes(page)" :key="page" :admin="role === 'Администратор'" :payouts="page === 'payouts'" :account-id="account.id" />
      <NewOrderPanel v-else-if="page === 'new'" :key="serviceId" :initial-service-id="serviceId" :account-id="account.id" @created="id => navigate('orders', id)" @cancel="navigate('services')" />
      <PriceAnalysisPanel v-else-if="page === 'price-analysis'" />
      <OptimizationPanel v-else-if="page === 'experiment'" :key="account.id" :account-id="account.id" />
      <section v-else-if="page === 'decisions'">
        <MatchingHistory :detailed="true" />
      </section>
      <section v-else-if="page === 'optimization'">
        <h2>Автоматический подбор мастеров</h2>
        <p>Перед ранжированием сервис проверяет квалификацию, обязательные компетенции, свежие координаты, доступную смену и свободные интервалы между уже назначенными визитами. OR-Tools подбирает общий план: сначала максимизирует количество назначенных заявок, затем качество назначений с учётом нагрузки, и только после этого сокращает ожидание.</p>
        <div class="service-grid algorithm-factors">
          <div class="service-card" v-for="factor in matchingFactors" :key="factor.name"><div class="section-title"><strong>{{ factor.name }}</strong><span class="tag">{{ factor.weight }}%</span></div><div class="factor-track"><div :style="{ width: factor.weight + '%' }"></div></div><p class="muted">{{ factor.description }}</p></div>
        </div>
        <p class="muted">Индекс не является вероятностью выполнения. Показаны базовые веса правил V2. При подключении проверенной обученной модели её прогноз составляет 20% индивидуальной оценки. Общий план может выбрать не первого кандидата, чтобы избежать конфликтов расписания.</p>
        <div class="actions"><button class="primary" @click="navigate('dispatch')">Сформировать план</button><button @click="navigate('experiment')">Эксперимент</button><button @click="navigate('decisions')">Журнал решений</button></div>
        <MatchingHistory />
      </section>
      <section v-else-if="page === 'map'">
        <h2>Геолокация</h2>
        <p>
          Карта отложена до интеграции Яндекс Карт. Распределение работает по
          сохранённым координатам.
        </p>
        <button @click="navigate('zones')">Зоны покрытия</button>
      </section>
      <AnalyticsPanel v-else-if="page === 'analytics'" />
      <section v-else-if="records.includes(page)">
        <h2>{{ heading }}</h2>
        <p class="muted">
          Текстовый реестр зон. До подключения карт эти записи не ограничивают распределение заказов.
        </p>
        <form
          v-if="page !== 'services' || role === 'Администратор'"
          @submit.prevent="add"
        >
          <label
            >Название<input v-model="name" required maxlength="200" /></label
          ><label
            >Описание<textarea
              v-model="detail"
              maxlength="2000"
              rows="3"
            /></label
          ><button class="primary" :disabled="busy">Добавить запись</button>
        </form>
        <article v-for="e in entries" :key="e.id">
          <div>
            <strong>{{ e.name }}</strong>
            <p>{{ e.detail }}</p>
          </div>
          <div class="actions">
            <button
              v-if="page !== 'services' || role === 'Администратор'"
              :disabled="busy"
              @click="remove(e)"
            >
              Удалить
            </button>
          </div>
        </article>
        <p v-if="!entries.length" class="muted">Записей пока нет.</p>
      </section>
      <section v-else>
        <div v-if="page === 'dispatch'">
          <button class="primary" :disabled="busy" @click="previewPlan">
            Автораспределение
          </button>
          <p class="muted">
            Подбор по компетенциям, сменам и расписанию. Можно назначить несколько визитов одному мастеру — с учётом времени в пути. Без OSRM время приблизительное.
          </p>
          <div v-if="plan">
            <p>
              Статус: {{ plan.status + " / " + (plan.routing_source || "—") }} ·
              Без назначения: {{ plan.unassigned.length }} · {{ plan.policy_version || "—" }}
            </p>
            <section v-for="group in routeGroups" :key="group.id" class="subpanel route-group">
              <div class="section-title"><h3>{{ group.name }}</h3><span class="muted">Новых визитов: {{ group.jobs.length }}</span></div>
              <ol class="route-jobs">
                <li v-for="a in group.jobs" :key="a.order_id">
                  <div class="section-title"><strong>Заказ #{{ a.order_id }}</strong><span>{{ scoreText(a.score) }}</span></div>
                  <p v-if="a.provider_kind && a.provider_kind !== 'solo'">{{ a.provider_name }}</p>
                  <p>{{ displayDate(a.planned_start) }} — {{ finishDate(a) }}</p>
                  <p class="muted">{{ a.eta_minutes }} мин в пути · {{ a.duration_minutes }} мин работы · 5 мин резерв</p>
                  <CandidateRanking :items="plan.candidates?.[a.order_id] || []" :selected="a.executor_id" />
                </li>
              </ol>
            </section>
            <div v-for="id in plan.unassigned" :key="id" class="muted">
              #{{ id }}: {{ plan.explanations[id] || "Не назначен" }}
              <CandidateRanking :items="plan.candidates?.[id] || []" :selected="null" />
            </div>
            <p v-if="plan.expires_at" class="muted">
              План действителен до {{ displayDate(plan.expires_at) }}
            </p>
            <button
              :disabled="busy || !plan.assignments.length"
              @click="applyPlan"
            >
              Подтвердить план
            </button>
          </div>
        </div>
        <div class="section-title"><h2>Заявки</h2><span class="muted">Найдено: {{ total }}</span></div>
        <div v-if="focusId" class="notice focus-order">Заявка #{{ focusId }} <button :disabled="busy" @click="resetFilters">Ко всем заявкам</button></div>
        <form class="filters order-filters" @submit.prevent="applyFilters">
          <label>Поиск<input v-model="query" maxlength="160" placeholder="Номер, адрес или название" aria-label="Поиск по заявкам" /></label>
          <label>Статус<select aria-label="Фильтр по статусу" v-model="filter">
            <option value="">Все статусы</option>
            <option v-for="[key, label] in selectableStatuses" :key="key" :value="key">{{ label }}</option>
          </select></label>
          <label>Категория<select v-model="skillFilter" aria-label="Фильтр по категории">
            <option value="">Все категории</option>
            <option v-for="(label, key) in skills" :key="key" :value="key">{{ label }}</option>
          </select></label>
          <button type="submit" class="primary" :disabled="busy">Найти</button>
          <button v-if="filteredOrders || query || filter || skillFilter" type="button" :disabled="busy" @click="resetFilters">Сбросить</button>
        </form>
        <p v-if="focusId && !orders.length && !busy" role="status" class="muted">Заявка недоступна или её статус изменился. Вернитесь к списку.</p>
        <OrderWorkspace :key="page" :orders="orders" :role="account.role" :busy="busy" :requested-id="selectedOrder" :requested-chat-id="selectedChatOrder" @change="change" @automatic="toggleAutomatic" @refresh="load" />
        <nav class="pagination" v-if="total > pageSize" aria-label="Страницы заявок">
          <button :disabled="busy || offset === 0" @click="movePage(-1)">← Назад</button>
          <span>{{ offset + 1 }}–{{ Math.min(offset + pageSize, total) }} из {{ total }}</span>
          <button :disabled="busy || offset + pageSize >= total" @click="movePage(1)">Далее →</button>
        </nav>
        <ScheduleMonitor v-if="page === 'dispatch'" :admin="true" :refresh-key="scheduleRevision" @open="(id,status,source) => source === 'crew' ? navigate('crew') : navigate('dispatch', id)" @requeued="() => { plan = null; load(); }" />
      </section>
    </main>
  </div>
</template>
