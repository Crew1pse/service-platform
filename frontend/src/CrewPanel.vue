<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from "vue";
import { request } from "./api";
import type { Account } from "./accounts";
import { skills, localDate, displayDate, type Skill } from "./planning";
import { crewMemberStatus, crewStatus, crewMatchLabel, crewSkillsLabel, type CrewPage, type CrewRequest, type CrewQuote } from "./crew";
import { money, type Service } from "./commerce";
import { subscribeLive } from "./liveEvents";
import { useCrewCreation, type CrewCreation } from "./crewDraft";

const props = defineProps<{ account: Account }>();
const entries = ref<CrewRequest[]>([]), cursor = ref(0), after = ref(0);
const loading = ref(false), busy = ref(false), error = ref(""), notice = ref("");
const formOpen = ref(false);
const creation = useCrewCreation(props.account.id);
const pending = creation.pending;
const positions = ref<Skill[]>(["general","general","general","general"]);
const automatic = ref(false), provider = ref<"company" | "team">("company");
const size = ref(2), duration = ref(60), description = ref(""), address = ref("");
const latitude = ref<number | "">(""), longitude = ref<number | "">("");
const start = ref(localDate(new Date(Date.now() + 30 * 60_000)));
const end = ref(localDate(new Date(Date.now() + 150 * 60_000)));
const isClient = computed(() => props.account.role === "client");
const isAdmin = computed(() => props.account.role === "admin");
const catalog = ref<Service[]>([]);
const serviceIDs = ref<number[]>([0,0,0,0]);
const quote = ref<CrewQuote | null>(null), pricing = ref(false);
const quotedInput = ref("");
const chosenPositions = computed(() => positions.value.slice(0,Number(size.value)));
function servicesFor(skill: Skill) { return catalog.value.filter(s => s.active && s.skill === skill); }
watch([catalog, chosenPositions], () => {
  chosenPositions.value.forEach((skill,i) => {
    const choices = servicesFor(skill);
    if (!choices.some(s => s.id === serviceIDs.value[i])) serviceIDs.value[i] = choices[0]?.id ?? 0;
  });
}, { immediate:true });
const quoteInput = computed(() => ({
  required_skills: chosenPositions.value,
  service_ids: serviceIDs.value.slice(0,Number(size.value)),
  duration_minutes: Number(duration.value), provider_kind: provider.value,
}));
const priceKey = computed(() => JSON.stringify(quoteInput.value));
watch(priceKey, () => { quote.value = null; quotedInput.value = ""; });
const canPrice = computed(() => quoteInput.value.service_ids.every(id => id > 0) &&
  Number.isInteger(duration.value) && duration.value >= 15 && duration.value <= 480);
async function loadCatalog() {
  try { catalog.value = await request<Service[]>("/catalog"); }
  catch(e) { if(alive) error.value = e instanceof Error ? e.message : String(e); }
}
async function calculate() {
  if (pricing.value || busy.value || !canPrice.value) return;
  pricing.value = true; quote.value = null; error.value = "";
  const key = priceKey.value;
  try {
    const result = await request<CrewQuote>("/crew-requests/quote", "POST", quoteInput.value);
    if (alive && key === priceKey.value) { quote.value = result; quotedInput.value = key; }
  } catch(e) {
    if (alive) error.value = e instanceof Error ? e.message : String(e);
  } finally { pricing.value = false; }
}
const live = computed(() => entries.value.filter(r => !["completed","cancelled"].includes(r.status)).length);
let alive = true;
let timer: number | undefined, unsubscribe: (()=>void) | undefined;
let pendingRefresh: Promise<void> | null = null;

function refresh(next = after.value, quiet = false): Promise<void> {
  if (!alive) return Promise.resolve();
  if (pendingRefresh) return pendingRefresh;
  pendingRefresh = fetchPage(next, quiet).finally(() => { pendingRefresh = null; });
  return pendingRefresh;
}

async function fetchPage(next: number, quiet: boolean) {
  loading.value = true;
  if (!quiet) error.value = "";
  try {
    const page = await request<CrewPage>("/crew-requests?after_id=" + next);
    if (!alive) return;
    entries.value = page.items; cursor.value = page.next_after_id; after.value = next;
  } catch (e) {
    if (alive && !quiet) error.value = e instanceof Error ? e.message : String(e);
  } finally { loading.value = false; }
}

async function mutate(fn: () => Promise<unknown>, success: string) {
  if (busy.value) return;
  busy.value = true; error.value = ""; notice.value = "";
  try {
    if (pendingRefresh) await pendingRefresh;
    if (!alive) return;
    await fn();
    if (!alive) return;
    notice.value = success;
    await refresh(0);
  } catch (e) {
    if (alive) { error.value = e instanceof Error ? e.message : String(e); await refresh(after.value,true); }
  } finally { busy.value = false; }
}

function restoreInput(draft: CrewCreation) {
  provider.value = draft.provider_kind;
  size.value = draft.crew_size; duration.value = draft.duration_minutes;
  positions.value = [...draft.required_skills, ...Array<Skill>(4-draft.crew_size).fill("general")];
  serviceIDs.value = [...draft.service_ids, ...Array<number>(4-draft.crew_size).fill(0)];
  automatic.value = draft.auto_match;
  description.value = draft.description; address.value = draft.address;
  latitude.value = draft.latitude; longitude.value = draft.longitude;
  start.value = localDate(new Date(draft.window_start)); end.value = localDate(new Date(draft.window_end));
}
function create() {
  if (busy.value || pricing.value) return;
  let input: CrewCreation | undefined;
  if (!pending.value) {
    if (!quote.value || quotedInput.value !== priceKey.value) { error.value = "Сначала рассчитайте стоимость."; return; }
    if (latitude.value === "" || longitude.value === "") { error.value = "Укажите координаты объекта."; return; }
    const first = new Date(start.value), last = new Date(end.value);
    const now = new Date();
    const maxStart = new Date(now); maxStart.setDate(maxStart.getDate()+30);
    if (!Number.isFinite(first.getTime()) || !Number.isFinite(last.getTime()) ||
        first.getTime() < now.getTime()-60_000 || first > maxStart ||
        last.getTime()-first.getTime() < Number(duration.value)*60_000 ||
        last.getTime()-first.getTime() > 24*3600_000) {
      error.value = "Выберите будущее окно до 24 часов, на ближайшие 30 дней."; return;
    }
    if (!description.value.trim() || !address.value.trim()) { error.value = "Укажите описание и адрес."; return; }
    input = {
      skill: positions.value[0], ...quoteInput.value, quote_revision: quote.value.revision, quote_price_minor: quote.value.price_minor,
      auto_match: automatic.value, crew_size: Number(size.value),
      description: description.value.trim(), address: address.value.trim(),
      latitude: Number(latitude.value), longitude: Number(longitude.value),
      window_start: first.toISOString(), window_end: last.toISOString(),
    };
  }
  const original = pending.value ?? input;
  if (!original) return;
  void mutate(async () => {
    try { await creation.submit(input); }
    catch (e) {
      if (!pending.value) { restoreInput(original); formOpen.value = true; }
      quote.value = null; quotedInput.value = "";
      throw e;
    }
    quote.value = null; quotedInput.value = "";
    description.value = ""; address.value = ""; latitude.value = ""; longitude.value = ""; formOpen.value = false;
  }, "Заявка сохранена. Проверьте её текущий статус в списке.");
}
function myMember(r: CrewRequest) { return r.members.find(m => m.worker_id === props.account.id); }
function canArrive(r: CrewRequest) {
  return r.planned_start && Date.now() >= new Date(r.planned_start).getTime() - 15 * 60_000;
}
function action(r: CrewRequest, value: string) {
  let reason = "";
  if (value === "abort") {
    const input=window.prompt("Укажите причину прекращения работ (3–500 символов). Состав будет освобождён.");
    if (input === null) return;
    reason=input.trim();
    if (reason.length<3 || reason.length>500) { error.value="Укажите причину от 3 до 500 символов."; return; }
  }
  if (["cancel","release","decline"].includes(value) && !window.confirm(
    value === "cancel" ? "Отменить заявку?" : "Весь состав будет освобождён. Продолжить?"
  )) return;
  const path = "/crew-requests/" + r.id;
  void mutate(() => value === "assign"
    ? request(path + "/assign","POST")
    : request(path + "/action","POST",{ action: value, attempt_id: r.attempt_id ?? 0, expected_status: r.status, reason }),
    value === "assign" ? "Предложения отправлены всем участникам." : "Статус обновлён.");
}
function toggleAutomatic(r: CrewRequest) {
  void mutate(() => request("/crew-requests/"+r.id+"/automatic","PUT",{enabled:!r.auto_match}),
    r.auto_match ? "Автоматический подбор остановлен." : "Автоматический подбор включён.");
}
function plannedEnd(r: CrewRequest) {
  return r.planned_start ? new Date(new Date(r.planned_start).getTime() + r.duration_minutes*60_000).toISOString() : null;
}
onMounted(() => {
  void refresh(0);
  if (isClient.value) void loadCatalog();
  unsubscribe = subscribeLive(() => { if (!busy.value && after.value === 0) void refresh(0,true); });
  if (typeof window !== "undefined") timer = window.setInterval(() => { if (!busy.value && after.value === 0) void refresh(0,true); }, 15000);
});
onUnmounted(() => { alive = false; unsubscribe?.(); if (timer !== undefined) window.clearInterval(timer); });
</script>

<template>
  <div class="crew-workspace">
    <section>
      <div class="section-title">
        <div><h2>Работа бригад</h2><p class="muted">Общий состав и время работы для одного объекта.</p></div>
        <div class="actions">
          <button :disabled="loading || busy" @click="refresh(0)">Обновить</button>
          <button v-if="isClient && !pending" class="primary" :disabled="busy" @click="formOpen = !formOpen">{{ formOpen ? "Закрыть форму" : "Создать заявку" }}</button>
        </div>
      </div>
      <p class="crew-explanation">Стоимость фиксируется при отправке заявки. Расчёты и начисления демонстрационные, без онлайн-оплаты. Мастера могут принимать последующие заказы, если хватает времени на работу и дорогу. Начать следующую работу можно после завершения предыдущей.</p>
      <p v-if="isAdmin" class="muted">Подбор учитывает специальность каждой позиции, согласие мастеров, смены, координаты, рейтинг, текущую загрузку и общее свободное время.</p>
      <p v-if="error" class="error" role="alert">{{ error }}</p>
      <p v-if="notice" class="notice" role="status">{{ notice }}</p>
      <div v-if="isClient && pending" class="subpanel" role="status">
        <h3>Подтверждение отправки</h3>
        <p>Ответ на отправку не получен. Повторите исходную заявку — дубликат не создастся.</p>
        <p>{{ pending.address }} · {{ pending.crew_size }} мастера · {{ money(pending.quote_price_minor) }}</p>
        <button class="primary" :disabled="busy" @click="create">Повторить отправку</button>
      </div>
      <form v-if="isClient && formOpen && !pending" class="crew-form" @submit.prevent="create">
        <fieldset class="crew-form-fields" :disabled="busy || pricing">
        <h3>Новая заявка</h3>
        <div class="form-grid">
          
          <label>Поставщик<select v-model="provider"><option value="company">Компания</option><option value="team">Бригада</option></select></label>
          <label>Количество мастеров<select v-model.number="size"><option v-for="n in [2,3,4]" :key="n" :value="n">{{ n }}</option></select></label>
          <label>Длительность, мин<input v-model.number="duration" type="number" min="15" max="480" required /></label>
        </div>
        <fieldset class="crew-positions">
          <legend>Состав бригады</legend>
          <div class="form-grid">
            <div v-for="(_,i) in chosenPositions" :key="i"><label>{{ i === 0 ? "Специальность старшего мастера" : "Специальность мастера " + (i+1) }}
              <select v-model="positions[i]"><option v-for="(label,key) in skills" :key="key" :value="key">{{ label }}</option></select>
            </label><label>Услуга позиции {{ i+1 }}
              <select v-model.number="serviceIDs[i]" required :disabled="!servicesFor(positions[i]).length"><option v-if="!servicesFor(positions[i]).length" :value="0">Нет услуг</option><option v-for="s in servicesFor(positions[i])" :key="s.id" :value="s.id">{{ s.name }}</option></select>
            </label></div>
          </div>
          <p class="muted">Укажите специальность каждого участника. Для одинаковых работ выберите одинаковые позиции.</p>
        </fieldset>
        <label class="crew-auto-option"><input v-model="automatic" type="checkbox" /> Автоматически подбирать состав</label>
        <p v-if="automatic" class="muted">Система будет искать подходящий состав и повторять подбор, пока действует интервал заявки.</p>
        <label>Описание работ<textarea v-model="description" rows="3" maxlength="1500" placeholder="Что нужно выполнить совместно?" required /></label>
        <label>Адрес<input v-model="address" maxlength="500" required placeholder="Город, улица, дом" /></label>
        <div class="form-grid">
          <label>Широта<input v-model.number="latitude" type="number" min="-90" max="90" step="any" required /></label>
          <label>Долгота<input v-model.number="longitude" type="number" min="-180" max="180" step="any" required /></label>
          <label>Можно начать с<input v-model="start" type="datetime-local" required /></label>
          <label>Необходимо закончить до<input v-model="end" type="datetime-local" required /></label>
        </div>
        <p class="muted">Координаты вводятся вручную; дорожное время рассчитывается приблизительно.</p>
        <div class="crew-pricing">
          <div class="actions"><button type="button" :disabled="busy || pricing || !canPrice" @click="calculate">{{ pricing ? "Расчёт…" : "Рассчитать стоимость" }}</button><button type="button" :disabled="busy || pricing" @click="loadCatalog">Обновить тарифы</button></div>
          <div v-if="quote" class="crew-search-info" aria-live="polite">
            <h3>Стоимость заказа: {{ money(quote.price_minor) }}</h3>
            <p v-for="line in quote.lines" :key="line.position">{{ line.position }}. {{ line.service_name }} — {{ money(line.gross_minor) }}</p>
            <p class="muted">Мастерам {{ money(quote.net_minor) }} · организации {{ money(quote.organization_minor) }} · платформе {{ money(quote.commission_minor) }}</p>
            <p class="muted">При отправке заявки вы подтверждаете эту стоимость.</p>
          </div>
        </div>
        <button class="primary" type="submit" :disabled="busy || loading || pricing || !quote">Отправить заявку</button>
        </fieldset>
      </form>
    </section>
    <section>
      <div class="section-title"><h2>{{ isAdmin ? "Заявки для диспетчера" : isClient ? "Мои заявки" : "Мои назначения" }}</h2><span class="muted">Активных на странице: {{ live }}</span></div>
      <p v-if="loading && !entries.length" class="muted">Загрузка…</p>
      <p v-else-if="!entries.length" class="muted">{{ isAdmin ? "Заявок пока нет." : isClient ? "Создайте первую заявку на совместные работы." : "Новых назначений в бригаду пока нет." }}</p>
      <div v-for="r in entries" :key="r.id" class="crew-entry">
        <div class="crew-heading">
          <div><h3>{{ crewSkillsLabel(r.required_skills) }}</h3><p class="muted">Заявка №{{ r.id }} · {{ r.provider_kind === 'company' ? 'Компания' : 'Бригада' }}</p></div>
          <span class="status-pill" :data-tone="r.status === 'completed' ? 'success' : r.status === 'cancelled' ? 'danger' : 'warning'">{{ r.match_state === "window_closed" ? crewMatchLabel.window_closed : crewStatus[r.status] }}</span>
        </div>
        <p class="crew-description">{{ r.description }}</p>
        <div v-if="r.status === 'requested'" class="crew-search-info">
          <strong>{{ r.auto_match ? "Автоматический подбор" : "Ручной подбор" }}</strong>
          <p v-if="r.auto_match">{{ crewMatchLabel[r.match_state] }}<template v-if="r.match_attempts"> · Попыток: {{ r.match_attempts }}</template></p>
          <p v-if="r.auto_match && ['no_match','unavailable','stale'].includes(r.match_state)" class="muted">Следующая попытка: {{ displayDate(r.next_match_at) }}</p>
        </div>
        <p v-if="r.status === 'confirmed' && r.late_at" class="notice">Плановое время начала прошло. Уточните время с диспетчером.</p>
        <p v-if="r.resolution_note" class="notice">Причина прекращения: {{ r.resolution_note }}</p>
        <dl class="crew-details">
          <div><dt>Адрес</dt><dd>{{ r.address }}</dd></div>
          <div><dt>Допустимый интервал</dt><dd>{{ displayDate(r.window_start) }} — {{ displayDate(r.window_end) }}</dd></div>
          <div><dt>Стоимость заказа</dt><dd>{{ money(r.price_minor) }}</dd></div>
          <div v-if="r.my_net_minor != null"><dt>{{ r.status === "completed" ? "Вам начислено" : "Ваше вознаграждение при завершении" }}</dt><dd>{{ money(r.my_net_minor) }}</dd></div>
          <div><dt>Состав и длительность</dt><dd>{{ r.crew_size }} мастера · {{ r.duration_minutes }} мин</dd></div>
          <div v-if="r.provider_name"><dt>Поставщик {{ r.attempt_status === 'released' ? '(прошлый подбор)' : '' }}</dt><dd>{{ r.provider_name }}</dd></div>
          <div v-if="r.planned_start && r.attempt_status !== 'released'"><dt>Общее время</dt><dd>{{ displayDate(r.planned_start) }} — {{ displayDate(plannedEnd(r)) }}</dd></div>
          <div v-if="r.status === 'offered'"><dt>{{ isClient || isAdmin ? "Ожидается ответ до" : "Ответить до" }}</dt><dd>{{ displayDate(r.expires_at) }}</dd></div>
        </dl>
        <div v-if="r.members.length" class="crew-members">
          <div class="crew-member" v-for="m in r.members" :key="m.worker_id">
            <span class="crew-avatar">{{ m.name.trim().charAt(0) }}</span>
            <div><strong>{{ m.name }} {{ m.worker_id === account.id ? "(вы)" : "" }}</strong><small>{{ m.position === 1 ? "Старший мастер" : "Участник" }} · {{ skills[m.required_skill] }}</small></div>
            <span class="status-pill" :data-tone="m.status === 'declined' ? 'danger' : m.status === 'pending' ? 'warning' : 'success'">{{ crewMemberStatus[m.status] }}{{ m.released && m.status !== 'done' ? ' · снят' : '' }}</span>
          </div>
        </div>
        <div class="actions crew-actions">
          <button v-if="(isClient || isAdmin) && r.status === 'requested'" :disabled="busy || loading" @click="toggleAutomatic(r)">{{ r.auto_match ? "Остановить автоподбор" : "Включить автоподбор" }}</button>
          <button v-if="isAdmin && r.status === 'requested'" class="primary" :disabled="busy || loading" @click="action(r,'assign')">Подобрать и предложить состав</button>
          <button v-if="isAdmin && ['offered','confirmed'].includes(r.status)" :disabled="busy || loading" @click="action(r,'release')">Снять состав</button>
          <button v-if="isAdmin && r.status === 'in_progress'" :disabled="busy || loading" @click="action(r,'abort')">Прервать работы</button>
          <button v-if="(isClient || isAdmin) && ['requested','offered','confirmed'].includes(r.status)" :disabled="busy || loading" @click="action(r,'cancel')">Отменить заявку</button>
          <button v-if="isClient && r.status === 'awaiting_confirmation'" class="primary" :disabled="busy || loading" @click="action(r,'confirm')">Подтвердить завершение</button>
          <template v-if="myMember(r) && !myMember(r)?.released">
            <button v-if="r.status === 'offered' && myMember(r)?.status === 'pending'" class="primary" :disabled="busy || loading" @click="action(r,'accept')">Принять участие</button>
            <button v-if="['offered','confirmed'].includes(r.status)" :disabled="busy || loading" @click="action(r,'decline')">Отказаться</button>
            <button v-if="r.status === 'confirmed' && myMember(r)?.status === 'accepted'" class="primary" :disabled="busy || loading || !canArrive(r)" @click="action(r,'arrive')">Прибыл на объект</button>
            <button v-if="r.status === 'confirmed' && myMember(r)?.position === 1 && myMember(r)?.status === 'arrived'" class="primary" :disabled="busy || loading || !r.members.every(m => m.status === 'arrived')" @click="action(r,'start')">Начать работы</button>
            <button v-if="r.status === 'in_progress' && myMember(r)?.status === 'arrived'" class="primary" :disabled="busy || loading" @click="action(r,'done')">Завершил работу</button>
          </template>
        </div>
        <p class="muted" v-if="r.status === 'confirmed' && myMember(r)?.status === 'accepted' && !canArrive(r)">Прибытие можно отметить за 15 минут до общего начала.</p>
      </div>
      <div class="actions" v-if="after || cursor">
        <button v-if="after" :disabled="loading || busy" @click="refresh(0)">К новым заявкам</button>
        <button v-if="cursor" :disabled="loading || busy" @click="refresh(cursor)">Следующая страница</button>
      </div>
    </section>
  </div>
</template>

<style scoped>
.crew-workspace { display:grid; gap:16px; }
.crew-explanation { color:var(--muted); line-height:1.55; margin:12px 0; }
.crew-form { margin-top:18px; border-top:1px solid var(--line,#3b5246); padding-top:16px; }
.crew-entry { padding:18px 0; border-top:1px solid var(--line,#3b5246); display:grid; gap:12px; }
.crew-heading { display:flex; align-items:flex-start; justify-content:space-between; gap:12px; flex-wrap:wrap; }
.crew-heading h3,.crew-heading p { margin:0; }
.crew-description { white-space:pre-wrap; overflow-wrap:anywhere; margin:0; line-height:1.5; }
.crew-details { display:grid; grid-template-columns:repeat(auto-fit,minmax(min(100%,210px),1fr)); gap:12px; margin:0; }
.crew-details dt,.crew-member small { font-size:12px; color:var(--muted); }
.crew-details dd { margin:4px 0 0; overflow-wrap:anywhere; }
.crew-members { display:grid; gap:7px; }
.crew-member { display:flex; flex-wrap:wrap; align-items:center; gap:10px; padding:9px 12px; background:rgba(143,180,158,.07); border-radius:6px; }
.crew-member > div { flex:1; min-width:90px; overflow-wrap:anywhere; }
.crew-member small { display:block; margin-top:3px; }
.crew-avatar { display:grid; place-items:center; border-radius:50%; background:#375245; width:34px; height:34px; flex-shrink:0; }
.crew-actions { flex-wrap:wrap; }
.crew-positions { border:1px solid var(--border,#3b5246); border-radius:8px; padding:12px; margin:0 0 12px; min-width:0; }
.crew-positions legend { padding:0 7px; font-weight:600; }
.crew-auto-option { display:flex; align-items:center; gap:9px; margin:10px 0; }
.crew-auto-option input { width:17px; height:17px; flex:none; margin:0; }
.crew-search-info { border-left:3px solid #769e84; padding:6px 12px; background:rgba(143,180,158,.07); }
.crew-pricing { display:grid; gap:12px; margin:12px 0; }
.crew-search-info p { margin:5px 0 0; font-size:13px; }
</style>

<style scoped>
.crew-form-fields { border:0; margin:0; padding:0; min-width:0; display:grid; gap:12px; }
</style>
