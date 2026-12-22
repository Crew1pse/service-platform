<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from "vue";
import { ApiError, accountResourceURL, request } from "./api";
import { subscribeLive } from "./liveEvents";
import { displayDate } from "./planning";
import { photoPath, photoSize, validatePhoto, type OrderPhoto, type PhotoList } from "./orderPhotos";

const props = defineProps<{ orderId: number; status: string }>();
const photos = ref<OrderPhoto[]>([]);
const writable = ref(false);
const limit = ref(8);
const loaded = ref(false);
const busy = ref(false);
const mutating = ref(false);
const unavailable = ref(false);
const choice = ref<File>();
const preview = ref("");
const fileInput = ref<HTMLInputElement>();
const error = ref("");
const loadError = ref("");
const message = ref("");
const canAdd = computed(() => writable.value && photos.value.length < limit.value && !unavailable.value);
let disposed = false;
let pendingRefresh = false;
let interval: ReturnType<typeof setInterval> | undefined;

function clearChoice() {
  choice.value = undefined;
  if (preview.value) URL.revokeObjectURL(preview.value);
  preview.value = "";
  if (fileInput.value) fileInput.value.value = "";
}
function selectFile(event: Event) {
  const file = (event.target as HTMLInputElement).files?.[0];
  clearChoice();
  message.value = ""; error.value = "";
  if (!file) return;
  const issue = validatePhoto(file);
  if (issue) { error.value = issue; return; }
  choice.value = file;
  if (typeof URL.createObjectURL === "function") preview.value = URL.createObjectURL(file);
}

async function refresh(force = false) {
  if (disposed || unavailable.value) return;
  if (busy.value || (mutating.value && !force)) { pendingRefresh = true; return; }
  busy.value = true;
  try {
    const data = await request<PhotoList>(photoPath(props.orderId));
    if (disposed) return;
    if (!Array.isArray(data.photos)) throw new Error("Сервер не вернул фотографии");
    photos.value = data.photos;
    writable.value = data.writable;
    limit.value = data.limit;
    loaded.value = true;
    loadError.value = "";
    if (!writable.value) clearChoice();
  } catch (e) {
    if (disposed) return;
    loadError.value = e instanceof Error ? e.message : String(e);
    if (e instanceof ApiError && [401,403,404].includes(e.status)) {
      photos.value = []; writable.value = false; unavailable.value = true; clearChoice();
    }
  } finally {
    if (!disposed) {
      busy.value = false;
      if (pendingRefresh && !mutating.value) { pendingRefresh = false; void refresh(); }
    }
  }
}

async function upload() {
  if (!choice.value || !canAdd.value || mutating.value || busy.value) return;
  const issue = validatePhoto(choice.value);
  if (issue) { error.value = issue; return; }
  error.value = ""; message.value = ""; mutating.value = true;
  try {
    const photo = await request<OrderPhoto>(photoPath(props.orderId), "POST", choice.value);
    if (disposed) return;
    if (!photos.value.some(item => item.id === photo.id)) photos.value = [...photos.value, photo];
    clearChoice();
    message.value = "Фотография сохранена";
  } catch (e) {
    if (!disposed) error.value = e instanceof Error ? e.message : String(e);
  } finally {
    if (!disposed) { mutating.value = false; pendingRefresh = false; void refresh(); }
  }
}

async function remove(photo: OrderPhoto) {
  if (mutating.value || busy.value || !writable.value || !photo.mine || !confirm("Удалить фотографию из заказа?")) return;
  mutating.value = true; error.value = ""; message.value = "";
  try {
    await request(photoPath(props.orderId, photo.id), "DELETE");
    if (!disposed) { photos.value = photos.value.filter(p => p.id !== photo.id); message.value = "Фотография удалена"; }
  } catch (e) {
    if (!disposed) error.value = e instanceof Error ? e.message : String(e);
  } finally {
    if (!disposed) { mutating.value = false; pendingRefresh = false; void refresh(); }
  }
}

const unsubscribe = subscribeLive(() => { void refresh(); });
watch(() => props.status, () => { if (["completed","cancelled"].includes(props.status)) { writable.value = false; clearChoice(); } void refresh(); });
onMounted(() => { void refresh(); interval = setInterval(() => { if (!document.hidden) void refresh(); }, 20000); });
onUnmounted(() => { disposed = true; unsubscribe(); clearChoice(); if (interval !== undefined) clearInterval(interval); });
</script>
<template>
  <section class="detail-block order-photos" aria-label="Фотографии заказа">
    <div class="section-title">
      <div><h3>Фотографии</h3><p v-if="loaded" class="muted">{{ photos.length }} из {{ limit }}</p></div>
      <button type="button" :disabled="busy || mutating" @click="unavailable = false; refresh()">Обновить</button>
    </div>
    <p v-if="loadError" class="error" role="alert">{{ loadError }}</p>
    <p v-if="error" class="error" role="alert">{{ error }}</p>
    <p v-if="message" class="notice" role="status">{{ message }}</p>
    <p v-if="busy && !loaded" class="muted">Загрузка фотографий…</p>
    <p v-else-if="loaded && !photos.length && !unavailable" class="muted">Фотографий пока нет.</p>
    <div v-if="photos.length" class="photo-grid">
      <article v-for="photo in photos" :key="photo.id" class="photo-card">
        <a :href="accountResourceURL(photoPath(orderId, photo.id))" target="_blank" rel="noopener noreferrer" :aria-label="'Открыть фотографию ' + photo.id">
          <img :src="accountResourceURL(photoPath(orderId, photo.id))" :alt="photo.kind === 'issue' ? 'Фото клиента' : 'Фото мастера'" loading="lazy" />
        </a>
        <div class="photo-meta">
          <strong>{{ photo.kind === 'issue' ? 'Фото клиента' : 'Фото мастера' }}</strong>
          <span class="muted">{{ photoSize(photo.size_bytes) }} · {{ displayDate(photo.created_at) }}</span>
          <button v-if="writable && photo.mine" class="text-button" type="button" :disabled="busy || mutating" @click="remove(photo)">Удалить</button>
        </div>
      </article>
    </div>
    <form v-if="canAdd" class="photo-upload" @submit.prevent="upload">
      <label>Добавить фото<input ref="fileInput" type="file" accept="image/jpeg,image/png" :disabled="mutating" @change="selectFile" /></label>
      <p class="muted">JPEG или PNG, до 5 МБ. Метаданные изображения удаляются при обработке.</p>
      <div v-if="choice" class="photo-selection">
        <img v-if="preview" :src="preview" alt="Предпросмотр фотографии" />
        <div><strong>{{ choice.name }}</strong><p class="muted">{{ photoSize(choice.size) }}</p></div>
        <button type="button" :disabled="mutating" @click="clearChoice()">Убрать</button>
      </div>
      <button type="submit" class="primary" :disabled="!choice || mutating || busy">{{ mutating ? 'Загрузка…' : 'Прикрепить фото' }}</button>
    </form>
    <p v-else-if="loaded && !writable && !unavailable" class="muted">Фотографии доступны только для просмотра.</p>
  </section>
</template>
