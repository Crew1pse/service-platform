export type DurationForecast = {
  status: "available" | "insufficient" | "outside_limit";
  method: string;
  scope?: "competency" | "service";
  history_days: number;
  samples?: number;
  lower_minutes?: number;
  median_minutes?: number;
  upper_minutes?: number;
  suggested_minutes?: number;
  price_low_minor?: number;
  price_suggested_minor?: number;
  price_high_minor?: number;
  tariff_revision?: string;
};

export type DemandForecast = {
  status: "available" | "insufficient";
  method: string;
  weeks: number;
  history_start?: string;
  history_end_exclusive?: string;
  days: { date: string; expected: number; observed_min: number; observed_max: number }[];
};
