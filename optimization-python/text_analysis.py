"""Local Russian-language keyword classifier; suggestions require confirmation."""
import re

# Prefixes cover common inflections without a remote NLP provider.
TERMS = {
    "assembly": ("general", ("собрат", "сборк", "шкаф", "мебел", "комод")),
    "mounting": ("general", ("повес", "крепеж", "креплен", "полк", "карниз")),
    "minor_repair": ("general", ("ручк", "двер", "петл", "мелк")),
    "leaks": ("plumbing", ("протеч", "протека", "теч", "капает", "труб")),
    "drain": ("plumbing", ("засор", "слив", "канализац", "сифон")),
    "fixtures": ("plumbing", ("смесител", "кран", "унитаз", "раковин")),
    "outlets": ("electrical", ("розет", "выключател", "автомат")),
    "lighting": ("electrical", ("ламп", "люстр", "светильник", "освещ")),
    "wiring": ("electrical", ("провод", "кабел", "щиток", "электрик")),
    "kitchen_clean": ("cleaning", ("кухн", "плит", "жир", "духовк")),
    "bathroom_clean": ("cleaning", ("плитк", "сануз", "налет", "ванн")),
    "deep_clean": ("cleaning", ("уборк", "убрат", "прибрат", "пылесос", "мыть", "помы", "вымы", "почист", "чистк", "отм", "гряз")),
}


# Object/location words can help identify a category but should not outweigh
# an explicit fault or operation. Repeated inflections of a root count once.
CONTEXT = {"шкаф", "мебел", "комод", "полк", "карниз", "двер", "труб", "раковин",
           "кухн", "плит", "плитк", "духовк", "сануз", "налет", "ванн", "гряз"}
CLEANING_INTENT = ("уборк", "убрат", "прибрат", "пылесос", "мыть", "помы", "вымы",
                   "почист", "чистк", "отм", "генеральн")
REPAIR_TARGET = ("засор", "слив", "канализац", "сифон", "протеч", "провод", "труб")
# Only explicit exclusion phrases are skipped. "Не работает розетка" is
# a fault description, not a request to exclude electrical work.
EXCLUDED_CLAUSE = re.compile(r"\bне\s+(?:нужн[а-я]*|надо|требу[а-я]*|планиру[а-я]*|хоч[а-я]*)\b")


def meaningful_words(description: str) -> list[str]:
    clauses = re.split(r"[,;.!?\n]+|\b(?:а также|но|а)\b", description.lower().replace("ё", "е"))
    words = []
    for clause in clauses:
        if EXCLUDED_CLAUSE.search(clause):
            continue
        words.extend(re.findall(r"[а-яa-z]+", clause))
    return words


def analyze(description: str) -> dict:
    words = meaningful_words(description)
    cleaning = any(
        word.startswith(CLEANING_INTENT) and
        not (i + 1 < len(words) and words[i+1].startswith(REPAIR_TARGET))
        for i, word in enumerate(words)
    )
    scores: dict[str, int] = {}
    evidence: dict[str, set[str]] = {}
    categories: dict[str, int] = {}
    for code, (skill, prefixes) in TERMS.items():
        if skill == "cleaning" and not cleaning:
            continue
        hits: dict[str, str] = {}
        for word in words:
            roots = [root for root in prefixes if word.startswith(root)]
            if roots:
                root = max(roots, key=len)
                hits.setdefault(root, word)
        if not hits:
            continue
        scores[code] = sum(1 if root in CONTEXT else 3 for root in hits)
        evidence[code] = set(hits.values())
        # Specialties may share context; do not inflate category votes.
        categories[skill] = max(categories.get(skill, 0), scores[code])

    ordered = sorted(categories, key=lambda skill: (-categories[skill], skill))
    all_evidence = sorted({word for hits in evidence.values() for word in hits})[:12]
    # Two independent strong categories require a human decision (or separate
    # orders), not an arbitrary tie-break or compulsory specialization.
    if not ordered or (len(ordered) > 1 and
            (categories[ordered[0]] == categories[ordered[1]] or categories[ordered[1]] >= 3)):
        return {"skill": "", "competency": "", "evidence": all_evidence, "ambiguous": True}
    skill = ordered[0]
    codes = sorted((code for code in scores if TERMS[code][0] == skill),
                   key=lambda code: (-scores[code], code))
    first = codes[0]
    competency = first if scores[first] >= 3 and (len(codes) == 1 or scores[first] > scores[codes[1]]) else ""
    return {"skill": skill, "competency": competency,
            "evidence": sorted({word for code in codes for word in evidence[code]})[:12],
            "ambiguous": len(ordered) > 1 or not competency}
