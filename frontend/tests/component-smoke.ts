import assert from "node:assert/strict";
import { ApiError, SessionChangedError, accountResourceURL, advanceSession, request } from "../src/api";
import { createRenderer, h, nextTick, ref } from "vue";
import OptimizationPanel from "../src/OptimizationPanel.vue";
import ProfilePanel from "../src/ProfilePanel.vue";
import IntegrationsPanel from "../src/IntegrationsPanel.vue";
import DurationForecast from "../src/DurationForecast.vue";
import DemandForecast from "../src/DemandForecast.vue";
import AnalyticsPanel from "../src/AnalyticsPanel.vue";
import { filterServices } from "../src/serviceSearch";
import HomePanel from "../src/HomePanel.vue";
import PublicPortal from "../src/PublicPortal.vue";
import OrderHistory from "../src/OrderHistory.vue";
import WorkspaceNav from "../src/WorkspaceNav.vue";
import OrderWorkspace from "../src/OrderWorkspace.vue";
import IncomeChart from "../src/IncomeChart.vue";
import DaySchedule from "../src/DaySchedule.vue";
import { calendarStart, addCalendarDays, clippedInterval } from "../src/planning";
import { orderPageUrl } from "../src/orderSearch";
import WeekSchedule from "../src/WeekSchedule.vue";
import type { Order } from "../src/orders";
import type { Account } from "../src/accounts";
import { statusTone, offerSeconds } from "../src/orders";
import { authHash, parsePublicRoute } from "../src/publicRoutes";
import { parseWorkspaceRoute, workspaceHash } from "../src/workspaceRoutes";

// The custom renderer is not a browser. Supply only the two constructors
// consulted by Vue's native v-model directive when checking input focus.
if (!globalThis.Document) Object.defineProperty(globalThis, "Document", { value: class TestDocument {} });
if (!globalThis.ShadowRoot) Object.defineProperty(globalThis, "ShadowRoot", { value: class TestShadowRoot {} });
interface Node {
  type: string;
  text: string;
  props: Record<string, any>;
  children: Node[];
  parent: Node | null;
  listeners: Record<string, ((event: any) => void)[]>;
  value: string;
  options: Node[];
  selectedIndex: number;
  addEventListener: (type: string, handler: (event: any) => void) => void;
  getRootNode: () => {activeElement: null};
}
function node(type: string, text = ""): Node { return {type,text,props:{},children:[],parent:null,value:"",get options(){return this.children.filter(child=>child.type==="option");},selectedIndex:-1,listeners:{},addEventListener(type,handler){ (this.listeners[type] ??= []).push(handler); },getRootNode(){return {activeElement:null};}}; }
function detach(n: Node) { if (n.parent) n.parent.children.splice(n.parent.children.indexOf(n), 1); n.parent = null; }
const renderer = createRenderer<Node, Node>({
  createElement: type => node(type),
  createText: text => node("#text",text),
  createComment: text => node("#comment",text),
  insert(child, parent, anchor) {
    detach(child);
    const index = anchor ? parent.children.indexOf(anchor) : -1;
    if (index >= 0) parent.children.splice(index, 0, child); else parent.children.push(child);
    child.parent = parent;
  },
  remove: detach,
  setText(n,text) { n.text = text; },
  setElementText(n,text) { n.text = text; n.children = []; },
  parentNode: n => n.parent,
  nextSibling: n => n.parent?.children[n.parent.children.indexOf(n)+1] ?? null,
  patchProp(n,key,_prev,value) { n.props[key] = value; if (key === "value") n.value = value; },
});
function flatten(n: Node): Node[] { return [n,...n.children.flatMap(flatten)]; }
function content(n: Node): string { return (n.type === "#comment" ? "" : n.text) + n.children.map(content).join(""); }
function button(root: Node, title: string) {
  const match=flatten(root).find(n => n.type==="button" && content(n).includes(title));
  assert.ok(match, "Missing button: "+title);
  return match;
}
function click(root: Node,title: string) {
  const handler=button(root,title).props.onClick;
  assert.equal(typeof handler,"function");
  handler();
}
function input(root: Node, selector: (node: Node) => boolean, value: string) {
  const match=flatten(root).find(n => n.type === "input" && selector(n));
  assert.ok(match, "Missing input");
  match.value=value;
  for (const listener of match.listeners.input ?? []) listener({target:match});
}
function mount(render: () => ReturnType<typeof h>) {
  const root=node("root");
  const app=renderer.createApp({render});
  app.config.errorHandler = error => { throw error; };
  app.mount(root);
  return {root,dispose:()=>app.unmount()};
}

const account: Account={id:1,name:"Тестовый клиент",role:"client",email:"client@demo.local",phone:""};
const order: Order={
  id:9,title:"Ремонт",address:"Тестовая улица, 9",status:"offered",executor:"Мастер",created_at:new Date().toISOString(),
  skill:"general",window_start:null,window_end:null,duration_minutes:60,planned_start:null,price_minor:150000,net_minor:135000,
  review_rating:null,review_comment:null,description:"Описание",competency:"",auto_match:true,offer_expires_at:null,offer_attempts:1,last_match_attempt:null,
};
const actions: string[]=[];
const home=mount(()=>h(HomePanel,{
  account, orders:[order], catalog:[{id:2,name:"Ремонт",description:"",skill:"general",base_minor:100000,hourly_minor:50000,active:true,revision:1}],busy:false,
  onNavigate:(key:string)=>actions.push(key),onService:(s:{id:number})=>actions.push("service:"+s.id),onOrder:(id:number)=>actions.push("order:"+id),
}));
assert.match(content(home.root),/Здравствуйте, Тестовый/);
click(home.root,"Создать заявку"); click(home.root,"Оформить →"); click(home.root,"#9");
assert.deepEqual(actions,["new","service:2","order:9"]);
home.dispose();

const nav=mount(()=>h(WorkspaceNav,{account,items:[["home","Главная"],["orders","Мои заказы"],["notifications","Уведомления"]],page:"orders",unread:2,busy:false,onNavigate:(key:string)=>actions.push(key),onLogout:()=>actions.push("logout")}));
assert.equal(button(nav.root,"Мои заказы").props["aria-current"],"page");
click(nav.root,"Уведомления"); click(nav.root,"Выйти из аккаунта");
assert.deepEqual(actions.slice(-2),["notifications","logout"]); nav.dispose();

const orders=ref([{...order},{...order,id:10,title:"Уборка",status:"accepted"}]);
const busy=ref(false);
const requestedId=ref<number | undefined>(9);
const workspace=mount(()=>h(OrderWorkspace,{orders:orders.value,role:"executor",busy:busy.value,requestedId:requestedId.value,onChange:(o:Order,status:string)=>actions.push(o.id+":"+status)}));
click(workspace.root,"Принять заявку");
assert.equal(actions.at(-1),"9:accepted");
click(workspace.root,"#10"); await nextTick();
click(workspace.root,"Выехать"); assert.equal(actions.at(-1),"10:on_the_way");
orders.value=orders.value.map(o=>({...o})); await nextTick();
assert.match(content(workspace.root),/Уборка/);
assert.ok(button(workspace.root,"Выехать"));
busy.value=true; await nextTick(); assert.equal(button(workspace.root,"Выехать").props.disabled,true);
orders.value=[]; await nextTick(); assert.match(content(workspace.root),/Загрузка заявок/);
busy.value=false; await nextTick(); assert.match(content(workspace.root),/Нет подходящих заявок/);
workspace.dispose();

// An unrestricted client preference must never be shown as the actual
// provider after a team or company has accepted the order.
const assigned = ref<Order>({...order, status:"accepted", provider_preference:"any", provider_kind:"company", provider_name:"Сервисная компания"});
const providerDetail = mount(() => h(OrderWorkspace, {orders:[assigned.value], role:"client", busy:false}));
assert.match(content(providerDetail.root), /Предпочтение клиентаЛюбой подходящий поставщик/);
assert.match(content(providerDetail.root), /Тип назначенного исполнителяМастер от компании/);
assert.match(content(providerDetail.root), /ПоставщикСервисная компания/);
assigned.value = {...assigned.value, status:"created", executor:"", provider_kind:null, provider_name:""};
await nextTick();
assert.match(content(providerDetail.root), /Тип назначенного исполнителяНе назначен/);
assert.doesNotMatch(content(providerDetail.root), /Сервисная компания/);
providerDetail.dispose();
console.log("PASS: actual provider identity is distinct from customer preference and cleared on redispatch.");


// A manual assignment belongs to exactly one order. Selecting a different
// row must not reuse the previous email, even after a refresh.
const manualOrders = ref([{...order,status:"created"},{...order,id:10,status:"created"}]);
const manual = mount(()=>h(OrderWorkspace,{
  orders:manualOrders.value,role:"admin",busy:false,
  onChange:(o:Order,status:string,email?:string)=>actions.push([o.id,status,email].join(":")),
}));
const assign = () => button(manual.root,"Назначить мастера");
assert.equal(assign().props.disabled,true);
input(manual.root,n=>n.props.type==="email","invalid"); await nextTick();
assert.equal(assign().props.disabled,true);
input(manual.root,n=>n.props.type==="email","master@example.org"); await nextTick();
assert.equal(assign().props.disabled,false);
click(manual.root,"Назначить мастера");
assert.equal(actions.at(-1),"9:offered:master@example.org");
manualOrders.value=manualOrders.value.map(o=>({...o})); await nextTick();
assert.equal(assign().props.disabled,false);
click(manual.root,"#10"); await nextTick();
assert.equal(assign().props.disabled,true);
manual.dispose();

const acceptedOrder = {...order, status:"accepted"};
const acceptedAdmin = mount(()=>h(OrderWorkspace,{
  orders:[acceptedOrder], role:"admin", busy:false,
  onChange:(o:Order,status:string)=>actions.push(o.id+":"+status),
}));
click(acceptedAdmin.root,"Отменить"); assert.equal(actions.at(-1),"9:cancelled");
acceptedAdmin.dispose();
const acceptedClient = mount(()=>h(OrderWorkspace,{orders:[acceptedOrder],role:"client",busy:false}));
assert.doesNotMatch(content(acceptedClient.root),/Отменить/);
acceptedClient.dispose();
console.log("PASS: administrator can cancel accepted order, customer cannot.");

const confirmation = mount(()=>h(HomePanel,{
  account, orders:[{...order,status:"awaiting_confirmation"}],catalog:[],busy:false,
  onOrder:(id:number)=>actions.push("confirm-order:"+id),
}));
assert.match(content(confirmation.root),/Нужно ваше подтверждение/);
click(confirmation.root,"Открыть заявку");
assert.equal(actions.at(-1),"confirm-order:9"); confirmation.dispose();

const searchNav = mount(()=>h(WorkspaceNav,{
  account:{...account,role:"admin"},page:"dispatch",unread:0,busy:false,
  items:[["dispatch","Диспетчерская"],["planner","Планировщик"],["map","Живая карта"],["analytics","Аналитика"],["executors","Исполнители"],["services","Услуги"],["optimization","Алгоритмы"],["decisions","Журнал решений"],["roles","Роли и доступ"],["profiles","Профиль"],["notifications","Уведомления"]],
  onNavigate:(key:string)=>actions.push("nav:"+key),
}));
input(searchNav.root,n=>n.props["aria-label"]==="Поиск раздела","журнал решении"); await nextTick();
// Exact stem matches are deliberate; an unmatched query exposes an empty state.
assert.match(content(searchNav.root),/Разделы не найдены/);
input(searchNav.root,n=>n.props["aria-label"]==="Поиск раздела","решений журнал"); await nextTick();
assert.match(content(searchNav.root),/Журнал решений/);
assert.doesNotMatch(content(searchNav.root),/Диспетчерская/);
click(searchNav.root,"Журнал решений"); await nextTick();
assert.equal(actions.at(-1),"nav:decisions");
assert.match(content(searchNav.root),/Диспетчерская/); searchNav.dispose();

const fixtures = [
  {id:1,name:"Замена счётчика",description:"Установка",skill:"electrical" as const,base_minor:100,hourly_minor:50},
  {id:2,name:"Уборка",description:"После ремонта",skill:"cleaning" as const,base_minor:100,hourly_minor:50},
];
assert.deepEqual(filterServices(fixtures,"электрика счетчика","").map(s=>s.id),[1]);
assert.deepEqual(filterServices(fixtures,"замена","cleaning"),[]);
assert.equal(filterServices(fixtures,"  ","").length,2);
console.log("PASS: assignment email isolated per order, confirmation shortcut, filtered navigation, tokenized catalog search.");
const chart=mount(()=>h(IncomeChart,{entries:[]}));
assert.match(content(chart.root),/начислений нет/);
assert.equal(flatten(chart.root).filter(n=>n.props.role==="listitem").length,7);
chart.dispose();
const monday = ref(calendarStart(new Date(2026,0,5),"week"));
const week=mount(()=>h(WeekSchedule,{shifts:[],orders:[],start:monday.value}));
const weekBefore=content(week.root);
monday.value=addCalendarDays(monday.value,7); await nextTick();
assert.notEqual(content(week.root),weekBefore);
monday.value=addCalendarDays(monday.value,-7); await nextTick();
assert.equal(content(week.root),weekBefore);
week.dispose();
const day = new Date(2026,0,5);
const start = new Date(2026,0,4,23);
const end = new Date(2026,0,5,2);
assert.equal(clippedInterval(start,end,day,addCalendarDays(day,1))?.left,0);
assert.equal(clippedInterval(start,day,day,addCalendarDays(day,1)),null);
const daily=mount(()=>h(DaySchedule,{
  day, shifts:[{id:1,executor_id:2,name:"Мастер",starts_at:start.toISOString(),ends_at:end.toISOString()}],
  orders:[{id:9,executor_id:2,executor:"Мастер",title:"Ремонт",status:"accepted",planned_start:new Date(2026,0,5,1).toISOString(),duration_minutes:30}],
  onOpen:(id:number,status:string)=>actions.push(id+":"+status)
}));
assert.match(content(daily.root),/Мастер/);
click(daily.root,"#9 Ремонт"); assert.equal(actions.at(-1),"9:accepted"); daily.dispose();
const searchURL = new URL(orderPageUrl({page:"active",query:"а & б",status:"accepted",skill:"general",offset:20,id:9}),"http://test");
assert.equal(searchURL.searchParams.get("scope"),"active");
assert.equal(searchURL.searchParams.get("q"),"а & б");
assert.equal(searchURL.searchParams.get("offset"),"20");
assert.equal(searchURL.searchParams.get("id"),"9");
assert.equal(statusTone("cancelled"),"danger");
assert.equal(statusTone("completed"),"success");
console.log("PASS: home navigation, catalog selection, account navigation, order selection and transitions, refresh with stable selection, disabled and empty states, income chart, calendar navigation.");

assert.deepEqual(parsePublicRoute(""), {kind:"home"});
assert.deepEqual(parsePublicRoute("#catalog"), {kind:"catalog"});
assert.deepEqual(parsePublicRoute("#service/12"), {kind:"service",id:12});
assert.deepEqual(parsePublicRoute(authHash("login","client",12)), {kind:"auth",mode:"login",role:"client",serviceId:12});
assert.deepEqual(parsePublicRoute(authHash("register","executor")), {kind:"auth",mode:"register",role:"executor",serviceId:0});
assert.equal(parsePublicRoute("#verify?token=abc").kind,"auth");
assert.equal(parsePublicRoute("#service/999999999999999999999").kind,"catalog");
assert.equal(offerSeconds("2026-01-01T12:00:00Z",Date.parse("2026-01-01T11:59:30.500Z")),30);
assert.equal(offerSeconds("2026-01-01T12:00:00Z",Date.parse("2026-01-01T12:00:10Z")),0);
assert.equal(offerSeconds(null,Date.now()),null);
const expiredOrder=mount(()=>h(OrderWorkspace,{orders:[{...order,offer_expires_at:new Date(Date.now()-1000).toISOString()}],role:"executor",busy:false,}));
assert.match(content(expiredOrder.root),/Время предложения истекло/);
assert.equal(button(expiredOrder.root,"Принять заявку").props.disabled,true);
expiredOrder.dispose();
console.log("PASS: public deep links, auth return target, offer countdown and disabled expired action.");

const originalFetch=globalThis.fetch;
const requested: string[]=[];
globalThis.fetch=async (input) => {
  const path=String(input); requested.push(path);
  const data=path.includes("/admin/analytics?") ? {total:105,statuses:[{key:"created",count:105}],skills:[{key:"general",count:105}],daily:[{date:"2026-01-01",created:105,settled:0}],finance:{gross_minor:0,commission_minor:0,net_minor:0}} : path.endsWith("/public/catalog") ? [{id:12,name:"Ремонт",description:"Услуга",skill:"general",base_minor:10000,hourly_minor:50000}] :
    [{id:1,status:"created",created_at:"2026-01-01T10:00:00Z"}];
  return new Response(JSON.stringify(data),{status:200,headers:{"Content-Type":"application/json"}});
};
try {
  const service=mount(()=>h(PublicPortal,{route:{kind:"service",id:12},onAuthenticate:(mode:string,role:string,id?:number)=>actions.push([mode,role,id].join(":"))}));
  await new Promise(resolve=>setTimeout(resolve,0)); await nextTick();
  assert.match(content(service.root),/Ремонт/);
  click(service.root,"Заказать услугу");
  assert.equal(actions.at(-1),"login:client:12");
  service.dispose();
  const storefront=mount(()=>h(PublicPortal,{route:{kind:"home"},onNavigate:(hash:string)=>actions.push(hash)}));
  await new Promise(resolve=>setTimeout(resolve,0)); await nextTick();
  assert.match(content(storefront.root),/Найдено услуг: 1/);
  input(storefront.root,n=>n.props["aria-label"]==="Поиск услуги","несуществующая услуга"); await nextTick();
  assert.match(content(storefront.root),/Нет подходящих услуг/);
  click(storefront.root,"Показать все услуги"); await nextTick();
  assert.match(content(storefront.root),/Найдено услуг: 1/);
  click(storefront.root,"Общие работы"); await nextTick();
  assert.equal(actions.at(-1),"#catalog"); storefront.dispose();
  const masters=mount(()=>h(PublicPortal,{route:{kind:"masters"},onAuthenticate:(mode:string,role:string)=>actions.push([mode,role].join(":"))}));
  click(masters.root,"Стать исполнителем");
  assert.equal(actions.at(-1),"register:executor");
  await new Promise(resolve=>setTimeout(resolve,0)); masters.dispose();
  const history=mount(()=>h(OrderHistory,{orderId:9,status:"created"}));
  click(history.root,"Открыть");
  await new Promise(resolve=>setTimeout(resolve,0)); await nextTick();
  assert.match(content(history.root),/Новая/);
  assert.ok(requested.includes("/api/v1/orders/9/history"));
  history.dispose();
  const analytics=mount(()=>h(AnalyticsPanel));
  await new Promise(resolve=>setTimeout(resolve,0)); await nextTick();
  assert.match(content(analytics.root),/105/);
  assert.match(content(analytics.root),/Динамика заявок/);
  click(analytics.root,"7 дней");
  await new Promise(resolve=>setTimeout(resolve,0)); await nextTick();
  assert.ok(requested.filter(p=>p.includes("/admin/analytics?")).length===2);
  analytics.dispose();
} finally { globalThis.fetch=originalFetch; }
console.log("PASS: public service rendering, booking target, executor registration link and status history rendering and period analytics with mocked API.");

import { validateAppointment, newRequestKey } from "../src/orderDraft";
import { mergeChatMessages, chatPath, chatAvailable } from "../src/orderChat";
const fixedNow = new Date("2026-12-17T12:00:00Z");
const appointment = {
  address: "Адрес", latitude: 0, longitude: 0, autoMatch: true,
  windowStart: "2026-12-17T12:30:00Z", windowEnd: "2026-12-17T14:00:00Z", duration: 60
};
assert.equal(validateAppointment(appointment, fixedNow).ok,true);
assert.equal(validateAppointment({...appointment,latitude:null,longitude:null,autoMatch:false}, fixedNow).ok,false);
assert.equal(validateAppointment({...appointment,latitude:91}, fixedNow).ok,false);
assert.equal(validateAppointment({...appointment,windowEnd:appointment.windowStart}, fixedNow).ok,false);
assert.equal(validateAppointment({...appointment,duration:480}, fixedNow).ok,false);
assert.match(newRequestKey(),/^[a-f0-9]{32}$/);
assert.equal(chatAvailable("offered"),false);
assert.equal(chatAvailable("accepted"),true);
assert.equal(chatAvailable("completed"),true);
const chatOne={id:1,sender:"Клиент",mine:false,body:"Привет",created_at:fixedNow.toISOString()};
const chatTwo={...chatOne,id:2,mine:true,body:"Ответ"};
assert.deepEqual(mergeChatMessages([chatTwo],[chatTwo,chatOne]).map(m=>m.id),[1,2]);
assert.equal(chatPath(42,{after:5}),"/orders/42/chat?after=5");
console.log("PASS: appointment validation, secure request keys, chat eligibility, message deduplication and paging.");

// The forecast is advisory: no result on sparse history, explicit apply,
// stale responses ignored when the service or provider changes.
const forecastService=ref(12);
const forecastPreference=ref<"solo"|"company">("solo");
const forecastResponse={status:"available",method:"historical-quantiles-v1",scope:"competency",history_days:90,samples:22,lower_minutes:40,median_minutes:47,upper_minutes:75,suggested_minutes:60,price_low_minor:40000,price_suggested_minor:60000,price_high_minor:75000};
const deferred: ((response:Response)=>void)[]=[];
const bodies: unknown[]=[];
function response(data:unknown) { return new Response(JSON.stringify(data),{status:200,headers:{"Content-Type":"application/json"}}); }
globalThis.fetch=async (url,init) => {
  if (String(url).includes("/admin/demand-forecast")) return response({status:"available",method:"weekday-mean-v1",weeks:6,days:[{date:"2026-12-21",expected:4.5,observed_min:2,observed_max:7}]});
  bodies.push(JSON.parse(String(init?.body)));
  return new Promise(resolve=>deferred.push(resolve));
};
try {
  const panel=mount(()=>h(DurationForecast,{serviceId:forecastService.value,competency:"leaks",providerPreference:forecastPreference.value,onApply:(v:number)=>actions.push("forecast:"+v)}));
  click(panel.root,"Получить прогноз");
  assert.deepEqual(bodies[0],{service_id:12,competency:"leaks",provider_preference:"solo"});
  deferred.shift()!(response({status:"insufficient",method:"historical-quantiles-v1",history_days:90}));
  await new Promise(resolve=>setTimeout(resolve,0)); await nextTick();
  assert.match(content(panel.root),/Недостаточно похожих/);
  assert.doesNotMatch(content(panel.root),/Использовать/);
  click(panel.root,"Получить прогноз");
  forecastPreference.value="company"; await nextTick();
  click(panel.root,"Получить прогноз");
  const stale=deferred.shift()!;
  const latest=deferred.shift()!;
  latest(response(forecastResponse));
  await new Promise(resolve=>setTimeout(resolve,0)); await nextTick();
  assert.match(content(panel.root),/Использовать 60 мин/);
  stale(response({status:"insufficient",method:"historical-quantiles-v1",history_days:90}));
  await new Promise(resolve=>setTimeout(resolve,0)); await nextTick();
  assert.match(content(panel.root),/Использовать 60 мин/);
  click(panel.root,"Использовать 60 мин");
  assert.equal(actions.at(-1),"forecast:60");
  forecastService.value=13; await nextTick();
  assert.doesNotMatch(content(panel.root),/Использовать 60 мин/);
  panel.dispose();

  const demand=mount(()=>h(DemandForecast));
  click(demand.root,"Оценить спрос");
  await new Promise(resolve=>setTimeout(resolve,0)); await nextTick();
  assert.match(content(demand.root),/4,5/);
  assert.match(content(demand.root),/2–7/);
  demand.dispose();
} finally { globalThis.fetch=originalFetch; }
console.log("PASS: duration forecast empty state, stale requests, explicit apply, and demand report.");

const clientPages = ["home", "new", "orders", "profiles"];
const clientRole = "Клиент";
assert.deepEqual(parseWorkspaceRoute(workspaceHash(clientRole, "new", 17), clientRole, clientPages),
  {page:"new", serviceId:17, orderId:undefined, chat:false});
assert.deepEqual(parseWorkspaceRoute(workspaceHash(clientRole, "orders", 42, true), clientRole, clientPages),
  {page:"orders", orderId:42, serviceId:undefined, chat:true});
assert.equal(parseWorkspaceRoute(workspaceHash("Администратор", "orders", 42), clientRole, clientPages), undefined);
assert.equal(parseWorkspaceRoute("#%ZZ/orders/42", clientRole, clientPages), undefined);
assert.equal(parseWorkspaceRoute(workspaceHash(clientRole, "orders") + "/9007199254740992", clientRole, clientPages)?.orderId, undefined);
assert.equal(parseWorkspaceRoute(workspaceHash(clientRole, "profiles") + "/42?chat=1", clientRole, clientPages)?.chat, false);
assert.equal(parseWorkspaceRoute(workspaceHash(clientRole, "orders") + "/42/extra", clientRole, clientPages), undefined);
console.log("PASS: workspace route roundtrip, role scope and invalid identifier handling.");

import { payoutStorageKey, readPayoutDraft, usePayoutRequest, validPayoutAmount,
  hasPendingPayout, clearOtherPendingPayouts, clearPendingPayouts, payoutReceiptMessage } from "../src/payoutDraft";
assert.equal(validPayoutAmount(1), true);
for (const value of [0, -1, 0.5, Infinity, 100_000_000_001]) assert.equal(validPayoutAmount(value), false);
const storage = new Map<string,string>();
const savedStorage = Object.getOwnPropertyDescriptor(globalThis, "sessionStorage");
Object.defineProperty(globalThis, "sessionStorage", { configurable: true, value: {
  get length() { return storage.size; },
  key: (index:number) => [...storage.keys()][index] ?? null,
  getItem: (key:string) => storage.get(key) ?? null,
  setItem: (key:string, value:string) => storage.set(key,value),
  removeItem: (key:string) => storage.delete(key),
}});
const personalKey = payoutStorageKey(18);
const organizationKey = payoutStorageKey(18, 30);
const sentPayouts: unknown[] = [];
try {
  globalThis.fetch = async (_, init) => {
    sentPayouts.push(JSON.parse(String(init?.body)));
    throw new Error("response lost");
  };
  const initial = usePayoutRequest(18);
  await assert.rejects(initial.submit(12000));
  assert.equal(readPayoutDraft(personalKey)?.amount_minor, 12000);
  assert.equal(readPayoutDraft(organizationKey), null);
  assert.equal(readPayoutDraft(payoutStorageKey(19)), null);
  assert.equal(hasPendingPayout(18), true);
  const reopened = usePayoutRequest(18);
  // A malformed 2xx, wrong amount, or ambiguous conflict is never an acknowledgement.
  for (const invalid of [{id:42}, {id:0,amount_minor:12000,status:"requested"},
      {id:42,amount_minor:12001,status:"requested"}, {id:42,amount_minor:12000,status:"unknown"}]) {
    globalThis.fetch = async (_, init) => {
      sentPayouts.push(JSON.parse(String(init?.body)));
      return response(invalid);
    };
    await assert.rejects(reopened.submit(500), /не подтвердил/);
    assert.equal(readPayoutDraft(personalKey)?.amount_minor, 12000);
  }
  for (const code of ["request_key_conflict", undefined]) {
    globalThis.fetch = async () => new Response(JSON.stringify({error:"Конфликт",code}),{status:409});
    await assert.rejects(reopened.submit());
    assert.equal(readPayoutDraft(personalKey)?.amount_minor, 12000);
  }
  globalThis.fetch = async (_, init) => {
    sentPayouts.push(JSON.parse(String(init?.body)));
    return response({id:42,amount_minor:12000,status:"rejected"});
  };
  const receipt = await reopened.submit(500);
  assert.match(payoutReceiptMessage(receipt), /уже отклонена/);
  assert.equal(sentPayouts.length, 6);
  assert.ok(sentPayouts.every(body => JSON.stringify(body) === JSON.stringify(sentPayouts[0])));
  assert.equal(reopened.pending.value, null);
  assert.equal(readPayoutDraft(personalKey), null);
  const org = usePayoutRequest(18,30);
  globalThis.fetch = async url => {
    assert.match(String(url), /\/organizations\/30\/payouts$/);
    return new Response(JSON.stringify({error:"Недостаточно средств",code:"insufficient_funds"}),{status:409});
  };
  await assert.rejects(org.submit(1));
  assert.equal(readPayoutDraft(organizationKey), null);
  globalThis.fetch = async () => { throw new Error("response lost"); };
  await assert.rejects(usePayoutRequest(18,30).submit(7));
  await assert.rejects(usePayoutRequest(19).submit(8));
  assert.ok(hasPendingPayout(18)); assert.ok(hasPendingPayout(19));
  clearOtherPendingPayouts(18);
  assert.ok(hasPendingPayout(18)); assert.equal(hasPendingPayout(19),false);
  clearPendingPayouts(18);
  assert.equal(hasPendingPayout(18),false);
} finally {
  globalThis.fetch = originalFetch;
  if (savedStorage) Object.defineProperty(globalThis,"sessionStorage",savedStorage);
  else Reflect.deleteProperty(globalThis,"sessionStorage");
}
console.log("PASS: payout receipts, malformed success, key conflict, scope, same-key retry, terminal status and account cleanup.");

let operationsUnavailable = false;
globalThis.fetch = async url => {
  if (String(url).endsWith("/admin/integrations")) return response([
    {name:"Redis",status:"healthy",detail:"PING"}
  ]);
  if (operationsUnavailable) return new Response(JSON.stringify({error:"Недоступно"}),{status:503});
  return response({
    instance:"api-a",region_filter:"",started_at:"2026-12-22T00:00:00Z",
    requests:100,inflight:1,server_errors:0,rate_limited:0,overload_rejected:7,
    account_work_rejected:5,event_handshake_rejected:2,account_work_capacity:8,event_handshake_capacity:16,
    average_ms:10,live_streams:2,dispatch_batches:4,dispatch_claimed:12,dispatch_offered:12,dispatch_errors:0,
    pool:{total:8,acquired:3,idle:5,max:8,wait_count:4,acquire_count:100,acquire_total_ms:200,cancelled_acquires:1},
    queue:{ready:0,processing:0,deferred:0,blocked:0,ordinary:0,crew:0},
    regions:[],truncated:false,
    latency:{samples:100,p50_upper_ms:10,p95_upper_ms:50,p99_upper_ms:null,over_10000_ms:2},
    runtime:{heap_object_bytes:10485760,goroutines:15,gc_cycles:4}
  });
};
try {
  const panel=mount(()=>h(IntegrationsPanel));
  await new Promise(resolve=>setTimeout(resolve,0)); await nextTick();
  assert.match(content(panel.root),/HTTP p95.*≤ 50/);
  assert.match(content(panel.root),/HTTP p99.*> 10 000/);
  assert.match(content(panel.root),/Объекты в куче Go.*10\.0/);
  assert.match(content(panel.root),/Отказы форм аккаунта5.*Параллельных форм: 8/);
  assert.match(content(panel.root),/Отказы открытия потока2.*Параллельных открытий: 16/);
  operationsUnavailable=true;
  click(panel.root,"Проверить");
  await new Promise(resolve=>setTimeout(resolve,0)); await nextTick();
  assert.match(content(panel.root),/Показаны последние доступные данные/);
  assert.match(content(panel.root),/HTTP p95.*≤ 50/);
  panel.dispose();
} finally { globalThis.fetch=originalFetch; }
console.log("PASS: latency bucket bounds, runtime gauges and stale telemetry warning.");

import { readSolveDraft, clearOtherSolveDrafts } from "../src/optimizationDraft";
let backgroundCalls: string[] = [];
const solveId = "bfa018a4-c91f-58fb-a7b1-42bfa98faa02";
const submitted: unknown[] = [];
const solveStorage = new Map<string,string>();
Object.defineProperty(globalThis, "sessionStorage", { configurable: true, value: {
  get length() { return solveStorage.size; }, key: (i:number) => [...solveStorage.keys()][i] ?? null,
  getItem: (key:string) => solveStorage.get(key) ?? null,
  setItem: (key:string, value:string) => solveStorage.set(key,value),
  removeItem: (key:string) => solveStorage.delete(key),
}});
try {
  // Lost POST response: the account-scoped request key and original matrix
  // survive remount, and the next request is byte-for-byte identical.
  globalThis.fetch = async (url, init) => {
    backgroundCalls.push(String(url));
    submitted.push(JSON.parse(String(init?.body)));
    throw new Error("response lost");
  };
  const lost = mount(()=>h(OptimizationPanel, {accountId: 18}));
  click(lost.root,"В фоне");
  await new Promise(resolve=>setTimeout(resolve,0)); await nextTick();
  assert.match(content(lost.root),/Ключ сохранён/);
  const draft = readSolveDraft(18);
  assert.ok(draft);
  assert.equal(readSolveDraft(19),null);
  lost.dispose();

  globalThis.fetch = async (url, init) => {
    backgroundCalls.push(String(url));
    if (String(url).endsWith("/optimization/jobs")) {
      submitted.push(JSON.parse(String(init?.body)));
      return response({job_id:solveId,status:"queued"});
    }
    return response({job_id:solveId,status:"completed",result:{status:"OPTIMAL",total_cost:7,assignments:[{order_index:0,executor_index:1},{order_index:1,executor_index:0}]}});
  };
  const panel=mount(()=>h(OptimizationPanel, {accountId: 18}));
  click(panel.root,"Продолжить расчёт");
  await new Promise(resolve=>setTimeout(resolve,0)); await nextTick();
  assert.match(content(panel.root),/Ожидает в очереди/);
  assert.equal(readSolveDraft(18)?.job_id, solveId);
  await new Promise(resolve=>setTimeout(resolve,1100)); await nextTick();
  assert.match(content(panel.root),/Фоновый расчёт завершён/);
  assert.match(content(panel.root),/OPTIMAL/);
  assert.deepEqual(submitted[0],submitted[1]);
  assert.deepEqual(backgroundCalls,["/api/v1/optimization/jobs","/api/v1/optimization/jobs","/api/v1/optimization/jobs/"+solveId]);
  assert.equal(readSolveDraft(18),null);
  panel.dispose();

  solveStorage.set("platform-solve-draft:18", JSON.stringify(draft));
  clearOtherSolveDrafts(19);
  assert.equal(readSolveDraft(18),null);
} finally {
  globalThis.fetch=originalFetch;
  if (savedStorage) Object.defineProperty(globalThis,"sessionStorage",savedStorage);
  else Reflect.deleteProperty(globalThis,"sessionStorage");
}
console.log("PASS: lost background response, scoped resume with the same key, polling and displayed result.");

let sessionCalls: string[] = [];
let sessionFailure = false;
globalThis.fetch = async (url, init) => {
  sessionCalls.push(`${init?.method} ${String(url)}`);
  if (String(url).endsWith("/revoke-others")) {
    if (sessionFailure) return new Response(JSON.stringify({error:"Повторите позже"}),{status:503});
    return response({active:1,limit:10});
  }
  return response({active:3,limit:10});
};
try {
  const panel=mount(()=>h(ProfilePanel,{account}));
  const settle=async()=>{ await new Promise(resolve=>setTimeout(resolve,0)); await nextTick(); };
  await settle();
  assert.match(content(panel.root),/Активные сессии: 3/);
  click(panel.root,"Завершить другие сессии"); await nextTick();
  click(panel.root,"Отмена"); await nextTick();
  assert.equal(sessionCalls.length,1);
  click(panel.root,"Завершить другие сессии"); await nextTick();
  sessionFailure=true;
  click(panel.root,"Да, завершить"); await settle();
  assert.match(content(panel.root),/Повторите позже/);
  assert.match(content(panel.root),/Активные сессии: 3/);
  sessionFailure=false;
  click(panel.root,"Да, завершить"); await settle();
  assert.match(content(panel.root),/Активные сессии: 1/);
  assert.match(content(panel.root),/Текущий вход сохранён/);
  assert.deepEqual(sessionCalls,[
    "GET /api/v1/profile/sessions",
    "POST /api/v1/profile/sessions/revoke-others",
    "POST /api/v1/profile/sessions/revoke-others",
  ]);
  panel.dispose();
} finally { globalThis.fetch=originalFetch; }
console.log("PASS: active sessions, cancellation, failure recovery and confirmed revocation.");


try {
  for (const [status, seconds, expected] of [[429, "60", 60], [503, "1", 1], [503, "bad", undefined], [429, "999999", undefined]] as const) {
    globalThis.fetch = async () => new Response(JSON.stringify({error:"Повторите позже"}), {status, headers:{"Retry-After":seconds}});
    await assert.rejects(request("/login", "POST", {}), (e: unknown) => {
      assert.ok(e instanceof ApiError);
      assert.equal(e.status, status);
      assert.equal(e.retryAfterSeconds, expected);
      assert.equal(e.message.includes(" сек."), expected !== undefined);
      return true;
    });
  }
} finally { globalThis.fetch=originalFetch; }
console.log("PASS: safe Retry-After feedback for authentication and overload responses.");

// A transport might still deliver a response after the associated browser
// session was replaced. Both the HTTP response and the body are fenced.
try {
  advanceSession(27);
  assert.equal(accountResourceURL("/events"), "/api/v1/events?account_context=27");
  assert.equal(accountResourceURL("/orders/1/photos/2?inline=1"), "/api/v1/orders/1/photos/2?inline=1&account_context=27");
  let deliver!: (response: Response) => void;
  let previousSignal: AbortSignal | undefined;
  globalThis.fetch = async (_, options) => {
    assert.equal(new Headers(options?.headers).get("X-Platform-Account"), "27");
    previousSignal = options?.signal ?? undefined;
    return new Promise<Response>(resolve => { deliver = resolve; });
  };
  const old = request("/orders");
  advanceSession(28);
  assert.equal(previousSignal?.aborted, true);
  deliver(response([{id: 42, address: "Old account"}]));
  await assert.rejects(old, SessionChangedError);

  globalThis.fetch = async (_, options) => {
    assert.equal(new Headers(options?.headers).get("X-Platform-Account"), "28");
    return response({id: 28});
  };
  assert.deepEqual(await request("/me"), {id: 28});

  let finishBody!: (value: unknown) => void;
  let bodyStarted!: () => void;
  const parsing = new Promise<void>(resolve => { bodyStarted = resolve; });
  globalThis.fetch = async () => ({
    ok: true, json: () => { bodyStarted(); return new Promise(resolve => { finishBody = resolve; }); }
  } as Response);
  const oldBody = request("/profile");
  await parsing;
  advanceSession();
  finishBody({id: 28});
  await assert.rejects(oldBody, SessionChangedError);

  globalThis.fetch = async (_, options) => {
    assert.equal(new Headers(options?.headers).get("X-Platform-Account"), null);
    return response({demo_mode: true});
  };
  assert.deepEqual(await request("/config"), {demo_mode: true});
} finally { advanceSession(); globalThis.fetch = originalFetch; }
console.log("PASS: cross-account header, abort and session fencing before and after JSON decoding.");

import CrewPanel from "../src/CrewPanel.vue";
import { useCrewCreation, readCrewDraft, clearOtherPendingCrews, type CrewCreation } from "../src/crewDraft";
const crewStorage = new Map<string,string>();
Object.defineProperty(globalThis, "sessionStorage", { configurable:true, value:{
  get length() { return crewStorage.size; }, key:(i:number) => [...crewStorage.keys()][i] ?? null,
  getItem:(key:string) => crewStorage.get(key) ?? null,
  setItem:(key:string,value:string) => crewStorage.set(key,value),
  removeItem:(key:string) => crewStorage.delete(key),
}});
const crewInput: CrewCreation = {
  skill:"general", required_skills:["general","plumbing"], service_ids:[12,13],
  duration_minutes:60, provider_kind:"company", quote_revision:"ab".repeat(32),
  quote_price_minor:20000, auto_match:false, crew_size:2, description:"Test work", address:"Test address",
  latitude:50, longitude:8, window_start:"2026-12-01T10:00:00Z", window_end:"2026-12-01T12:00:00Z",
};
const crewSent: unknown[]=[];
try {
  globalThis.fetch=async (url,init) => {
    assert.equal(String(url),"/api/v1/crew-requests");
    crewSent.push(JSON.parse(String(init?.body)));
    throw new Error("lost response");
  };
  await assert.rejects(useCrewCreation(18).submit(crewInput));
  const pendingCrew=readCrewDraft(18);
  assert.ok(pendingCrew);
  assert.equal(readCrewDraft(19),null);
  assert.match(pendingCrew.request_key,/^[a-f0-9]{32}$/);
  // Mount the existing crew page after reload with the expired but unresolved
  // request. No new form or quote may replace its original payload.
  globalThis.fetch=async (url,init) => {
    const path=String(url);
    if(path.endsWith("/catalog")) return response([]);
    if(path.includes("/crew-requests?")) return response({items:[],next_after_id:0});
    assert.equal(path,"/api/v1/crew-requests");
    crewSent.push(JSON.parse(String(init?.body)));
    return response({id:42});
  };
  const page=mount(()=>h(CrewPanel,{account:{...account,id:18}}));
  await new Promise(resolve=>setTimeout(resolve,0)); await nextTick();
  assert.match(content(page.root),/Подтверждение отправки/);
  assert.match(content(page.root),/Test address/);
  assert.ok(!flatten(page.root).some(n=>n.type==="button" && content(n).includes("Создать заявку")));
  click(page.root,"Повторить отправку");
  await new Promise(resolve=>setTimeout(resolve,0)); await nextTick();
  assert.deepEqual(crewSent[0],crewSent[1]);
  assert.equal(readCrewDraft(18),null);
  assert.match(content(page.root),/Заявка сохранена/);
  page.dispose();
  globalThis.fetch=async ()=>new Response(JSON.stringify({error:"Тариф обновлён"}),{status:409});
  await assert.rejects(useCrewCreation(18).submit(crewInput));
  assert.equal(readCrewDraft(18),null);
  globalThis.fetch=async ()=>new Response(JSON.stringify({error:"Конфликт ключа",code:"request_key_conflict"}),{status:409});
  await assert.rejects(useCrewCreation(18).submit(crewInput));
  assert.ok(readCrewDraft(18));
  clearOtherPendingCrews(19);
  assert.equal(readCrewDraft(18),null);
  // If tab storage is unavailable, the POST must never be attempted.
  Object.defineProperty(globalThis, "sessionStorage", {configurable:true,value:{getItem:()=>null,setItem:()=>{throw new Error("disabled");}}});
  let sent=false;
  globalThis.fetch=async ()=>{sent=true;return response({id:1});};
  await assert.rejects(useCrewCreation(18).submit(crewInput),/Заявка не отправлена/);
  assert.equal(sent,false);
} finally {
  globalThis.fetch=originalFetch;
  if (savedStorage) Object.defineProperty(globalThis,"sessionStorage",savedStorage);
  else Reflect.deleteProperty(globalThis,"sessionStorage");
}
console.log("PASS: crew creation lost response, restored page, same-key retry, account isolation, rejection and disabled storage.");
