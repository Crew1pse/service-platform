<script setup lang="ts">
import { computed } from "vue";
interface Shift { id: number; name: string; starts_at: string; ends_at: string }
interface PlannedOrder { source?:"order"|"crew"; executor_id?:number; id: number; title: string; executor: string; planned_start: string | null; duration_minutes: number; status: string }
const props = defineProps<{ shifts: Shift[]; orders: PlannedOrder[]; start: Date }>();
const emit = defineEmits<{ open: [id:number,status:string,source?:string] }>();
const formatDate = new Intl.DateTimeFormat("ru-RU", { weekday: "short", day: "numeric", month: "short" });
const formatTime = new Intl.DateTimeFormat("ru-RU", { hour: "2-digit", minute: "2-digit" });
const week = computed(() => {
  const monday = props.start;
  return Array.from({length: 7}, (_, i) => {
    const start = new Date(monday); start.setDate(start.getDate() + i);
    const end = new Date(start); end.setDate(end.getDate() + 1);
    const shifts = props.shifts.filter(s => new Date(s.starts_at) < end && new Date(s.ends_at) > start)
      .map(s => ({ id: s.id, name: s.name, time: formatTime.format(new Date(Math.max(start.getTime(), Date.parse(s.starts_at)))) + "–" + (Date.parse(s.ends_at) >= end.getTime() ? "24:00" : formatTime.format(new Date(s.ends_at))) }));
    const orders = props.orders.filter(o => o.planned_start && new Date(Date.parse(o.planned_start) + o.duration_minutes * 60000) > start && new Date(o.planned_start) < end)
      .map(o => ({ id: o.id, source:o.source, worker:o.executor_id, title: o.title, time: formatTime.format(new Date(Math.max(start.getTime(), Date.parse(o.planned_start!)))), executor: o.executor, status: o.status }));
    return { label: formatDate.format(start), shifts, orders, today: start.toDateString() === new Date().toDateString() };
  });
});
</script>
<template>
  <div class="subpanel">
    <h3>Расписание на неделю</h3>
    <div class="report-legend"><span><i></i> Индивидуальная работа</span><span><i class="crew-color"></i> Бригадная работа</span></div>
    <div class="week-grid">
      <div v-for="day in week" :key="day.label" class="week-day" :class="{ 'current-day': day.today }">
        <h3>{{ day.label }}</h3>
        <div v-for="s in day.shifts" :key="'s'+s.id" class="week-event"><strong>{{ s.time }}</strong><p>{{ s.name }}</p></div>
        <button v-for="o in day.orders" :key="(o.source||'order')+':'+o.id+':'+o.worker" class="week-event order" :class="{'crew-work':o.source==='crew'}" @click="emit('open',o.id,o.status,o.source)"><strong>{{ o.time }} · #{{ o.id }}</strong><p>{{ o.title }}</p><p>{{ o.executor }}</p></button>
        <p v-if="!day.shifts.length && !day.orders.length" class="muted">Свободно</p>
      </div>
    </div>
  </div>
</template>

<style scoped>
.week-event.crew-work {border-color:#9c8bdf;background:#7564bd25;}
.report-legend .crew-color {background:#7564bd;}
</style>
