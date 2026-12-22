<script setup lang="ts">
import { onMounted, ref } from "vue";
import { request } from "./api";

type Status = { name: string; status: string; detail: string };
type Queue = { region: string; ready: number; processing: number; deferred: number; blocked: number; ordinary: number; crew: number };
type Operations = {
  instance: string; region_filter: string; started_at: string;
  requests: number; inflight: number; server_errors: number; rate_limited: number; overload_rejected: number;
  account_work_rejected?: number; event_handshake_rejected?: number;
  account_work_capacity?: number; event_handshake_capacity?: number;
  average_ms: number; live_streams: number; dispatch_batches: number;
  dispatch_claimed: number; dispatch_offered: number; dispatch_errors: number;
  latency?: { samples: number; p50_upper_ms: number | null; p95_upper_ms: number | null; p99_upper_ms: number | null; over_10000_ms: number };
  runtime?: { heap_object_bytes: number; goroutines: number; gc_cycles: number };
  pool: { total: number; acquired: number; idle: number; max: number; wait_count: number; acquire_count?: number; acquire_total_ms?: number; cancelled_acquires?: number };
  queue: Queue; regions: Queue[]; truncated: boolean;
};
const items = ref<Status[]>([]), ops = ref<Operations>();
const busy = ref(false), error = ref(""), opsError = ref(""), updated = ref("");
const names: Record<string,string> = { healthy: "Доступен", unavailable: "Недоступен", configured: "Настроен", not_configured: "Не настроен", deferred: "Отложено", not_checked: "Не проверяется" };
function message(e: unknown) { return e instanceof Error ? e.message : String(e); }
function latencyLabel(value: number | null, samples: number) {
  if (!samples) return "—";
  return value === null ? "> 10 000" : "≤ " + value.toLocaleString("ru-RU");
}
async function load() {
  if (busy.value) return;
  busy.value = true; error.value = ""; opsError.value = "";
  const [services, report] = await Promise.allSettled([
    request<Status[]>("/admin/integrations"),
    request<Operations>("/admin/operations"),
  ]);
  if (services.status === "fulfilled") items.value = services.value;
  else error.value = message(services.reason);
  if (report.status === "fulfilled") { ops.value = report.value; updated.value = new Date().toLocaleTimeString("ru-RU"); }
  else opsError.value = message(report.reason);
  busy.value = false;
}
onMounted(load);
</script>
<template>
  <section>
    <div class="section-title"><h2>Состояние сервисов</h2><button :disabled="busy" @click="load">Проверить</button></div>
    <p v-if="error" class="error" role="alert">{{ error }}</p>
    <p class="muted" v-if="busy">Проверка подключений...</p>
    <article v-for="item in items" :key="item.name">
      <div><strong>{{ item.name }}</strong><p class="muted">{{ item.detail }}</p></div>
      <span :class="item.status === 'healthy' ? 'healthy-status' : 'tag'">{{ names[item.status] || item.status }}</span>
    </article>
    <div class="subpanel">
      <h2>Очередь автоподбора</h2>
      <p v-if="opsError" class="error" role="alert">{{ opsError }}<span v-if="ops"> · Показаны последние доступные данные.</span></p>
      <template v-if="ops">
        <p class="muted">Обновлено: {{ updated }}. Очередь общая для всех экземпляров API.</p>
        <div class="metrics-grid">
          <div class="metric"><span>Готовы к подбору</span><strong>{{ ops.queue.ready }}</strong></div>
          <div class="metric"><span>В обработке</span><strong>{{ ops.queue.processing }}</strong></div>
          <div class="metric"><span>Ожидают повтора</span><strong>{{ ops.queue.deferred }}</strong></div>
          <div class="metric"><span>Недоступны для автоподбора</span><strong>{{ ops.queue.blocked }}</strong></div>
        </div>
        <h3>Географические зоны</h3>
        <p v-if="!ops.regions.length" class="muted">В очереди нет активных заявок.</p>
        <div v-else class="table-wrap">
          <table>
            <thead><tr><th>Geohash</th><th>Обычные</th><th>Бригады</th><th>Готовы</th><th>В обработке</th><th>Повтор</th><th>Недоступны</th></tr></thead>
            <tbody><tr v-for="r in ops.regions" :key="r.region">
              <td>{{ r.region }}</td><td>{{ r.ordinary }}</td><td>{{ r.crew }}</td><td>{{ r.ready }}</td>
              <td>{{ r.processing }}</td><td>{{ r.deferred }}</td><td>{{ r.blocked }}</td>
            </tr></tbody>
          </table>
        </div>
        <p v-if="ops.truncated" class="muted">Показаны 30 наиболее загруженных зон; итоговые показатели охватывают все зоны.</p>
        <h2>Экземпляр API</h2>
        <p class="muted">{{ ops.instance || "Локальный процесс" }} · фильтр очереди: {{ ops.region_filter || "все зоны" }}. Счётчики относятся только к этому процессу и сбрасываются при перезапуске.</p>
        <div class="metrics-grid">
          <div class="metric"><span>Запросов</span><strong>{{ ops.requests }}</strong></div>
          <div class="metric"><span>В обработке</span><strong>{{ ops.inflight }}</strong></div>
          <div class="metric"><span>Ответы 5xx</span><strong>{{ ops.server_errors }}</strong></div>
          <div class="metric"><span>Лимит 429</span><strong>{{ ops.rate_limited }}</strong></div>
          <div class="metric"><span>Отказ из-за перегрузки</span><strong>{{ ops.overload_rejected }}</strong></div>
          <template v-if="ops.account_work_rejected !== undefined && ops.event_handshake_rejected !== undefined">
            <div class="metric"><span>Отказы форм аккаунта</span><strong>{{ ops.account_work_rejected }}</strong><small>Параллельных форм: {{ ops.account_work_capacity }}</small></div>
            <div class="metric"><span>Отказы открытия потока</span><strong>{{ ops.event_handshake_rejected }}</strong><small>Параллельных открытий: {{ ops.event_handshake_capacity }}</small></div>
          </template>
          <div class="metric"><span>Среднее HTTP без SSE (мс)</span><strong>{{ ops.average_ms.toFixed(1) }}</strong></div>
          <template v-if="ops.latency">
            <div class="metric"><span>HTTP p50 (мс)</span><strong>{{ latencyLabel(ops.latency.p50_upper_ms, ops.latency.samples) }}</strong></div>
            <div class="metric"><span>HTTP p95 (мс)</span><strong>{{ latencyLabel(ops.latency.p95_upper_ms, ops.latency.samples) }}</strong></div>
            <div class="metric"><span>HTTP p99 (мс)</span><strong>{{ latencyLabel(ops.latency.p99_upper_ms, ops.latency.samples) }}</strong></div>
          </template>
          <div class="metric"><span>Соединения PostgreSQL</span><strong>{{ ops.pool.acquired }} / {{ ops.pool.max }}</strong></div>
          <div class="metric"><span>Ожиданий соединения</span><strong>{{ ops.pool.wait_count }}</strong></div>
          <div v-if="ops.pool.cancelled_acquires !== undefined" class="metric"><span>Отменено получений соединения</span><strong>{{ ops.pool.cancelled_acquires }}</strong></div>
          <div v-if="ops.pool.acquire_total_ms !== undefined && ops.pool.acquire_count" class="metric"><span>Среднее получение соединения (мс)</span><strong>{{ (ops.pool.acquire_total_ms / ops.pool.acquire_count).toFixed(2) }}</strong></div>
          <div class="metric"><span>Открытые SSE</span><strong>{{ ops.live_streams }}</strong></div>
          <div class="metric"><span>Взято в подбор</span><strong>{{ ops.dispatch_claimed }}</strong></div>
          <div class="metric"><span>Автопредложения</span><strong>{{ ops.dispatch_offered }}</strong></div>
          <div class="metric"><span>Ошибки пачек подбора</span><strong>{{ ops.dispatch_errors }}</strong></div>
        </div>
        <p v-if="ops.latency" class="muted">Границы интервалов задержки без SSE с запуска экземпляра: {{ ops.latency.samples }} запросов, дольше 10 секунд — {{ ops.latency.over_10000_ms }}. Это не точные перцентили.</p>
        <template v-if="ops.runtime">
          <h3>Ресурсы Go API</h3>
          <div class="metrics-grid">
            <div class="metric"><span>Объекты в куче Go (МиБ)</span><strong>{{ (ops.runtime.heap_object_bytes / 1048576).toFixed(1) }}</strong></div>
            <div class="metric"><span>Горутины</span><strong>{{ ops.runtime.goroutines }}</strong></div>
            <div class="metric"><span>Циклы сборки мусора</span><strong>{{ ops.runtime.gc_cycles }}</strong></div>
          </div>
          <p class="muted">Куча Go не равна всей памяти контейнера.</p>
        </template>
      </template>
    </div>
  </section>
</template>
<style scoped>
.metrics-grid { display:grid; grid-template-columns:repeat(auto-fit,minmax(145px,1fr)); gap:12px; margin:12px 0 24px; }
.metric { border:1px solid var(--border,#e5e7eb); border-radius:12px; padding:14px; display:flex; flex-direction:column; gap:8px; }
.metric span { font-size:13px; overflow-wrap:anywhere; }
.metric strong { font-size:24px; font-variant-numeric:tabular-nums; }
.table-wrap { overflow-x:auto; }
table { width:100%; border-collapse:collapse; text-align:left; font-size:13px; }
th,td { padding:10px; white-space:nowrap; border-bottom:1px solid var(--border,#e5e7eb); }
</style>
