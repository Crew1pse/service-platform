<script setup lang="ts">
import { ref } from "vue";
import { request } from "./api";
const props = defineProps<{ orderId: number }>();
const emit = defineEmits<{ saved: [] }>();
const open = ref(false), rating = ref(5), comment = ref(""), busy = ref(false), error = ref("");
async function submit() {
  if (busy.value) return;
  busy.value = true; error.value = "";
  try {
    await request("/orders/" + props.orderId + "/review", "POST", { rating: rating.value, comment: comment.value });
    emit("saved");
  } catch(e) { error.value = e instanceof Error ? e.message : String(e); }
  finally { busy.value = false; }
}
</script>
<template>
  <button v-if="!open" @click="open = true">Оставить отзыв</button>
  <form v-else class="review-form" @submit.prevent="submit">
    <label>Оценка<select v-model.number="rating"><option v-for="n in [5,4,3,2,1]" :key="n" :value="n">{{ n }} из 5</option></select></label>
    <label>Комментарий<textarea v-model.trim="comment" maxlength="1000" /></label>
    <p v-if="error" class="error" role="alert">{{ error }}</p>
    <div class="actions"><button class="primary" :disabled="busy">Отправить</button><button type="button" :disabled="busy" @click="open = false">Отмена</button></div>
  </form>
</template>
