<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from "vue";
import { request } from "./api";
import { accountLink, type Account } from "./accounts";

type Mode = "login" | "register" | "forgot" | "resend" | "verify" | "reset";
const props = defineProps<{ initialNotice?: string; initialMode?: "login" | "register"; initialRole?: "client" | "executor"; demoMode?: boolean }>();
const emit = defineEmits<{ signedIn: [account: Account]; back: [] }>();
const mode = ref<Mode>(props.initialMode || "login");
const email = ref(""), name = ref(""), password = ref(""), confirm = ref("");
const role = ref<"client" | "executor">(props.initialRole || "client");
const token = ref("");
const busy = ref(false), error = ref(""), notice = ref(props.initialNotice || "");
const titles: Record<Mode, string> = {
  login: "Вход в платформу", register: "Создать аккаунт",
  forgot: "Восстановление пароля", resend: "Подтверждение почты",
  verify: "Подтвердите почту", reset: "Новый пароль",
};
const button = computed(() => ({
  login: "Войти", register: "Зарегистрироваться", forgot: "Отправить ссылку",
  resend: "Отправить повторно", verify: "Подтвердить", reset: "Сохранить пароль",
})[mode.value]);
const hasPassword = computed(() => ["login", "register", "reset"].includes(mode.value));
const isNewPassword = computed(() => ["register", "reset"].includes(mode.value));

function go(next: Mode, message = "") {
  mode.value = next;
  password.value = "";
  confirm.value = "";
  error.value = "";
  notice.value = message;
  if (next !== "verify" && next !== "reset") token.value = "";
}
function readLink() {
  const link = accountLink();
  if (link) {
    go(link.mode);
    token.value = link.token;
    history.replaceState(null, "", location.pathname + location.search);
  }
}
onMounted(() => { readLink(); window.addEventListener("hashchange", readLink); });
onUnmounted(() => window.removeEventListener("hashchange", readLink));
async function submit() {
  if (busy.value) return;
  error.value = "";
  notice.value = "";
  if (isNewPassword.value && (
    password.value !== confirm.value || new TextEncoder().encode(password.value).length > 72
  )) {
    error.value = "Пароли должны совпадать и занимать не более 72 байт.";
    return;
  }
  busy.value = true;
  try {
    switch (mode.value) {
      case "login":
        emit("signedIn", await request<Account>("/login", "POST", {
          email: email.value, password: password.value,
        }));
        break;
      case "register":
        await request("/auth/register", "POST", {
          name: name.value, email: email.value, password: password.value, role: role.value,
        });
        go("login", "Если адрес доступен, письмо с подтверждением отправлено. Исполнителю дополнительно требуется одобрение администратора.");
        break;
      case "resend":
      case "forgot":
        await request("/auth/" + mode.value, "POST", { email: email.value });
        go("login", "Если запрос применим к этому адресу, письмо будет отправлено.");
        break;
      case "verify":
        await request("/auth/verify", "POST", { token: token.value });
        go("login", "Почта подтверждена. Теперь вы можете войти, если аккаунт одобрен.");
        break;
      case "reset":
        await request("/auth/reset", "POST", { token: token.value, password: password.value });
        go("login", "Пароль изменён, прежние сессии аккаунта завершены.");
        break;
    }
  } catch (e) {
    error.value = e instanceof Error ? e.message : "Не удалось выполнить запрос";
  } finally { busy.value = false; }
}
</script>

<template>
  <main class="auth-page">
    <div class="auth-aside">
      <div class="brand"><span class="brand-mark">П</span> Платформа услуг</div>
      <div><h2>Профессиональная помощь. Когда она нужна.</h2><p>Оформляйте заявки, управляйте выездами и работой исполнителей.</p></div>
      <ul class="auth-features"><li>Подбор мастера по задаче</li><li>Отслеживание статуса заказа</li><li>Единый кабинет для всех ролей</li></ul>
    </div>
    <div class="auth-content"><section class="auth-card">
      <button class="text-button" type="button" :disabled="busy" @click="emit('back')">← На главную</button>
      <h1>{{ titles[mode] }}</h1>
      <p class="muted" v-if="mode === 'login'">Войдите, чтобы продолжить работу.</p>
      <p class="muted" v-if="mode === 'register'">Выберите роль в платформе услуг.</p>
      <p class="muted" v-if="mode === 'verify'">Ссылка подтверждает принадлежность адреса электронной почты.</p>
      <p class="notice" v-if="notice" role="status">{{ notice }}</p>
      <p class="error" v-if="error" role="alert">{{ error }}</p>
      <form @submit.prevent="submit">
        <template v-if="mode === 'register'">
          <label>Имя<input v-model.trim="name" required minlength="2" maxlength="100" autocomplete="name" /></label>
          <label>Роль<select v-model="role"><option value="client">Клиент</option><option value="executor">Исполнитель</option></select></label>
        </template>
        <label v-if="!['verify', 'reset'].includes(mode)">Email
          <input v-model.trim="email" type="email" maxlength="254" required autocomplete="email" />
        </label>
        <label v-if="hasPassword">{{ mode === 'login' ? 'Пароль' : 'Новый пароль' }}
          <input v-model="password" type="password" required :minlength="isNewPassword ? 12 : undefined"
                 :autocomplete="isNewPassword ? 'new-password' : 'current-password'" />
        </label>
        <label v-if="isNewPassword">Повторите пароль<input v-model="confirm" type="password" required autocomplete="new-password" /></label>
        <p v-if="isNewPassword" class="muted">От 12 до 72 байт; кириллица занимает больше одного байта.</p>
        <button class="primary auth-submit" :disabled="busy || (['verify','reset'].includes(mode) && !token)">{{ busy ? "Подождите…" : button }}</button>
      </form>
      <div class="auth-links" v-if="mode === 'login'">
        <button type="button" :disabled="busy" @click="go('register')">Регистрация</button>
        <button type="button" :disabled="busy" @click="go('forgot')">Забыли пароль?</button>
        <button type="button" :disabled="busy" @click="go('resend')">Повторить письмо</button>
      </div>
      <button v-else type="button" :disabled="busy" @click="go('login')">Вернуться ко входу</button>
      <div v-if="demoMode" class="auth-demo">
        <p class="muted">Локальный режим. Письма не доставляются во внешнюю почту.</p>
        <a href="http://localhost:8025" target="_blank" rel="noopener noreferrer">Открыть тестовую почту</a>
        <details v-if="mode === 'login'"><summary>Демо-аккаунты</summary>
          <p>Выберите адрес. Пароль указан в README и .env.</p>
          <div class="actions">
            <button type="button" @click="email = 'client@demo.local'">Клиент</button>
            <button type="button" @click="email = 'executor@demo.local'">Исполнитель</button>
            <button type="button" @click="email = 'admin@demo.local'">Администратор</button>
          </div>
        </details>
      </div>
    </section></div>
  </main>
</template>
