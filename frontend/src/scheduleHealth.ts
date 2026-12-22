export interface VisitHealth {
  source?: "order"|"crew";
  order_id: number;
  worker_id: number;
  worker: string;
  title: string;
  status: string;
  offer_id: number | null;
  planned_start: string | null;
  projected_start: string | null;
  projected_end: string | null;
  reported_end: string | null;
  delay_minutes: number;
  level: "ok" | "warning" | "risk";
  reasons: string[];
  can_requeue: boolean;
}

export interface ScheduleHealth {
  calculated_at: string;
  routing_source: "estimated";
  visits: VisitHealth[];
}

export const riskReasons: Record<string, string> = {
  offline: "Мастер не на линии",
  previous_uncertain: "Нет точной оценки предыдущей работы",
  missing_schedule: "Не задано время визита",
  missing_start: "Не зафиксировано начало работ",
  remaining_unknown: "Работа продолжается, оценку нужно обновить",
  overrun: "Работа длится дольше плана",
  offer_expired: "Срок ответа истёк",
  location_unknown: "Нет актуальных координат",
  late_start: "Прогнозируется опоздание",
  customer_window: "Не укладывается в окно клиента",
  shift_unknown: "Нет активной смены",
  shift_end: "Не укладывается в смену",
};
