<script setup lang="ts">
import { computed, onMounted, ref } from "vue";
import { request } from "./api";
import OrganizationFinancePanel from "./OrganizationFinancePanel.vue";
import ProviderPanel from "./ProviderPanel.vue";
import {
  appendPage, emptyPage, organizationNames, organizationRoles, assignableRoles,
  type Organization, type OrganizationKind, type OrganizationRole, type TeamRole,
  type Invitation, type Member, type Team, type Page,
} from "./organizations";
const props = defineProps<{ accountRole: string; accountId: number }>();
const organizations = ref(emptyPage<Organization>());
const inbox = ref(emptyPage<Invitation>());
const members = ref(emptyPage<Member>());
const invitations = ref(emptyPage<Invitation>());
const teams = ref(emptyPage<Team>());
const roster = ref(emptyPage<Member>());
const selected = ref<Organization>();
const selectedTeam = ref<Team>();
const busy = ref(false), error = ref(""), notice = ref("");
const createName = ref(""), createKind = ref<OrganizationKind>("company");
const email = ref(""), inviteRole = ref<OrganizationRole>("master");
const teamName = ref(""), masterEmail = ref(""), teamRole = ref<TeamRole>("member");
const rename = ref("");
const activeTab = ref<"members" | "teams" | "invites" | "providers" | "finance">("members");
const roleDrafts = ref<Record<number, OrganizationRole>>({});
const managing = computed(() => selected.value?.role === "owner" || selected.value?.role === "manager");
const owner = computed(() => selected.value?.role === "owner");
const company = computed(() => selected.value?.kind === "company");
const roles = computed(() => company.value && owner.value ? assignableRoles : ["master"] as OrganizationRole[]);
const base = computed(() => "/organizations/" + selected.value?.id);
const teamBase = computed(() => base.value + "/teams/" + selectedTeam.value?.id);

async function run(action: () => Promise<void>, success = "") {
  if (busy.value) return;
  busy.value = true; error.value = ""; notice.value = "";
  try { await action(); notice.value = success; }
  catch (e) { error.value = e instanceof Error ? e.message : String(e); }
  finally { busy.value = false; }
}
async function loadList() {
  const [list, incoming] = await Promise.all([
    request<Page<Organization>>("/organizations"), request<Page<Invitation>>("/organizations/invitations"),
  ]);
  organizations.value = list; inbox.value = incoming;
}
async function loadMemberPage(after = 0) {
  const page = await request<Page<Member>>(base.value + "/members?after_id=" + after);
  members.value = after ? appendPage(members.value, page) : page;
  for (const m of page.items) if (m.role !== "leader" && m.role !== "member") roleDrafts.value[m.id] = m.role;
}
async function loadTeamPage(after = 0) {
  const page = await request<Page<Team>>(base.value + "/teams?after_id=" + after);
  teams.value = after ? appendPage(teams.value, page) : page;
  if (selectedTeam.value) {
    selectedTeam.value = teams.value.items.find(t => t.id === selectedTeam.value?.id) ?? selectedTeam.value;
  }
}
async function loadInvites(after = 0) {
  if (!managing.value) { invitations.value = emptyPage<Invitation>(); return; }
  const page = await request<Page<Invitation>>(base.value + "/invitations?after_id=" + after);
  invitations.value = after ? appendPage(invitations.value, page) : page;
}
async function loadRoster(after = 0) {
  if (!selectedTeam.value) return;
  const page = await request<Page<Member>>(teamBase.value + "/members?after_id=" + after);
  roster.value = after ? appendPage(roster.value, page) : page;
}
async function select(id: number) {
  selected.value = undefined; selectedTeam.value = undefined; activeTab.value = "members";
  members.value = emptyPage(); teams.value = emptyPage(); invitations.value = emptyPage(); roster.value = emptyPage();
  roleDrafts.value = {}; inviteRole.value = "master"; email.value = ""; teamName.value = ""; masterEmail.value = "";
  selected.value = await request<Organization>("/organizations/" + id);
  rename.value = selected.value.name;
  await Promise.all([loadMemberPage(), loadTeamPage(), loadInvites()]);
}
async function refreshDetail() {
  if (!selected.value) return;
  try {
    selected.value = await request<Organization>(base.value);
  } catch (e) { selected.value = undefined; selectedTeam.value = undefined; throw e; }
  rename.value = selected.value.name;
  await Promise.all([loadMemberPage(), loadTeamPage(), loadInvites()]);
  await loadRoster();
}
function create() {
  void run(async () => {
    const { id } = await request<{ id: number }>("/organizations", "POST", { name: createName.value, kind: createKind.value });
    createName.value = ""; await loadList(); await select(id);
  }, "Организация создана");
}
function decide(id: number, accept: boolean) {
  void run(async () => {
    await request("/organizations/invitations/" + id + "/decision", "POST", { accept });
    await loadList();
  }, accept ? "Приглашение принято" : "Приглашение отклонено");
}
function mutate(path: string, method: string, body: unknown, message: string, onSuccess?: () => void) {
  void run(async () => {
    await request(path, method, body); onSuccess?.(); await loadList(); await refreshDetail();
  }, message);
}
function invite() { mutate(base.value + "/invitations", "POST", { email: email.value, role: inviteRole.value }, "Приглашение отправлено", () => { email.value = ""; }); }
function remove(m: Member) {
  if (confirm("Исключить участника " + m.name + "?")) mutate(base.value + "/members/" + m.id, "DELETE", undefined, "Участник исключён");
}
function leave() {
  if (!confirm(owner.value ? "Архивировать организацию? Сначала исключите других участников." : "Покинуть организацию?")) return;
  void run(async () => { await request(base.value + (owner.value ? "/archive" : "/leave"), "POST"); selected.value = undefined; selectedTeam.value = undefined; await loadList(); }, "Операция выполнена");
}
function addTeam() { mutate(base.value + "/teams", "POST", { name: teamName.value }, "Бригада создана", () => { teamName.value = ""; }); }
function openTeam(t: Team) { void run(async () => { selectedTeam.value = t; roster.value = emptyPage(); masterEmail.value = ""; teamRole.value = "member"; await loadRoster(); }); }
function addMaster() { mutate(teamBase.value + "/members", "POST", { email: masterEmail.value, role: teamRole.value }, "Состав бригады обновлён", () => { masterEmail.value = ""; }); }
function archiveTeam() {
  if (confirm("Архивировать бригаду?")) mutate(teamBase.value, "DELETE", undefined, "Бригада архивирована", () => { selectedTeam.value = undefined; });
}
async function moreOrganizations() { organizations.value = appendPage(organizations.value, await request<Page<Organization>>("/organizations?after_id=" + organizations.value.next_after_id)); }
async function moreInbox() { inbox.value = appendPage(inbox.value, await request<Page<Invitation>>("/organizations/invitations?after_id=" + inbox.value.next_after_id)); }
onMounted(() => run(async () => { await loadList(); if (organizations.value.items.length) await select(organizations.value.items[0].id); }));
</script>

<template>
  <section class="org-workspace" aria-label="Организации">
    <div class="section-title"><h2>Организации</h2><button :disabled="busy" @click="run(async () => { await loadList(); await refreshDetail(); })">Обновить</button></div>
    <p v-if="error" class="error" role="alert">{{ error }}</p><p v-if="notice" class="notice" role="status">{{ notice }}</p>
    <div class="org-layout">
      <aside class="org-sidebar">
        <h3>Мои организации</h3>
        <button v-for="o in organizations.items" :key="o.id" class="org-choice" :class="{ 'org-selected': selected?.id === o.id }" :aria-pressed="selected?.id === o.id" :disabled="busy" @click="run(() => select(o.id))">
          <strong>{{ o.name }}</strong><small>{{ organizationNames[o.kind] }} · {{ o.role ? organizationRoles[o.role] : "" }}</small>
        </button>
        <p v-if="!organizations.items.length" class="muted">У вас пока нет организаций.</p>
        <button v-if="organizations.next_after_id" :disabled="busy" @click="run(moreOrganizations)">Ещё организации</button>
        <form class="subpanel org-form" @submit.prevent="create">
          <h3>Новая организация</h3>
          <label>Тип<select v-model="createKind" :disabled="busy"><option value="company">Компания</option><option v-if="props.accountRole === 'executor'" value="independent_team">Самостоятельная бригада</option></select></label>
          <label>Название организации<input v-model.trim="createName" required maxlength="120" :disabled="busy"></label>
          <button class="primary" :disabled="busy">Создать организацию</button>
        </form>
        <h3>Входящие приглашения</h3>
        <article v-for="i in inbox.items" :key="i.id" class="org-invite">
          <div><strong>{{ i.name }}</strong><p>{{ organizationRoles[i.role] }}</p></div>
          <div class="actions"><button :disabled="busy" class="primary" @click="decide(i.id, true)">Принять</button><button :disabled="busy" @click="decide(i.id, false)">Отклонить</button></div>
        </article>
        <p v-if="!inbox.items.length" class="muted">Нет входящих приглашений.</p>
        <button v-if="inbox.next_after_id" :disabled="busy" @click="run(moreInbox)">Ещё приглашения</button>
      </aside>

      <div v-if="selected" class="org-content">
        <div class="org-summary">
          <p class="muted">{{ organizationNames[selected.kind] }} · {{ selected.role ? organizationRoles[selected.role] : "" }}</p>
          <h2>{{ selected.name }}</h2>
          <div class="org-counters"><div><strong>{{ selected.member_count }}</strong><span>Участники</span></div><div><strong>{{ selected.team_count }}</strong><span>Бригады</span></div></div>
          <p class="muted">Включите приём заказов для компании или отдельных бригад в разделе «Приём заказов».</p>
          <form v-if="owner" class="org-inline" @submit.prevent="mutate(base, 'PATCH', { name: rename }, 'Название сохранено')">
            <label>Изменить название<input v-model.trim="rename" maxlength="120" required :disabled="busy"></label><button :disabled="busy">Сохранить</button>
          </form>
        </div>
        <nav class="org-tabs" aria-label="Разделы организации">
          <button :disabled="busy" :aria-pressed="activeTab === 'members'" @click="activeTab = 'members'">Сотрудники</button>
          <button :disabled="busy" :aria-pressed="activeTab === 'teams'" @click="activeTab = 'teams'">Бригады</button>
          <button :disabled="busy" :aria-pressed="activeTab === 'providers'" @click="activeTab = 'providers'">Приём заказов</button>
          <button v-if="owner || selected.role === 'accountant'" :disabled="busy" :aria-pressed="activeTab === 'finance'" @click="activeTab = 'finance'">Финансы</button>
          <button v-if="managing" :disabled="busy" :aria-pressed="activeTab === 'invites'" @click="activeTab = 'invites'">Приглашения</button>
        </nav>
        <div v-if="activeTab === 'members'">
          <h3>Сотрудники</h3>
          <article v-for="m in members.items" :key="m.id" class="org-record">
            <div><strong>{{ m.name }}</strong><p>{{ organizationRoles[m.role] }}<template v-if="m.email"> · {{ m.email }}</template></p></div>
            <div v-if="owner && m.role !== 'owner'" class="actions">
              <select v-if="company" v-model="roleDrafts[m.id]" :aria-label="'Роль ' + m.name" :disabled="busy">
                <option v-for="r in assignableRoles.filter(r => r !== 'master' || m.account_role === 'executor')" :key="r" :value="r">{{ organizationRoles[r] }}</option>
              </select>
              <button v-if="company && m.role !== roleDrafts[m.id]" :disabled="busy" @click="mutate(base + '/members/' + m.id, 'PATCH', { role: roleDrafts[m.id] }, 'Роль изменена')">Сохранить роль</button>
              <button :disabled="busy" @click="remove(m)">Исключить</button>
            </div>
          </article>
          <button v-if="members.next_after_id" :disabled="busy" @click="run(() => loadMemberPage(members.next_after_id))">Ещё сотрудники</button>
          <form v-if="managing" class="subpanel org-form" @submit.prevent="invite">
            <h3>Пригласить сотрудника</h3>
            <label>Email сотрудника<input v-model.trim="email" type="email" maxlength="254" required :disabled="busy"></label>
            <label>Роль сотрудника<select v-model="inviteRole" :disabled="busy"><option v-for="r in roles" :key="r" :value="r">{{ organizationRoles[r] }}</option></select></label>
            <button class="primary" :disabled="busy">Отправить приглашение</button>
          </form>
        </div>
        <div v-else-if="activeTab === 'teams'">
          <h3>Бригады</h3>
          <p v-if="!teams.items.length" class="muted">В организации пока нет бригад.</p>
          <article v-for="t in teams.items" :key="t.id" class="org-record"><div><strong>{{ t.name }}</strong><p>Участников: {{ t.member_count }}</p></div><button :disabled="busy" @click="openTeam(t)">Открыть состав</button></article>
          <button v-if="teams.next_after_id" :disabled="busy" @click="run(() => loadTeamPage(teams.next_after_id))">Ещё бригады</button>
          <form v-if="managing && company" class="subpanel org-inline" @submit.prevent="addTeam"><label>Название бригады<input v-model.trim="teamName" maxlength="120" required :disabled="busy"></label><button class="primary" :disabled="busy">Создать бригаду</button></form>
          <div v-if="selectedTeam" class="subpanel org-form">
            <div class="section-title"><h3>{{ selectedTeam.name }}</h3><button :disabled="busy" @click="selectedTeam = undefined">Закрыть состав</button></div>
            <p v-if="!roster.items.length" class="muted">В бригаде пока нет мастеров.</p>
            <article v-for="m in roster.items" :key="m.id"><div><strong>{{ m.name }}</strong><p>{{ organizationRoles[m.role] }}</p></div><button v-if="managing && company" :disabled="busy" @click="mutate(teamBase + '/members/' + m.id, 'DELETE', undefined, 'Мастер исключён из бригады')">Убрать из бригады</button></article>
            <button v-if="roster.next_after_id" :disabled="busy" @click="run(() => loadRoster(roster.next_after_id))">Ещё мастера</button>
            <form v-if="managing && company" class="org-form" @submit.prevent="addMaster">
              <label>Email мастера организации<input v-model.trim="masterEmail" type="email" maxlength="254" required :disabled="busy"></label>
              <label>Роль в бригаде<select v-model="teamRole" :disabled="busy"><option value="member">Участник</option><option value="leader">Бригадир</option></select></label>
              <button class="primary" :disabled="busy">Добавить в бригаду</button>
            </form>
            <button v-if="managing && company" :disabled="busy" @click="archiveTeam">Архивировать бригаду</button>
          </div>
        </div>
        <OrganizationFinancePanel v-else-if="activeTab === 'finance' && (owner || selected.role === 'accountant')" :key="selected.id + '-' + selected.role" :organization-id="selected.id" :account-id="accountId" :owner="owner" />
        <ProviderPanel v-else-if="activeTab === 'providers'" :key="selected.id" :organization-id="selected.id" :managing="managing" :can-read-jobs="managing || selected.role === 'dispatcher'" />
        <div v-else-if="activeTab === 'invites' && managing">
          <h3>Отправленные приглашения</h3><p v-if="!invitations.items.length" class="muted">Нет ожидающих приглашений.</p>
          <article v-for="i in invitations.items" :key="i.id" class="org-record"><div><strong>{{ i.name }}</strong><p>{{ i.email }} · {{ organizationRoles[i.role] }}</p></div><button v-if="owner || i.role === 'master'" :disabled="busy" @click="mutate(base + '/invitations/' + i.id, 'DELETE', undefined, 'Приглашение отозвано')">Отозвать</button></article>
          <button v-if="invitations.next_after_id" :disabled="busy" @click="run(() => loadInvites(invitations.next_after_id))">Ещё приглашения</button>
        </div>
        <div class="org-footer"><button :disabled="busy" @click="leave">{{ owner ? "Архивировать организацию" : "Покинуть организацию" }}</button></div>
      </div>
      <div v-else class="org-content org-empty"><h3>Выберите организацию</h3><p class="muted">Создайте компанию или примите приглашение, чтобы управлять составом и бригадами.</p></div>
    </div>
  </section>
</template>

<style scoped>
.org-layout { display:grid; grid-template-columns:minmax(230px, .75fr) minmax(0, 1.8fr); gap:20px; align-items:start; }
.org-sidebar,.org-content { min-width:0; display:flex; flex-direction:column; gap:12px; }
.org-choice { display:flex; flex-direction:column; align-items:flex-start; text-align:left; gap:6px; white-space:normal; overflow-wrap:anywhere; }
.org-choice small { font-size:.78rem; opacity:.72; }
.org-selected { outline:2px solid #42a784; outline-offset:-2px; }
.org-summary { display:grid; gap:10px; }
.org-summary h2 { overflow-wrap:anywhere; margin:0; }
.org-counters { display:grid; grid-template-columns:repeat(2,minmax(0,1fr)); gap:8px; }
.org-counters div { display:grid; gap:4px; padding:12px; border:1px solid #718a8150; border-radius:12px; }
.org-counters strong { font-size:1.2rem; overflow-wrap:anywhere; }
.org-counters span { font-size:.75rem; opacity:.8; }
.org-form { display:grid; gap:12px; }
.org-inline { display:flex; flex-wrap:wrap; gap:10px; align-items:end; }
.org-inline label { flex:1 1 190px; }
.org-tabs { display:flex; gap:8px; flex-wrap:wrap; padding:10px 0; border-bottom:1px solid #718a8150; }
.org-tabs button[aria-pressed="true"] { outline:2px solid #42a784; outline-offset:-2px; }
.org-record,.org-invite { flex-wrap:wrap; overflow-wrap:anywhere; gap:10px; }
.org-record .actions,.org-invite .actions { display:flex; flex-wrap:wrap; }
.org-footer { border-top:1px solid #718a8150; margin-top:12px; padding-top:16px; }
.org-empty { min-height:180px; justify-content:center; padding:15px; }
@media(max-width:850px) { .org-layout { grid-template-columns:1fr; } }
@media(max-width:450px) { .org-counters { grid-template-columns:1fr; } .org-sidebar button,.org-content button { white-space:normal; } }
</style>
