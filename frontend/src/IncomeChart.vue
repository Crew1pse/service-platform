<script setup lang="ts">
import { computed } from "vue";
import { money, type Settlement } from "./commerce";
const props = defineProps<{ entries: Settlement[] }>();
const days = computed(() => {
  const format = new Intl.DateTimeFormat("ru-RU", { day: "numeric", month: "short" });
  return Array.from({ length: 7 }, (_, index) => {
    const start = new Date();
    start.setHours(0,0,0,0);
    start.setDate(start.getDate() - 6 + index);
    const end = new Date(start);
    end.setDate(start.getDate() + 1);
    const total = props.entries.reduce((sum, entry) => {
      const time = new Date(entry.created_at).getTime();
      return time >= start.getTime() && time < end.getTime() ? sum + entry.net_minor : sum;
    }, 0);
    return { label: format.format(start), total };
  });
});
const max = computed(() => Math.max(1, ...days.value.map(d => d.total)));
</script>
<template>
  <div class="subpanel">
    <div class="section-title"><h3>Начисления за 7 дней</h3><span class="muted">По последним 200 записям</span></div>
    <div class="finance-chart" role="list" aria-label="Начисления исполнителям за семь дней">
      <div v-for="(day,index) in days" :key="day.label" class="finance-day" role="listitem" :aria-label="day.label + ': ' + money(day.total)">
        <span class="muted chart-value">{{ money(day.total) }}</span>
        <span class="bar" :class="{ today: index === 6 }" :style="{ height: (day.total / max * 76) + '%' }" aria-hidden="true"></span>
        <span class="muted">{{ day.label }}</span>
      </div>
    </div>
    <p v-if="days.every(d => d.total === 0)" class="muted">За последние семь дней начислений нет.</p>
  </div>
</template>
