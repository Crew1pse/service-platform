<script setup lang="ts">
import { onMounted, ref } from "vue";
import { request } from "./api";
import { appendPage, emptyPage, type Page } from "./organizations";
import { providerLabels, type OrganizationProvider, type OrganizationJob } from "./providers";
import { orderLabels } from "./orders";
import { crewStatus, crewSkillsLabel, type CrewStatus } from "./crew";
import { displayDate, type Skill } from "./planning";
const props = defineProps<{ organizationId: number; managing: boolean; canReadJobs: boolean }>();
const providers = ref(emptyPage<OrganizationProvider>());
const jobs = ref(emptyPage<OrganizationJob>());
type GroupJob = { id: number; request_id: number; provider_name: string; status: CrewStatus; planned_start: string; crew_size: number; members: string[]; required_skills: Skill[]; late_at: string | null };
const groupJobs = ref(emptyPage<GroupJob>());
type Workload = {calculated_at:string; eligible_workers:number; ready_workers:number; booked_workers:number; engaged_workers:number; single_jobs:number; crew_jobs:number; reserved_person_minutes:number };
const workload = ref<Workload|null>(null);
async function loadWorkload() {
  if(props.canReadJobs) workload.value = await request<Workload>(base+"/workload");
}
async function loadGroupJobs(after=0) {
  if (!props.canReadJobs) return;
  const page = await request<Page<GroupJob>>(base + "/crew-jobs?after_id=" + after);
  groupJobs.value = after ? appendPage(groupJobs.value,page) : page;
}
const busy = ref(false), error = ref(""), notice = ref("");
const base = "/organizations/" + props.organizationId;
async function loadProviders(after = 0) {
  const page = await request<Page<OrganizationProvider>>(base + "/providers?after_id=" + after);
  providers.value = after ? appendPage(providers.value, page) : page;
}
async function loadJobs(after = 0) {
  if (!props.canReadJobs) return;
  const page = await request<Page<OrganizationJob>>(base + "/jobs?after_id=" + after);
  jobs.value = after ? appendPage(jobs.value, page) : page;
}
async function run(action: () => Promise<void>, success = "") {
  if (busy.value) return;
  busy.value = true; error.value = ""; notice.value = "";
  try { await action(); notice.value = success; }
  catch (e) { error.value = e instanceof Error ? e.message : String(e); }
  finally { busy.value = false; }
}
async function refresh() { await Promise.all([loadProviders(), loadJobs(), loadGroupJobs(), loadWorkload()]); }
function change(p: OrganizationProvider, endpoint: "status" | "consent", enabled: boolean) {
  void run(async () => {
    await request(base + "/providers/" + p.id + "/" + endpoint, "PUT", { enabled });
    await refresh();
  }, endpoint === "status" ? "Статус приёма заказов обновлён" : "Согласие на работу обновлено");
}
onMounted(() => run(refresh));
</script>
<template>
  <div class="provider-panel">
    <div class="section-title"><h3>Приём заказов</h3><button :disabled="busy" @click="run(refresh)">Обновить поставщиков</button></div>
    <p v-if="error" class="error" role="alert">{{ error }}</p>
    <p v-if="notice" class="notice" role="status">{{ notice }}</p>
    <p class="muted">Для обычных заказов подбирается один мастер, для сложных — согласованный состав. Загрузка считается по физическим мастерам, а не по числу их профилей.</p>
    <p v-if="!busy && !providers.items.length" class="muted">Нет доступных профилей поставщиков.</p>
    <article v-for="p in providers.items" :key="p.id" class="provider-card">
      <div>
        <strong>{{ p.name }}</strong>
        <p>{{ providerLabels[p.kind] }} · {{ p.status === "active" ? "Приём включён" : "Приём выключен" }}</p>
        <p class="muted">Мастеров с согласием: {{ p.eligible_workers }}<template v-if="p.can_consent"> · {{ p.consented ? "Вы подключены" : "Вы не подключены" }}</template></p>
      </div>
      <div class="actions">
        <button v-if="p.can_consent" :disabled="busy" @click="change(p, 'consent', !p.consented)">{{ p.consented ? "Отозвать согласие" : "Согласен получать заказы" }}</button>
        <button v-if="managing" :disabled="busy || (p.status !== 'active' && !p.eligible_workers)" :class="{ primary: p.status !== 'active' }" @click="change(p, 'status', p.status !== 'active')">{{ p.status === "active" ? "Приостановить приём" : "Включить приём" }}</button>
      </div>
    </article>
    <button v-if="providers.next_after_id" :disabled="busy" @click="run(() => loadProviders(providers.next_after_id))">Ещё поставщики</button>
    <template v-if="canReadJobs">
      <div v-if="workload" class="subpanel">
        <h3>Загрузка организации</h3>
        <div class="metrics workload-metrics">
          <div><strong>{{ workload.eligible_workers }}</strong><p>Подключено мастеров</p></div>
          <div><strong>{{ workload.ready_workers }}</strong><p>На линии и в смене</p></div>
          <div><strong>{{ workload.booked_workers }}</strong><p>Имеют назначения</p></div>
          <div><strong>{{ workload.engaged_workers }}</strong><p>Уже выехали или работают</p></div>
          <div><strong>{{ workload.single_jobs }} / {{ workload.crew_jobs }}</strong><p>Одиночные / сложные заказы</p></div>
          <div><strong>{{ (workload.reserved_person_minutes/60).toLocaleString("ru-RU",{maximumFractionDigits:1}) }}</strong><p>Человеко-часов на 24 ч</p></div>
        </div>
        <p class="muted">Занятость мастеров учитывает все их активные назначения. Человеко-часы — только плановые работы этой организации. Обновлено {{ displayDate(workload.calculated_at) }}.</p>
      </div>
      <h3>Заказы организации</h3>
      <p v-if="!busy && !jobs.items.length" class="muted">Пока нет назначенных заказов.</p>
      <article v-for="job in jobs.items" :key="job.id" class="provider-card">
        <div><strong>#{{ job.id }} · {{ job.title }}</strong><p>{{ job.provider_name }} · {{ job.executor }}</p><p class="muted">{{ displayDate(job.planned_start) }}</p></div>
        <span>{{ orderLabels[job.status] || job.status }}</span>
      </article>
      <button v-if="jobs.next_after_id" :disabled="busy" @click="run(() => loadJobs(jobs.next_after_id))">Ещё заказы</button>
    <h3>Совместные работы организации</h3>
      <p v-if="!busy && !groupJobs.items.length" class="muted">Нет назначенных составов.</p>
      <article v-for="job in groupJobs.items" :key="'group-'+job.id" class="provider-card">
        <div><strong>Сложный заказ №{{ job.request_id }}</strong><p>{{ job.provider_name }} · {{ job.members.join(", ") }}</p><p class="muted">{{ displayDate(job.planned_start) }} · {{ job.crew_size }} чел. · {{ crewSkillsLabel(job.required_skills) }}</p><p v-if="job.status === 'confirmed' && job.late_at" class="muted">Начало задерживается</p></div>
        <span>{{ crewStatus[job.status] || job.status }}</span>
      </article>
      <button v-if="groupJobs.next_after_id" :disabled="busy" @click="run(() => loadGroupJobs(groupJobs.next_after_id))">Ещё совместные работы</button>
    </template>
  </div>
</template>
<style scoped>
.workload-metrics {grid-template-columns:repeat(auto-fit,minmax(min(100%,140px),1fr));}
.provider-panel { display:flex; flex-direction:column; gap:12px; }
.provider-card { flex-wrap:wrap; gap:12px; overflow-wrap:anywhere; }
.provider-card .actions { display:flex; flex-wrap:wrap; }
</style>
