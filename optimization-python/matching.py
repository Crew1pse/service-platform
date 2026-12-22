"""Explainable matching policy. The score is a utility index, not a probability."""
from dataclasses import dataclass
from math import exp, isfinite
import json
from pathlib import Path
from typing import Optional

from assignment import Candidate, assign

LEGACY_WEIGHTS = {
    "qualification": 30,
    "travel": 25,
    "rating": 15,
    "experience": 10,
    "load": 10,
    "reliability": 5,
    "punctuality": 5,
}
# The optional offline model still consumes schema-v1 factors. Keep their
# transformation unchanged so existing model coefficients remain meaningful.
FEATURE_NAMES = tuple(LEGACY_WEIGHTS)
WEIGHTS = {
    "qualification": 30,
    "travel": 22,
    "rating": 12,
    "experience": 8,
    "load": 6,
    "availability": 10,
    "reliability": 7,
    "punctuality": 5,
}
POLICY_VERSION = "rules-v2"


@dataclass(frozen=True)
class Features:
    qualification: int
    eta_minutes: int
    rating: int
    experience: int
    recent_jobs: int
    successful: int
    decided: int
    on_time: int
    arrivals: int
    reserved_minutes: Optional[int] = None

    def factors(self) -> dict[str, int]:
        if not (0 <= self.qualification <= 100 and 0 <= self.eta_minutes <= 1440
                and 0 <= self.rating <= 100 and self.experience >= 0
                and self.recent_jobs >= 0 and 0 <= self.successful <= self.decided
                and 0 <= self.on_time <= self.arrivals
                and (self.reserved_minutes is None or 0 <= self.reserved_minutes <= 600)):
            raise ValueError("Invalid feature snapshot")
        # Neutral prior prevents a worker with one successful job from receiving
        # a perfect reliability/punctuality score.
        return {
            "qualification": self.qualification,
            "travel": max(0, 100 - round(self.eta_minutes * 100 / 120)),
            "rating": self.rating,
            "experience": min(100, 50 + self.experience * 5),
            "load": max(0, 100 - self.recent_jobs * 8),
            "reliability": round(100 * (self.successful + 4) / (self.decided + 5)),
            "punctuality": round(100 * (self.on_time + 4) / (self.arrivals + 5)),
        }

    def policy_factors(self) -> dict[str, int]:
        factors = self.factors()
        # Missing values are neutral for historical snapshots. Live candidates
        # carry booked minutes from both ordinary jobs and crew reservations.
        factors["availability"] = (50 if self.reserved_minutes is None else
                                   100 - round(self.reserved_minutes * 100 / 600))
        return factors


def sigmoid(value: float) -> float:
    return 1 / (1 + exp(-max(-60, min(60, value))))


@dataclass(frozen=True)
class Model:
    coefficients: tuple[float, ...]
    intercept: float
    version: str

    def probability(self, factors: dict[str, int]) -> float:
        return sigmoid(self.intercept + sum(
            coefficient * factors[name] / 100
            for coefficient, name in zip(self.coefficients, FEATURE_NAMES)
        ))


def load_model(path: str) -> Optional[Model]:
    if not path:
        return None
    data = json.loads(Path(path).read_text(encoding="utf-8"))
    coefs = tuple(float(v) for v in data["coefficients"])
    intercept = float(data["intercept"])
    if (data.get("schema_version") != 1
            or tuple(data["features"]) != FEATURE_NAMES
            or len(coefs) != len(FEATURE_NAMES)
            or not all(isfinite(x) and abs(x) <= 100 for x in (*coefs, intercept))
            or not isinstance(data.get("version"), str) or not data["version"]
            or len(data["version"]) > 64):
        raise ValueError("Incompatible matching model")
    return Model(coefs, intercept, data["version"])


def score(features: Features, model: Optional[Model] = None) -> tuple[int, dict[str, int]]:
    factors = features.policy_factors()
    rule_index = sum(weight * factors[name] for name, weight in WEIGHTS.items())
    # A model supplements the policy, never overrides the hard eligibility
    # checks carried out by the Go API. It is not trained online.
    if model is not None:
        rule_index = round(0.8 * rule_index + 0.2 * 10000 * model.probability(factors))
    return max(0, min(10000, rule_index)), factors


def match(order_ids: list[int], rows: list[dict], model: Optional[Model] = None) -> dict:
    scored = []
    candidates = []
    for row in rows:
        features = Features(**row["features"])
        index, factors = score(features, model)
        key = {"order_id": row["order_id"], "executor_id": row["executor_id"]}
        scored.append({**key, "score": index, "factors": factors})
        candidates.append(Candidate(**key, eta_minutes=features.eta_minutes, rating=features.rating,
                                    load=0, cost_points=10000-index))
    # Lexicographic objective in assignment.py: first maximize number of
    # assigned orders, then maximize total score. Each worker gets at most one.
    result = assign(order_ids, candidates, [0, 0, 0, 1])
    result["scores"] = scored
    result["policy_version"] = POLICY_VERSION if model is None else f"{POLICY_VERSION}+{model.version}"
    return result
