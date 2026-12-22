<script setup lang="ts">
import { computed } from "vue";
import type { Account } from "./accounts";
import type { Service } from "./commerce";
import { money } from "./commerce";
import type { OrderSummary } from "./orderSearch";
import { orderLabels, statusTone, type Order } from "./orders";
import { displayDate, skills } from "./planning";
const props = defineProps<{ account: Account; orders: Order[]; catalog: Service[]; busy: boolean; summary?: OrderSummary }>();
const emit = defineEmits<{ navigate: [page: string]; service: [service: Service]; order: [id: number] }>();
const recent = computed(() => [...props.orders].sort((a,b) => b.created_at.localeCompare(a.created_at)).slice(0,4));
const needsConfirmation = computed(() => props.orders.filter(order => order.status === "awaiting_confirmation"));
const firstName = computed(() => props.account.name.trim().split(/\s+/)[0]);
</script>
<template>
  <div class="home-stack">
    <section class="welcome-panel">
      <div><p class="muted">Личный кабинет</p><h2>Здравствуйте, {{ firstName }}!</h2><p>Найдите мастера, оформите заявку и следите за выполнением в одном месте.</p>
      <div class="actions"><button class="primary" @click="emit('navigate', 'new')">+ Создать заявку</button><button @click="emit('navigate', 'services')">Каталог услуг</button></div></div>
      <div class="welcome-summary"><p class="muted">Ваши заявки</p><strong>{{ summary?.active ?? "—" }}</strong><span>активных</span><button class="text-button" @click="emit('navigate','orders')">Посмотреть заказы →</button></div>
    </section>
    <div class="metrics dashboard-metrics">
      <div><p>Всего заказов</p><strong>{{ summary?.total ?? "—" }}</strong></div><div><p>В работе и подборе</p><strong>{{ summary?.active ?? "—" }}</strong></div><div><p>Выполнено</p><strong>{{ summary?.completed ?? "—" }}</strong></div>
    </div>
    <section v-if="needsConfirmation.length" class="attention-panel">
      <div class="section-title"><div><h2>Нужно ваше подтверждение</h2><p class="muted">Мастер завершил работу. Проверьте результат перед подтверждением.</p></div></div>
      <button v-for="order in needsConfirmation" :key="order.id" class="recent-order" @click="emit('order', order.id)">
        <div><strong>{{ order.title }}</strong><span class="muted">#{{ order.id }} · {{ orderLabels[order.status] }}</span></div>
        <span class="tile-link">Открыть заявку →</span>
      </button>
    </section>
    <section>
      <div class="section-title"><h2>Услуги каталога</h2><button class="text-button" @click="emit('navigate','services')">Все услуги →</button></div>
      <div v-if="catalog.length" class="service-grid home-services">
        <button v-for="s in catalog.slice(0,4)" :key="s.id" class="service-card service-tile" @click="emit('service',s)">
          <span class="service-icon" aria-hidden="true">{{ s.skill === 'electrical' ? 'ϟ' : s.skill === 'plumbing' ? '≈' : s.skill === 'cleaning' ? '✧' : '⊞' }}</span>
          <span class="muted">{{ skills[s.skill] }}</span><strong>{{ s.name }}</strong><span>{{ money(s.base_minor + s.hourly_minor) }} / 60 мин</span><span class="tile-link">Оформить →</span>
        </button>
      </div><p v-else class="muted">{{ busy ? 'Загрузка каталога…' : 'Нет доступных услуг.' }}</p>
    </section>
    <section>
      <div class="section-title"><h2>Последние заказы</h2><button class="text-button" @click="emit('navigate','orders')">Все заказы →</button></div>
      <button v-for="o in recent" :key="o.id" class="recent-order" @click="emit('order',o.id)"><div><strong>{{ o.title }}</strong><span class="muted">#{{ o.id }} · {{ displayDate(o.created_at) }}</span></div><span class="status-pill" :data-tone="statusTone(o.status)">{{ orderLabels[o.status] || o.status }}</span><b>{{ money(o.price_minor) }}</b></button>
      <div v-if="!recent.length" class="empty-state" role="status"><h3>{{ busy ? 'Загрузка…' : 'У вас пока нет заказов' }}</h3><button v-if="!busy" class="primary" @click="emit('navigate','new')">Оформить первый заказ</button></div>
    </section>
  </div>
</template>
