<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from "vue";
import { request } from "./api";
import { subscribeLive } from "./liveEvents";
import { displayDate } from "./planning";
import { orderLabels } from "./orders";
import { riskReasons, type ScheduleHealth, type VisitHealth } from "./scheduleHealth";

const props = defineProps<{ admin: boolean; workerId?: number; refreshKey?: number }>();
const emit = defineEmits<{ open: [id: number, status: string, source?: string]; requeued: [] }>();
const report = ref<ScheduleHealth>();
const busy = ref(false);
const saving = ref(false);
const error = ref("");
const message = ref("");
const onlyRisks = ref(true);
let timer: ReturnType<typeof setInterval> | undefined;
let generation = 0;
let disposed = false;

const risks = computed(() => report.value?.visits.filter(v => v.level === "risk") ?? []);
const warnings = computed(() => report.value?.visits.filter(v => v.level === "warning") ?? []);
const visible = computed(() => (report.value?.visits ?? []).filter(v => !onlyRisks.value || v.level !== "ok"));

async function refresh(force = false) {
  if ((busy.value || saving.value) && !force) return;
  const version = ++generation;
  busy.value = true;
  error.value = "";
  try {
    const suffix = props.admin && props.workerId ? "?worker_id=" + props.workerId : "";
    const data = await request<ScheduleHealth>("/schedule/health" + suffix);
    if (!Array.isArray(data.visits)) throw new Error("Сервер не вернул расписание");
    if (!disposed && version === generation) report.value = data;
  } catch (e) {
    if (!disposed && version === generation) error.value = e instanceof Error ? e.message : String(e);
  } finally {
    if (!disposed && version === generation) busy.value = false;
  }
}
watch(() => props.workerId, () => { report.value = undefined; message.value = ""; void refresh(true); });
watch(() => props.refreshKey, () => { if (!saving.value) void refresh(true); });
onMounted(() => {
  void refresh();
  timer = setInterval(() => { if (!document.hidden) void refresh(); }, 20000);
});
const unsubscribe = subscribeLive(() => { if (!saving.value) void refresh(); });
onUnmounted(() => { unsubscribe(); disposed = true; generation++; if (timer !== undefined) clearInterval(timer); });
async function requeue(visit: VisitHealth) {
  if (busy.value || saving.value || !visit.can_requeue || !visit.offer_id || !props.admin) return;
  if (!confirm("Снять неподтверждённое предложение и вернуть заказ в подбор? Принятые визиты не изменятся.")) return;
  saving.value = true;
  message.value = "";
  error.value = "";
  try {
    await request("/dispatch/replan", "POST", {
      order_id: visit.order_id, worker_id: visit.worker_id, offer_id: visit.offer_id,
    });
    if (disposed) return;
    message.value = "Заказ возвращён в подбор. Автоподбор продолжится, если он включён.";
    emit("requeued");
    await refresh(true);
  } catch (e) {
    if (!disposed) error.value = e instanceof Error ? e.message : String(e);
  } finally {
    if (!disposed) saving.value = false;
  }
}
</script>

<template>
  <section class="schedule-monitor subpanel" aria-label="Контроль расписания">
    <div class="section-title">
      <div>
        <h3>Контроль расписания</h3>
        <p v-if="report" class="muted">Обновлено: {{ displayDate(report.calculated_at) }}</p>
      </div>
      <button :disabled="busy || saving" @click="refresh()">Обновить</button>
    </div>
    <p class="muted">Прогноз по индивидуальным и бригадным работам, текущим статусам и приблизительному времени в пути. Не изменяет время принятых визитов.</p>
    <p v-if="error" class="error" role="alert">{{ error }}</p>
    <p v-if="message" class="notice" role="status">{{ message }}</p>
    <template v-if="report">
      <div class="schedule-metrics">
        <div><strong>{{ report.visits.length }}</strong><span>Активных визитов</span></div>
        <div><strong class="risk-value">{{ risks.length }}</strong><span>С риском опоздания</span></div>
        <div><strong>{{ warnings.length }}</strong><span>Требуют уточнения</span></div>
      </div>
      <label class="inline-check"><input v-model="onlyRisks" type="checkbox" /> Только визиты с предупреждениями</label>
      <p v-if="!visible.length" class="muted">{{ report.visits.length ? "Нет обнаруженных предупреждений по текущему прогнозу." : "Активных визитов пока нет." }}</p>
      <article v-for="visit in visible" :key="(visit.source||'order')+':'+visit.order_id+':'+visit.worker_id" class="schedule-risk-row" :data-level="visit.level">
        <div class="section-title">
          <div><strong>#{{ visit.order_id }} · {{ visit.title }}</strong><p class="muted">{{ visit.worker }} · {{ orderLabels[visit.status] }}</p></div>
          <span class="status-pill" :data-tone="visit.level === 'risk' ? 'danger' : visit.level === 'warning' ? 'warning' : 'success'">{{ visit.level === 'risk' ? 'Риск' : visit.level === 'warning' ? 'Уточнить' : 'По плану' }}</span>
        </div>
        <dl class="detail-grid">
          <div><dt>План визита</dt><dd>{{ displayDate(visit.planned_start) }}</dd></div>
          <div><dt>Прогноз начала</dt><dd>{{ displayDate(visit.projected_start) }}</dd></div>
          <div><dt>Прогноз окончания</dt><dd>{{ displayDate(visit.projected_end) }}</dd></div>
          <div><dt>Отклонение от плана</dt><dd>{{ visit.delay_minutes }} мин</dd></div>
        </dl>
        <p v-if="visit.reasons.length" class="muted">{{ visit.reasons.map(reason => riskReasons[reason] || reason).join(" · ") }}</p>
        <div class="actions">
          <button @click="emit('open', visit.order_id, visit.status, visit.source)">Открыть заявку</button>
          <button v-if="admin && visit.can_requeue" class="primary" :disabled="busy || saving" @click="requeue(visit)">Вернуть в подбор</button>
        </div>
      </article>
    </template>
    <p v-else-if="busy" class="muted" role="status">Проверяем расписание…</p>
  </section>
</template>
