<script setup lang="ts">
import type { Inbox, Notification } from "./support";
import { displayDate } from "./planning";
defineProps<{ inbox: Inbox; error: string }>();
const emit = defineEmits<{ refresh: []; read: [through: number]; opened: [notice: Notification] }>();
</script>
<template>
  <section>
    <div class="section-title"><h2>Уведомления</h2><div class="actions">
      <button @click="emit('refresh')">Обновить</button>
      <button :disabled="!inbox.unread || !inbox.entries.length" @click="emit('read',inbox.entries[0].id)">Отметить прочитанными</button>
    </div></div>
    <p v-if="error" class="error" role="alert">{{ error }}</p>
    <article v-for="n in inbox.entries" :key="n.id" :class="{ unread: !n.read_at }">
      <div><strong>{{ n.message }}</strong><p class="muted">{{ displayDate(n.created_at) }} · {{ n.read_at ? "Прочитано" : "Новое" }}</p></div>
      <button @click="emit('opened',n)">Открыть</button>
    </article>
    <p v-if="!inbox.entries.length" class="muted">Уведомлений пока нет.</p>
  </section>
</template>
