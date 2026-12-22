"""Exact assignment of distinct masters to ordered positions of one crew.

For a fixed start, a master's compatible positions form a bitmask. Keep the
best k eligible masters per mask: at most k-1 others can occupy positions, so
a worse master of that mask is never necessary. A subset DP then assigns one
distinct worker to each position. The optimum can only improve at an interval
left endpoint. The search is exact over the supplied shortlist.
"""
from collections import defaultdict
from dataclasses import dataclass

SKILLS = frozenset({"general", "plumbing", "electrical", "cleaning"})


@dataclass(frozen=True)
class CrewCandidate:
    provider_id: int
    worker_id: int
    earliest: int
    latest: int
    rating: int
    eta_minutes: int
    skills: tuple[str, ...] = ()
    reserved_minutes: int = 0
    windows: tuple[dict, ...] = ()

    @property
    def intervals(self):
        return [(w["earliest"], w["latest"]) for w in self.windows] if self.windows else [(self.earliest, self.latest)]

    def available_at(self, start: int) -> bool:
        return any(lo <= start <= hi for lo, hi in self.intervals)

    @property
    def score(self) -> int:
        return 2 * self.rating - self.eta_minutes - self.reserved_minutes // 10


def _assign_at(size: int, candidates: list[tuple[CrewCandidate, int]]):
    """Return maximum score and ordered worker IDs, or None."""
    full = (1 << size) - 1
    counts = defaultdict(int)
    # A worker is visited once. Processing masks descending prevents assigning
    # the current worker twice in the same DP iteration.
    dp: list[tuple[int, tuple[int, ...]] | None] = [None] * (full + 1)
    dp[0] = (0, (0,) * size)
    for worker, compatible in candidates:
        if counts[compatible] >= size:
            continue
        counts[compatible] += 1
        for used in range(full - 1, -1, -1):
            current = dp[used]
            if current is None:
                continue
            available = compatible & ~used
            while available:
                bit = available & -available
                available ^= bit
                pos = bit.bit_length() - 1
                ids = current[1][:pos] + (worker.worker_id,) + current[1][pos+1:]
                update = (current[0] + worker.score, ids)
                before = dp[used | bit]
                if before is None or (-update[0], update[1]) < (-before[0], before[1]):
                    dp[used | bit] = update
    return dp[full]


def find_crew(size: int, candidates: list[CrewCandidate], requirements: list[str] | None = None) -> dict | None:
    if not 2 <= size <= 4 or len(candidates) > 500:
        raise ValueError("Invalid crew size or shortlist")
    if requirements is not None and (len(requirements) != size or any(s not in SKILLS for s in requirements)):
        raise ValueError("Invalid position requirements")
    groups: dict[int, list[tuple[CrewCandidate, int]]] = defaultdict(list)
    seen = set()
    for c in candidates:
        key = (c.provider_id, c.worker_id)
        if (min(key) <= 0 or key in seen or not 0 < c.earliest <= c.latest
                or not 0 <= c.rating <= 100 or not 0 <= c.eta_minutes <= 1440
                or not 0 <= c.reserved_minutes <= 600
                or len(c.skills) > len(SKILLS) or any(s not in SKILLS for s in c.skills)
                or len(c.skills) != len(set(c.skills))):
            raise ValueError("Invalid crew candidate")
        intervals = c.intervals
        if (len(intervals) > 97 or any(not c.earliest <= lo <= hi <= c.latest for lo, hi in intervals)
                or any(right[0] <= left[1] for left, right in zip(intervals, intervals[1:]))):
            raise ValueError("Invalid crew windows")
        seen.add(key)
        mask = (1 << size) - 1 if requirements is None else sum(
            1 << i for i, skill in enumerate(requirements) if skill in c.skills)
        if mask:
            groups[c.provider_id].append((c, mask))
    best = None
    result = None
    for provider, members in groups.items():
        ranked = sorted(members, key=lambda pair: (-pair[0].score, pair[0].worker_id))
        # Sweep left and right endpoints; a member is present at most once in
        # the ranked active set even with many disjoint windows.
        events = defaultdict(list)
        starts = set()
        for index, (member, _) in enumerate(ranked):
            for lo, hi in member.intervals:
                events[lo].append((index, True))
                events[hi + 1].append((index, False))
                starts.add(lo)
        active = set()
        for start, changes in sorted(events.items()):
            # Adjacent inclusive windows are legal; process closing before opening.
            for index, add in sorted(changes, key=lambda event: event[1]):
                if add:
                    active.add(index)
                else:
                    active.discard(index)
            if start not in starts or len(active) < size:
                continue
            assigned = _assign_at(size, [ranked[i] for i in sorted(active)])
            if assigned is None:
                continue
            score, ids = assigned
            key = (-score, start, provider, ids)
            if best is None or key < best:
                best = key
                result = {"provider_id": provider, "worker_ids": list(ids),
                          "start": start, "score": score}
    return result
