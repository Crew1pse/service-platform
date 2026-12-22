<script setup lang="ts">
import ScheduleMonitor from "./ScheduleMonitor.vue";
import { ref, computed, onMounted } from "vue";
import DaySchedule from "./DaySchedule.vue";
import WeekSchedule from "./WeekSchedule.vue";
import { request } from "./api";
import type { Page } from "./organizations";
import { competencies } from "./matching";
import { skills, localDate, displayDate, calendarStart, addCalendarDays, type Skill } from "./planning";
type Worker = {
  id: number;
  name: string;
  email: string;
  skill: Skill;
  online: boolean;
  rating: number;
  customer_rating: number | null;
  review_count: number;
  competencies: string[];
  location_updated_at: string | null;
  latitude: number | null;
  longitude: number | null;
};
type Shift = {
  id: number;
  executor_id: number;
  name: string;
  starts_at: string;
  ends_at: string;
};
const props = defineProps<{
  admin: boolean;
  mode: "schedule" | "workers";
  accountId: number;
}>();
const emit = defineEmits<{ "open-order": [id:number,status:string]; "open-crew": [] }>();
function openWork(id:number,status:string,source?:string) {
  if(source==="crew") emit("open-crew"); else emit("open-order",id,status);
}
type PlannedOrder = {
  executor_id: number;
  id: number;
  title: string;
  executor: string;
  status: string;
  planned_start: string;
  duration_minutes: number;
  required_skill?: Skill;
  late_at?: string | null;
};
const scheduled = ref<PlannedOrder[]>([]);
const crewScheduled = ref<PlannedOrder[]>([]);
const workerQuery=ref(""), appliedWorkerQuery=ref("");
const workerCursor=ref(0), previousCursors=ref<number[]>([]), nextWorkerCursor=ref(0);
const workers = ref<Worker[]>([]), shifts = ref<Shift[]>([]), target = ref(0);
const starts = ref(localDate(new Date())), ends = ref(localDate(new Date(Date.now()+8*3600000)));
const editing = ref<number>();
const calendarMode = ref<"week"|"day">("week");
const chosenDate = ref(localDate(new Date()).slice(0,10));
const rangeStart = computed(()=>calendarStart(new Date(chosenDate.value+"T00:00:00"),calendarMode.value));
const rangeEnd = computed(()=>addCalendarDays(rangeStart.value,calendarMode.value==="week"?7:1));
const showWorker = ref(0);
const visibleShifts = computed(()=>shifts.value.filter(s=>!showWorker.value || s.executor_id===showWorker.value));
const visibleOrders = computed(()=>scheduled.value.filter(o=>!showWorker.value || o.executor_id===showWorker.value));
const visibleCrew = computed(()=>crewScheduled.value.filter(o=>!showWorker.value || o.executor_id===showWorker.value));
const calendarWorks = computed(() => [
  ...visibleOrders.value.map(o=>({...o,source:"order" as const})),
  ...visibleCrew.value.map(o=>({...o,source:"crew" as const,title:o.required_skill ? "Бригада · "+skills[o.required_skill] : "Сложный заказ"})),
].sort((a,b)=>Date.parse(a.planned_start)-Date.parse(b.planned_start) || a.executor_id-b.executor_id));
const busy = ref(false),
  error = ref(""),
  message = ref("");
async function refreshWorkers() {
  const params=new URLSearchParams({paged:"1",limit:"50",after_id:String(workerCursor.value),q:appliedWorkerQuery.value});
  const result=await request<Page<Worker>>("/workers?"+params);
  workers.value=result.items;
  nextWorkerCursor.value=result.next_after_id;
  if (!props.admin) target.value=props.accountId;
  else if (!target.value || (!editing.value && !workers.value.some(w=>w.id===target.value))) target.value=workers.value[0]?.id ?? 0;
}
async function refreshSchedule() {
  if (props.mode !== "schedule") return;
  const range = new URLSearchParams({from:rangeStart.value.toISOString(),to:rangeEnd.value.toISOString()});
  if (props.admin && showWorker.value) range.set("worker_id",String(showWorker.value));
  const result = await request<{shifts:Shift[]; orders:PlannedOrder[]; crew:PlannedOrder[]}>("/schedule?"+range);
  shifts.value = result.shifts;
  scheduled.value = result.orders; crewScheduled.value = result.crew || [];
}
async function refresh() {
  await refreshWorkers();
  await refreshSchedule();
}
async function searchWorkers() {
  await run(async()=>{
    workerCursor.value=0;previousCursors.value=[];appliedWorkerQuery.value=workerQuery.value.trim();
    await refreshWorkers();
  });
}
async function pageWorkers(next:boolean) {
  await run(async()=>{
    const old=workerCursor.value;
    const cursor=next?nextWorkerCursor.value:previousCursors.value.at(-1);
    if(cursor===undefined || (next && !cursor))return;
    workerCursor.value=cursor;
    try {
      await refreshWorkers();
      if(next)previousCursors.value.push(old);else previousCursors.value.pop();
    } catch(e) { workerCursor.value=old;throw e; }
  });
}
async function run(action: () => Promise<void>) {
  if (busy.value) return;
  error.value = "";
  message.value = "";
  busy.value = true;
  try {
    await action();
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e);
  } finally {
    busy.value = false;
  }
}
async function saveWorker(w: Worker) {
  await run(async () => {
    await request("/workers/" + w.id, "PUT", {
      skill: w.skill,
      rating: w.rating,
    });
    await refresh();
    message.value = "Профиль обновлён";
  });
}
async function saveCompetencies(w: Worker) {
  await run(async () => {
    await request("/workers/" + w.id + "/competencies","PUT",{codes:w.competencies});
    await refresh();
    message.value = "Компетенции сохранены";
  });
}
async function availability(w: Worker) {
  await run(async () => {
    await request("/availability", "PUT", { online: !w.online });
    await refresh();
  });
}
function refreshCalendar() {
  shifts.value = []; scheduled.value = []; crewScheduled.value = [];
  void run(refreshSchedule);
}
function moveCalendar(direction: number) {
  if (busy.value) return;
  chosenDate.value = localDate(addCalendarDays(rangeStart.value,direction*(calendarMode.value==="week"?7:1))).slice(0,10);
  refreshCalendar();
}
function changedDate() {
  if (!chosenDate.value) chosenDate.value=localDate(new Date()).slice(0,10);
  refreshCalendar();
}
function setMode(mode:"week"|"day") {
  if (busy.value || calendarMode.value===mode) return;
  calendarMode.value=mode;
  refreshCalendar();
}
function editShift(s: Shift) {
  editing.value=s.id;
  target.value=s.executor_id;
  starts.value=localDate(new Date(s.starts_at));
  ends.value=localDate(new Date(s.ends_at));
}
function resetShift() {
  editing.value=undefined;
  const start = rangeStart.value;
  const date = new Date(start); date.setHours(9,0,0,0);
  starts.value=localDate(date);
  ends.value=localDate(new Date(date.getTime()+8*3600000));
}
async function addShift() {
  await run(async () => {
    const id=editing.value;
    await request(id ? "/shifts/"+id : "/shifts", id ? "PUT" : "POST", {
      executor_id: target.value,
      starts_at: new Date(starts.value).toISOString(),
      ends_at: new Date(ends.value).toISOString(),
    });
    editing.value=undefined;
    chosenDate.value=starts.value.slice(0,10);
    await refresh();
    message.value = id ? "Смена изменена" : "Смена добавлена";
  });
}
async function removeShift(id: number) {
  if (confirm("Удалить смену?"))
    await run(async () => {
      await request("/shifts/" + id, "DELETE");
      if (editing.value===id) resetShift();
      await refresh();
    });
}
onMounted(() => run(refresh));
</script>
<template>
  <section>
    <header>
      <h2>{{ mode === "workers" ? "Исполнители" : "Рабочие смены" }}</h2>
      <button :disabled="busy" @click="run(refresh)">Обновить</button>
    </header>
    <p v-if="error" class="error" role="alert">{{ error }}</p>
    <p v-if="message" class="notice">{{ message }}</p>
    <form v-if="admin" class="worker-search" @submit.prevent="searchWorkers">
      <label>Поиск мастера<input v-model="workerQuery" maxlength="100" placeholder="Имя или электронная почта" /></label>
      <div class="actions">
        <button type="submit" :disabled="busy">Найти</button>
        <button type="button" :disabled="busy || !previousCursors.length" @click="pageWorkers(false)">Предыдущие</button>
        <button type="button" :disabled="busy || !nextWorkerCursor" @click="pageWorkers(true)">Следующие</button>
      </div>
      <p class="muted" aria-live="polite">{{ workers.length ? 'Мастеров на странице: '+workers.length : 'Мастера не найдены' }}</p>
    </form>
    <div v-if="mode === 'workers' || !admin">
      <article v-for="w in workers" :key="w.id">
        <div>
          <strong>{{ w.name }}</strong>
          <p class="muted">{{ w.email }}</p>
          <p>
            {{ skills[w.skill] }} · {{ w.online ? "На линии" : "Не на линии" }}
          </p>
          <p class="muted">
            Координаты: {{ w.latitude ?? "—" }}, {{ w.longitude ?? "—" }}
          <br />Обновлены: {{ displayDate(w.location_updated_at) }}
          </p>
        </div>
        <form v-if="admin" @submit.prevent="saveWorker(w)">
          <label
            >Квалификация<select v-model="w.skill">
              <option v-for="(label, key) in skills" :key="key" :value="key">
                {{ label }}
              </option>
            </select></label
          >
          <p v-if="w.customer_rating != null">Отзывы: {{ w.customer_rating }}/5 ({{ w.review_count }})</p>
          <label
            >Базовый рейтинг (0–100)<input
              v-model.number="w.rating"
              type="number"
              min="0"
              max="100"
              required
          /></label>
          <button :disabled="busy">Сохранить квалификацию</button>
          <details class="subpanel">
            <summary>Подтверждённые компетенции</summary>
            <label v-for="(item,code) in competencies" :key="code" class="inline-check">
              <input type="checkbox" :value="code" v-model="w.competencies" /> {{ item.label }}
            </label>
            <button type="button" :disabled="busy" @click="saveCompetencies(w)">Сохранить компетенции</button>
          </details>
        </form>
        <button v-else :disabled="busy" @click="availability(w)">
          {{ w.online ? "Уйти с линии" : "Выйти на линию" }}
        </button>
      </article>
    </div>
    <template v-if="mode === 'schedule'">
      <ScheduleMonitor :admin="admin" :worker-id="showWorker || undefined" @open="openWork" @requeued="run(refresh)" />
      <div class="calendar-controls">
        <div class="actions"><button :disabled="busy" @click="setMode('week')" :aria-pressed="calendarMode==='week'">Неделя</button><button :disabled="busy" @click="setMode('day')" :aria-pressed="calendarMode==='day'">День</button></div>
        <div class="actions"><button :disabled="busy" @click="moveCalendar(-1)" aria-label="Предыдущий период">←</button><input type="date" aria-label="Дата расписания" v-model="chosenDate" :disabled="busy" @change="changedDate" /><button :disabled="busy" @click="moveCalendar(1)" aria-label="Следующий период">→</button></div>
        <label v-if="admin">Мастер<select aria-label="Мастер" v-model.number="showWorker" :disabled="busy" @change="refreshCalendar"><option :value="0">Все мастера</option><option v-if="showWorker && !workers.some(w=>w.id===showWorker)" :value="showWorker">Мастер #{{ showWorker }}</option><option v-for="w in workers" :key="w.id" :value="w.id">{{ w.name }}</option></select></label>
      </div>
      <WeekSchedule v-if="calendarMode==='week'" :start="rangeStart" :shifts="visibleShifts" :orders="calendarWorks" @open="openWork" />
      <DaySchedule v-else :day="rangeStart" :shifts="visibleShifts" :orders="calendarWorks" @open="openWork" />
      <p v-if="visibleCrew.length" class="muted">Бригадные и индивидуальные работы показаны в одном календаре. Выбери бригадную запись, чтобы перейти к совместным заказам.</p>

      <form @submit.prevent="addShift">
        <h3>{{ editing ? "Редактирование смены" : "Новая смена" }}</h3>
        <label v-if="admin"
          >Исполнитель<select v-model.number="target" :disabled="!!editing" required>
            <option v-if="target && !workers.some(w=>w.id===target)" :value="target">Мастер #{{ target }}</option>
            <option v-for="w in workers" :key="w.id" :value="w.id">
              {{ w.name }}
            </option>
          </select></label
        >
        <div class="form-grid">
          <label
            >Начало смены<input
              v-model="starts"
              type="datetime-local"
              required /></label
          ><label
            >Конец смены<input v-model="ends" type="datetime-local" required
          /></label>
        </div>
        <button class="primary" :disabled="busy || !target">
          {{ editing ? "Сохранить изменения" : "Добавить смену" }}
        </button>
        <button v-if="editing" type="button" @click="resetShift">Отменить редактирование</button>
      </form>
      <article v-for="s in visibleShifts" :key="s.id">
        <div>
          <strong>{{ s.name }}</strong>
          <p>{{ displayDate(s.starts_at) }} — {{ displayDate(s.ends_at) }}</p>
        </div>
        <div class="actions"><button :disabled="busy" @click="editShift(s)">Изменить</button><button :disabled="busy" @click="removeShift(s.id)">Удалить</button></div>
      </article>
      <p v-if="!visibleShifts.length" class="muted">Смен пока нет.</p>
      <h2 class="mt-6">Назначенные работы</h2>
      <article v-for="o in visibleOrders" :key="o.id">
        <div>
          <strong>#{{ o.id }} {{ o.title }}</strong>
          <p>
            {{ o.executor }} · {{ displayDate(o.planned_start) }} ·
            {{ o.duration_minutes }} мин
          </p>
        </div>
        <button @click="emit('open-order',o.id,o.status)">Открыть заявку</button>
      </article>
      <p v-if="!visibleOrders.length" class="muted">Назначенных работ нет.</p>
    </template>
    <p class="muted">
      Для назначения требуются координаты, статус «На линии», подходящая
      квалификация и активная смена. Подбор учитывает свободные окна и дорогу до соседних визитов.
    </p>
  </section>
</template>
