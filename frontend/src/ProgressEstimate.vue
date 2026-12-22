<script setup lang="ts">
import { ref, watch } from "vue";
import { request } from "./api";
import { displayDate } from "./planning";
const props = defineProps<{ orderId: number; initial?: string | null }>();
const emit = defineEmits<{ saved: [] }>();
const remaining = ref(30);
const finish = ref(props.initial);
const busy = ref(false);
const error = ref("");
const message = ref("");
watch(() => props.initial, value => { finish.value = value; });
async function save() {
  if (busy.value) return;
  if (!Number.isInteger(remaining.value) || remaining.value < 1 || remaining.value > 480) {
    error.value = "Укажите от 1 до 480 минут";
    return;
  }
  busy.value = true;
  error.value = ""; message.value = "";
  try {
    const response = await request<{ estimated_finish_at: string }>("/orders/" + props.orderId + "/progress-estimate", "PUT", { remaining_minutes: remaining.value });
    finish.value = response.estimated_finish_at;
    message.value = "Оценка сохранена. Диспетчер увидит изменение прогноза.";
    emit("saved");
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e);
  } finally { busy.value = false; }
}
</script>
<template>
  <form class="detail-block progress-estimate" @submit.prevent="save">
    <h3>Оценка времени завершения</h3>
    <p class="muted">Если работа займёт больше или меньше времени, обновите оценку. Назначенные визиты не переносятся автоматически.</p>
    <p v-if="finish">Ожидаемое окончание: <strong>{{ displayDate(finish) }}</strong></p>
    <div class="actions">
      <label>Осталось минут<input v-model.number="remaining" type="number" min="1" max="480" step="1" required /></label>
      <button type="submit" :disabled="busy">Сохранить оценку</button>
    </div>
    <p v-if="error" class="error" role="alert">{{ error }}</p>
    <p v-if="message" class="notice" role="status">{{ message }}</p>
  </form>
</template>
