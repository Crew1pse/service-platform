import type { Skill } from "./planning";
import type { ProviderKind } from "./providers";

export const competencies: Record<string, { skill: Skill; label: string }> = {
  assembly: { skill: "general", label: "Сборка мебели" },
  mounting: { skill: "general", label: "Монтаж и крепление" },
  minor_repair: { skill: "general", label: "Мелкий ремонт" },
  leaks: { skill: "plumbing", label: "Устранение протечек" },
  drain: { skill: "plumbing", label: "Устранение засоров" },
  fixtures: { skill: "plumbing", label: "Монтаж сантехники" },
  outlets: { skill: "electrical", label: "Розетки и выключатели" },
  lighting: { skill: "electrical", label: "Освещение" },
  wiring: { skill: "electrical", label: "Электропроводка" },
  kitchen_clean: { skill: "cleaning", label: "Уборка кухни" },
  bathroom_clean: { skill: "cleaning", label: "Уборка санузла" },
  deep_clean: { skill: "cleaning", label: "Генеральная уборка" },
};
export type Analysis = { skill: Skill | ""; competency: string; evidence: string[]; ambiguous: boolean };
export type Factors = Record<string, number>;
export type MatchingCandidate = {
  executor_id: number;
  provider_id?: number;
  provider_kind?: ProviderKind;
  provider_name?: string;
  executor_name: string;
  eta_minutes: number;
  score: number;
  rank: number;
  factors: Factors;
};
export const factorNames: Record<string, string> = {
  qualification: "Компетенция", travel: "Прибытие", rating: "Рейтинг",
  experience: "Опыт", load: "Недавние заказы", availability: "Свободная ёмкость", reliability: "Надёжность", punctuality: "Пунктуальность",
};
export function scoreText(score: number | null | undefined) {
  return score == null ? "—" : (score / 100).toLocaleString("ru-RU", { maximumFractionDigits: 2 }) + " / 100";
}


export const matchingFactors = [
  { name: "Компетенция", weight: 30, description: "Подтверждённая специализация по задаче." },
  { name: "Прибытие", weight: 22, description: "Оценка времени в пути до клиента." },
  { name: "Рейтинг", weight: 12, description: "Отзывы и базовая оценка мастера." },
  { name: "Опыт", weight: 8, description: "Завершённые работы этой категории за 90 дней." },
  { name: "Недавние заказы", weight: 6, description: "Выполненные заказы за неделю." },
  { name: "Свободная ёмкость", weight: 10, description: "Уже зарезервированные минуты обычных и бригадных работ (до 600 минут)." },
  { name: "Надёжность", weight: 7, description: "Доля завершённых предложений с учётом сглаживания." },
  { name: "Пунктуальность", weight: 5, description: "История своевременного прибытия." },
];
