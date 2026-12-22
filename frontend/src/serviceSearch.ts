import type { PublicService } from "./commerce";
import { skills, type Skill } from "./planning";

/** Match all search terms, including the category name. */
export function searchTerms(value: string): string[] {
  return value.trim().toLocaleLowerCase("ru-RU").replace(/ё/g, "е").split(/\s+/).filter(Boolean);
}

export function matchesTerms(value: string, terms: string[]): boolean {
  const searchable = value.toLocaleLowerCase("ru-RU").replace(/ё/g, "е");
  return terms.every(term => searchable.includes(term));
}

export function filterServices<T extends PublicService>(
  services: readonly T[], query: string, category: Skill | "",
): T[] {
  const terms = searchTerms(query);
  return services.filter(service =>
    (!category || service.skill === category) &&
    matchesTerms([service.name, service.description, skills[service.skill]].join(" "), terms),
  );
}
