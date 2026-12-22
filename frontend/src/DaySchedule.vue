<script setup lang="ts">
import { computed } from "vue";
import { addCalendarDays, clippedInterval } from "./planning";
import { crewStatus, type CrewStatus } from "./crew";
import { orderLabels } from "./orders";
interface Shift { id: number; executor_id: number; name: string; starts_at: string; ends_at: string }
interface Work { source?: "order"|"crew"; id: number; executor_id: number; executor: string; title: string; status: string; planned_start: string; duration_minutes: number }
const props = defineProps<{ day: Date; shifts: Shift[]; orders: Work[] }>();
const emit = defineEmits<{ open: [id:number,status:string,source?:string] }>();
const end = computed(() => addCalendarDays(props.day, 1));
const format = new Intl.DateTimeFormat("ru-RU", { hour:"2-digit", minute:"2-digit" });
const lanes = computed(() => {
  const names = new Map<number,string>();
  props.shifts.forEach(s => names.set(s.executor_id,s.name));
  props.orders.forEach(o => names.set(o.executor_id,o.executor));
  return [...names].map(([id,name]) => ({
    id,name,
    shifts: props.shifts.filter(s=>s.executor_id===id).flatMap(s => {
      const interval = clippedInterval(new Date(s.starts_at),new Date(s.ends_at),props.day,end.value);
      return interval ? [{id:s.id,interval,label:format.format(new Date(s.starts_at))+"–"+format.format(new Date(s.ends_at))}] : [];
    }),
    orders: props.orders.filter(o=>o.executor_id===id).flatMap(o=>{
      const start = new Date(o.planned_start);
      const interval = clippedInterval(start,new Date(start.getTime()+o.duration_minutes*60000),props.day,end.value);
      return interval ? [{...o,interval,label:format.format(start)+" · #"+o.id+" "+o.title}] : [];
    })
  })).filter(l=>l.shifts.length || l.orders.length).sort((a,b)=>a.name.localeCompare(b.name,"ru"));
});
const ticks = computed(() => {
  const values: {left:number; label:string}[] = [];
  for (let t=props.day.getTime();t<end.value.getTime();t+=3*3600000) {
    values.push({left:(t-props.day.getTime())/(end.value.getTime()-props.day.getTime())*100,label:format.format(t)});
  }
  return values;
});
function barStyle(i:{left:number;width:number}) { return {left:i.left+"%",width:i.width+"%"}; }
</script>
<template>
  <div class="subpanel">
    <div class="section-title"><h3>Загрузка мастеров на день</h3></div>
    <div class="report-legend"><span><i class="settled"></i> Рабочая смена</span><span><i></i> Индивидуальная работа</span><span><i class="crew-color"></i> Бригадная работа</span></div>
    <div v-if="lanes.length" class="timeline-scroll">
      <div class="timeline-grid">
        <div class="timeline-axis"><span v-for="tick in ticks" :key="tick.left" :style="{left:tick.left+'%'}">{{ tick.label }}</span></div>
        <div v-for="lane in lanes" :key="lane.id" class="timeline-row">
          <strong>{{ lane.name }}</strong>
          <div class="timeline-track">
            <div v-for="tick in ticks" :key="tick.left" class="timeline-line" :style="{left:tick.left+'%'}"></div>
            <div v-for="s in lane.shifts" :key="s.id" class="timeline-shift" :style="barStyle(s.interval)" :title="s.label">{{ s.label }}</div>
            <button v-for="o in lane.orders" :key="(o.source||'order')+':'+o.id" class="timeline-order" :class="{'crew-work':o.source==='crew'}" :style="barStyle(o.interval)" :title="o.label+' · '+(o.source==='crew' ? crewStatus[o.status as CrewStatus]||o.status : orderLabels[o.status]||o.status)" @click="emit('open',o.id,o.status,o.source)">{{ o.label }}</button>
          </div>
        </div>
      </div>
    </div>
    <p v-else class="muted">На этот день смен и работ нет.</p>
  </div>
</template>

<style scoped>
.timeline-order.crew-work,.report-legend .crew-color {background:#7564bd;color:white;}
</style>
