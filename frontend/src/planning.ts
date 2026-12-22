export const skills = {
  general: "Общие работы",
  plumbing: "Сантехника",
  electrical: "Электрика",
  cleaning: "Уборка",
} as const;
export type Skill = keyof typeof skills;
export function localDate(date: Date) {
  return new Date(date.getTime() - date.getTimezoneOffset() * 60000)
    .toISOString()
    .slice(0, 16);
}
export function displayDate(value: string | null) {
  return value
    ? new Date(value).toLocaleString("ru-RU", {
        dateStyle: "short",
        timeStyle: "short",
      })
    : "—";
}

export function calendarStart(date: Date, mode: "week" | "day") {
  const start = new Date(date);
  start.setHours(0, 0, 0, 0);
  if (mode === "week") start.setDate(start.getDate() - (start.getDay() + 6) % 7);
  return start;
}
export function addCalendarDays(date: Date, days: number) {
  const result = new Date(date);
  result.setDate(result.getDate() + days);
  return result;
}
export function clippedInterval(start: Date, end: Date, from: Date, to: Date) {
  const first = Math.max(start.getTime(), from.getTime());
  const last = Math.min(end.getTime(), to.getTime());
  const span = to.getTime() - from.getTime();
  if (!Number.isFinite(first + last) || last <= first || span <= 0) return null;
  return { left: (first - from.getTime()) / span * 100, width: (last - first) / span * 100 };
}
