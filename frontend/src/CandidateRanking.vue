<script setup lang="ts">
import { factorNames, scoreText, type MatchingCandidate } from "./matching";
defineProps<{ items: MatchingCandidate[]; selected: number | null }>();
</script>
<template>
  <details v-if="items.length" class="candidate-list">
    <summary>Кандидаты (до пяти лучших и выбранный в плане)</summary>
    <p class="muted">Индивидуальная оценка не учитывает все взаимодействия в общем расписании. Выбранный мастер может иметь меньший балл.</p>
    <div v-for="candidate in items" :key="candidate.executor_id" class="candidate-card">
      <div class="section-title">
        <strong>{{ candidate.rank }}. {{ candidate.executor_name }} · {{ scoreText(candidate.score) }}</strong>
        <span v-if="candidate.executor_id === selected" class="tag">Выбран в общем плане</span>
      </div>
      <p v-if="candidate.provider_kind && candidate.provider_kind !== 'solo'">{{ candidate.provider_name }}</p>
      <p class="muted">Оценка пути от текущей очереди: {{ candidate.eta_minutes }} мин</p>
      <div class="score-factors">
        <div v-for="(value,key) in candidate.factors" :key="key">
          <div class="section-title"><span>{{ factorNames[key] || key }}</span><span>{{ value }}/100</span></div>
          <div class="factor-track"><div :style="{width:value+'%'}"></div></div>
        </div>
      </div>
    </div>
  </details>
</template>
