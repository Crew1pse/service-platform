<script setup lang="ts">
import { computed, onUnmounted, ref } from "vue";
import { ApiError, request } from "./api";
import { readSolveDraft, newSolveDraft, saveSolveDraft, clearSolveDraft, solveIdPattern } from "./optimizationDraft";

const props = defineProps<{ accountId: number }>();
const pending = ref(readSolveDraft(props.accountId));

type Result = { status: string; total_cost?: number; assignments: { order_index: number; executor_index: number }[] };
const costs = ref<number[][]>(pending.value?.costs.map(row => [...row]) ?? [[12,4,9],[3,8,7]]);
const result = ref<Result | null>(null);
const busy = ref(false);
const background = ref(false);
const jobState = ref("");
let disposed = false;
onUnmounted(() => { disposed = true; });
type Job = { job_id: string; status: "queued" | "running" | "completed" | "failed" | "expired"; result?: Result };
const pause = (ms: number) => new Promise<void>(resolve => setTimeout(resolve, ms));
const error = ref("");
const columns = computed(() => costs.value[0]?.length ?? 0);
function resizeRows(delta: number) {
  if (delta > 0 && costs.value.length < 20) costs.value.push(Array(columns.value).fill(10));
  else if (delta < 0 && costs.value.length > 1) costs.value.pop();
  result.value = null;
}
function resizeColumns(delta: number) {
  if (delta > 0 && columns.value < 20) costs.value.forEach(row=>row.push(10));
  else if (delta < 0 && columns.value > 1) costs.value.forEach(row=>row.pop());
  result.value = null;
}
function selected(row: number, col: number) {
  return result.value?.assignments.some(a=>a.order_index===row && a.executor_index===col);
}
function forgetPending() {
  if (busy.value || !pending.value) return;
  clearSolveDraft(props.accountId, pending.value.request_key);
  pending.value = null;
  jobState.value = "Ожидание остановлено. Уже отправленный расчёт может завершиться на сервере.";
}
function finishPending(key: string) {
  clearSolveDraft(props.accountId, key);
  if (pending.value?.request_key === key) pending.value = null;
}
async function calculate(inBackground = false) {
  if (busy.value || (!inBackground && pending.value)) return;
  error.value = ""; result.value = null;
  if (pending.value && !readSolveDraft(props.accountId)) {
    pending.value = null;
    error.value = "Срок локального ожидания истёк. Запустите новый расчёт.";
    return;
  }
  if (costs.value.length > columns.value) { error.value = "Исполнителей должно быть не меньше, чем заявок."; return; }
  if (costs.value.some(row=>row.some(v=>!Number.isInteger(v) || v < 0 || v > 100000))) {
    error.value = "Затраты должны быть целыми числами от 0 до 100 000."; return;
  }
  busy.value = true; background.value = inBackground; jobState.value = "";
  try {
    if (!inBackground) {
      result.value = await request<Result>("/optimization/demo","POST",{costs:costs.value});
      return;
    }
    if (!pending.value) {
      const draft = newSolveDraft(costs.value);
      if (!saveSolveDraft(props.accountId, draft)) {
        throw new Error("Не удалось сохранить ключ расчёта в браузере. Включите хранилище вкладки.");
      }
      pending.value = draft;
    }
    const draft = pending.value;
    let job = draft.job_id
      ? await request<Job>("/optimization/jobs/"+encodeURIComponent(draft.job_id))
      : await request<Job>("/optimization/jobs","POST",{costs:draft.costs,request_key:draft.request_key});
    if (disposed) return;
    if (!solveIdPattern.test(job.job_id)) throw new Error("Некорректный идентификатор расчёта");
    if (draft.job_id && draft.job_id !== job.job_id) throw new Error("Получен другой расчёт");
    draft.job_id = job.job_id;
    saveSolveDraft(props.accountId, draft);
    const deadline = Date.now()+190000;
    let pollFailed = false;
    while (!disposed) {
      if (job.status === "completed" && job.result) {
        result.value = job.result; jobState.value = "Фоновый расчёт завершён";
        finishPending(draft.request_key); return;
      }
      if (job.status === "failed" || job.status === "expired") {
        finishPending(draft.request_key);
        throw new Error("Фоновый расчёт не завершён. Можно начать новый.");
      }
      if (Date.now() >= deadline) {
        throw new Error("Ожидание ответа прервано. Продолжите проверку того же расчёта.");
      }
      jobState.value = pollFailed ? "Связь временно недоступна. Проверяем тот же расчёт…" : job.status === "running" ? "Выполняется фоновым worker" : "Ожидает в очереди";
      await pause(pollFailed ? 2000 : 1000);
      if (disposed) return;
      try {
        const next: Job = await request<Job>("/optimization/jobs/"+encodeURIComponent(draft.job_id));
        if (next.job_id !== draft.job_id) throw new Error("Получен другой расчёт");
        job = next;
        pollFailed = false;
      } catch (e) {
        if (!(e instanceof ApiError) || ![0, 502, 503, 504].includes(e.status)) throw e;
        pollFailed = true;
      }
    }
  } catch(e) {
    if (!disposed) {
      if (pending.value && e instanceof ApiError && [404, 409, 422].includes(e.status))
        finishPending(pending.value.request_key);
      error.value = e instanceof Error ? e.message : "Ошибка расчёта";
      jobState.value = pending.value ? "Ключ сохранён. Продолжите проверку без создания нового расчёта." : "";
    }
  } finally { busy.value = false; background.value = false; }
}
</script>
<template>
  <section>
    <div class="section-title"><h2>Эксперимент OR-Tools</h2><div class="actions"><button class="primary" :disabled="busy || !!pending" @click="calculate(false)">{{ busy && !background ? 'Расчёт…' : 'Рассчитать' }}</button><button :disabled="busy" @click="calculate(true)">{{ busy && background ? 'В очереди…' : pending ? 'Продолжить расчёт' : 'В фоне' }}</button></div></div>
    <p class="muted">Измените затраты для пар «заявка — исполнитель». Решатель минимизирует сумму затрат и назначает каждого мастера не более одного раза. Реальные заявки не изменяются.</p>
    <p v-if="error" class="error" role="alert">{{ error }}</p>
    <p v-if="jobState" class="muted" role="status">{{ jobState }}</p>
    <div v-if="pending && !busy" class="actions">
      <p class="muted">Сохранён предыдущий запрос. Продолжите ожидание или откажитесь от него.</p>
      <button @click="forgetPending">Прекратить ожидание</button>
    </div>
    <div class="actions">
      <button :disabled="busy || !!pending || costs.length >= 20" @click="resizeRows(1)">+ Заявка</button>
      <button :disabled="busy || !!pending || costs.length <= 1" @click="resizeRows(-1)">− Заявка</button>
      <button :disabled="busy || !!pending || columns >= 20" @click="resizeColumns(1)">+ Исполнитель</button>
      <button :disabled="busy || !!pending || columns <= 1" @click="resizeColumns(-1)">− Исполнитель</button>
    </div>
    <div class="table-scroll">
      <table class="data-table cost-table">
        <thead><tr><th>Заявка</th><th v-for="(_,j) in costs[0]" :key="j">Мастер {{ j+1 }}</th></tr></thead>
        <tbody><tr v-for="(row,i) in costs" :key="i"><th>{{ i+1 }}</th><td v-for="(_,j) in row" :key="j" :class="{ 'chosen-cell': selected(i,j) }"><input v-model.number="row[j]" type="number" min="0" max="100000" :disabled="busy || !!pending" :aria-label="'Затраты заявки '+(i+1)+' и мастера '+(j+1)" @input="result = null" /></td></tr></tbody>
      </table>
    </div>
    <div v-if="result" class="subpanel" role="status">
      <h3>Результат расчёта</h3><div class="metrics"><div><p>Статус решателя</p><strong>{{ result.status }}</strong></div><div><p>Затраты</p><strong>{{ result.total_cost ?? '—' }}</strong></div><div><p>Назначено</p><strong>{{ result.assignments.length }}</strong></div></div>
      <p v-for="a in result.assignments" :key="a.order_index">Заявка {{ a.order_index+1 }} → мастер {{ a.executor_index+1 }} · {{ costs[a.order_index][a.executor_index] }}</p>
      <p v-if="!result.assignments.length" class="muted">Допустимых назначений нет.</p>
    </div>
  </section>
</template>
