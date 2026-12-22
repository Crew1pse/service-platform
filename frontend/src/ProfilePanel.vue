<script setup lang="ts">
import { onMounted, ref } from "vue";
import { request } from "./api";
import { roleNames, type Account } from "./accounts";
const props = defineProps<{ account: Account }>();
const emit = defineEmits<{ updated: [account: Account]; signedOut: [] }>();
const name = ref(props.account.name), phone = ref(props.account.phone);
const oldPassword = ref(""), newPassword = ref(""), confirm = ref("");
const busy = ref(false), error = ref(""), notice = ref("");
type SessionInfo = { active: number; limit: number };
const sessions = ref<SessionInfo | null>(null);
const loadingSessions = ref(false);
const sessionError = ref("");
const confirmRevoke = ref(false);

async function loadSessions() {
  loadingSessions.value = true; sessionError.value = "";
  try { sessions.value = await request<SessionInfo>("/profile/sessions"); }
  catch (e) { sessionError.value = e instanceof Error ? e.message : String(e); }
  finally { loadingSessions.value = false; }
}
onMounted(loadSessions);

function revokeOthers() {
  void run(async () => {
    sessions.value = await request<SessionInfo>("/profile/sessions/revoke-others", "POST");
    sessionError.value = "";
    confirmRevoke.value = false;
    notice.value = "Другие сессии завершены. Текущий вход сохранён.";
  });
}
async function run(action: () => Promise<void>) {
  if (busy.value) return;
  busy.value = true; error.value = ""; notice.value = "";
  try { await action(); } catch (e) { error.value = e instanceof Error ? e.message : String(e); }
  finally { busy.value = false; }
}
function save() {
  void run(async () => {
    emit("updated", await request<Account>("/profile", "PUT", { name: name.value, phone: phone.value }));
    notice.value = "Профиль сохранён";
  });
}
function change() {
  void run(async () => {
    if (newPassword.value !== confirm.value) throw new Error("Пароли не совпадают");
    await request("/profile/password", "POST", { old_password: oldPassword.value, new_password: newPassword.value });
    emit("signedOut");
  });
}
</script>
<template>
  <section>
    <h2>Личные данные</h2>
    <p class="muted">{{ account.email }} · {{ roleNames[account.role] }}</p>
    <p class="notice" v-if="notice" role="status">{{ notice }}</p>
    <p class="error" v-if="error" role="alert">{{ error }}</p>
    <form @submit.prevent="save">
      <label>Имя<input v-model.trim="name" required minlength="2" maxlength="100" autocomplete="name" /></label>
      <label>Телефон (необязательно)<input v-model.trim="phone" type="tel" maxlength="24" autocomplete="tel" /></label>
      <button class="primary" :disabled="busy">Сохранить</button>
    </form>
    <div class="account-divider">
      <h2>Безопасность</h2>
      <h3>Активные входы</h3>
      <p v-if="loadingSessions" class="muted" role="status">Загрузка сведений о сессиях…</p>
      <p v-else-if="sessionError" class="error" role="alert">{{ sessionError }}</p>
      <p v-else-if="sessions">Активные сессии: {{ sessions.active }}. Лимит: {{ sessions.limit }}.</p>
      <p class="muted">Если вы входили на чужом устройстве, завершите остальные сессии. Этот вход останется активным.</p>
      <div v-if="confirmRevoke">
        <p>Завершить все остальные входы в аккаунт?</p>
        <button type="button" :disabled="busy || loadingSessions" @click="revokeOthers">Да, завершить</button>
        <button type="button" :disabled="busy" @click="confirmRevoke = false">Отмена</button>
      </div>
      <div v-else>
        <button type="button" :disabled="busy || loadingSessions" @click="confirmRevoke = true">Завершить другие сессии</button>
        <button type="button" :disabled="busy || loadingSessions" @click="loadSessions">Обновить</button>
      </div>
      <h3>Смена пароля</h3>
      <p class="muted">После смены пароля все сессии аккаунта будут завершены.</p>
      <form @submit.prevent="change">
        <label>Текущий пароль<input v-model="oldPassword" type="password" autocomplete="current-password" required /></label>
        <label>Новый пароль<input v-model="newPassword" type="password" autocomplete="new-password" minlength="12" required /></label>
        <label>Повторите пароль<input v-model="confirm" type="password" autocomplete="new-password" required /></label>
        <button :disabled="busy">Сменить пароль</button>
      </form>
    </div>
  </section>
</template>
