<script setup lang="ts">
import { onMounted, ref } from "vue";
import { request } from "./api";
import { skills, type Skill } from "./planning";
type Team = { id: number; owner_id: number; name: string };
type Member = { id: number; name: string; skill: Skill };
type Invite = { id: number; team_id: number; name: string };
type TeamState = { team: Team | null; members: Member[]; invites: Invite[] };
const props = defineProps<{ accountId: number }>();
const state = ref<TeamState>({ team: null, members: [], invites: [] });
const name = ref(""), email = ref(""), busy = ref(false), error = ref(""), notice = ref("");
async function load() { state.value = await request<TeamState>("/team"); }
async function run(fn: () => Promise<void>) {
  if (busy.value) return;
  busy.value = true; error.value = ""; notice.value = "";
  try { await fn(); } catch(e) { error.value = e instanceof Error ? e.message : String(e); }
  finally { busy.value = false; }
}
function create() {
  void run(async () => { await request("/team", "POST", { name: name.value }); name.value = ""; await load(); notice.value = "Бригада создана"; });
}
function invite() {
  void run(async () => { await request("/team/invite", "POST", { email: email.value }); email.value = ""; await load(); notice.value = "Приглашение отправлено"; });
}
function decide(id: number, accept: boolean) {
  void run(async () => { await request("/team/invites/"+id+"/decision", "POST", { accept }); await load(); });
}
function leave() {
  if (!confirm("Выйти из бригады? Бригада без участников будет удалена.")) return;
  void run(async () => { await request("/team/leave","POST"); await load(); });
}
onMounted(() => run(load));
</script>
<template>
  <section>
    <div class="section-title"><h2>Бригада</h2><button @click="run(load)" :disabled="busy">Обновить</button></div>
    <p class="muted">Участники могут объединяться в бригады. Индивидуальные и совместные работы назначаются с учётом единого расписания.</p>
    <p v-if="error" class="error" role="alert">{{ error }}</p><p v-if="notice" class="notice">{{ notice }}</p>
    <template v-if="state.team">
      <h3>{{ state.team.name }}</h3>
      <article v-for="m in state.members" :key="m.id"><div><strong>{{ m.name }}</strong><p>{{ skills[m.skill] }}{{ m.id === state.team.owner_id ? " · Руководитель" : "" }}</p></div></article>
      <form v-if="state.team.owner_id === accountId" class="subpanel" @submit.prevent="invite">
        <label>Email исполнителя<input v-model.trim="email" type="email" required maxlength="254" /></label>
        <button class="primary" :disabled="busy">Пригласить</button>
      </form>
      <button :disabled="busy" @click="leave">{{ state.team.owner_id === accountId ? "Расформировать бригаду" : "Покинуть бригаду" }}</button>
    </template>
    <template v-else>
      <form class="subpanel" @submit.prevent="create">
        <label>Название бригады<input v-model.trim="name" required maxlength="120" /></label>
        <button class="primary" :disabled="busy">Создать бригаду</button>
      </form>
      <h3>Приглашения</h3>
      <article v-for="i in state.invites" :key="i.id">
        <strong>{{ i.name }}</strong><div class="actions"><button :disabled="busy" class="primary" @click="decide(i.id,true)">Принять</button><button :disabled="busy" @click="decide(i.id,false)">Отклонить</button></div>
      </article>
      <p v-if="!state.invites.length" class="muted">Нет входящих приглашений.</p>
    </template>
  </section>
</template>
