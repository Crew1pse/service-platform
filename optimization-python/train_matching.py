"""Offline logistic-regression training from the admin's anonymized export.

A held-out chronological period is required. The output is a candidate model,
not automatically deployed. Uses the same feature transformation as inference.
"""
import argparse
import hashlib
import json
from pathlib import Path

from matching import FEATURE_NAMES, Features, sigmoid


def fit(rows, epochs=350, rate=0.15, regularization=0.03):
    weights = [0.0] * len(FEATURE_NAMES)
    bias = 0.0
    for _ in range(epochs):
        grad = [0.0] * len(weights)
        intercept_grad = 0.0
        for x, y in rows:
            error = sigmoid(bias + sum(a*b for a, b in zip(weights, x))) - y
            intercept_grad += error
            for j, value in enumerate(x):
                grad[j] += error * value
        bias -= rate * intercept_grad / len(rows)
        weights = [w-rate*(g/len(rows)+regularization*w) for w,g in zip(weights,grad)]
    return weights, bias


def brier(predictions, labels):
    return sum((p-y)**2 for p,y in zip(predictions,labels))/len(labels)


def train(export):
    if export.get("schema_version") != 1:
        raise ValueError("Unknown training schema")
    samples = sorted(export["samples"], key=lambda row: row["observed_at"])
    if len(samples) < 80:
        raise ValueError("Need at least 80 fully observed offers (real data)")
    rows = []
    for item in samples:
        factors = Features(**item["features"]).factors()
        rows.append(([factors[name]/100 for name in FEATURE_NAMES], int(item["completed"])))
    split = int(len(rows)*0.8)
    train_rows, validation = rows[:split], rows[split:]
    for subset, minimum in ((train_rows, 10), (validation, 3)):
        positives = sum(y for _,y in subset)
        if min(positives, len(subset)-positives) < minimum:
            raise ValueError("Both classes need sufficient observations in each chronological split")
    weights, bias = fit(train_rows)
    prevalence = sum(y for _,y in train_rows)/len(train_rows)
    y = [label for _,label in validation]
    predictions = [sigmoid(bias + sum(a*b for a,b in zip(weights,x))) for x,_ in validation]
    report = {"training_count": len(train_rows), "validation_count": len(validation),
              "brier": brier(predictions,y), "constant_baseline_brier": brier([prevalence]*len(y),y)}
    if report["brier"] >= report["constant_baseline_brier"]:
        raise ValueError("Candidate model does not improve the held-out constant baseline")
    version = hashlib.sha256(json.dumps([weights,bias]).encode()).hexdigest()[:12]
    return {"schema_version":1,"version":version,"features":list(FEATURE_NAMES),
            "coefficients":weights,"intercept":bias,"validation":report}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("export", type=Path)
    parser.add_argument("output", type=Path)
    args = parser.parse_args()
    model = train(json.loads(args.export.read_text(encoding="utf-8")))
    args.output.write_text(json.dumps(model, indent=2), encoding="utf-8")
    print(json.dumps(model["validation"], indent=2))


if __name__ == "__main__":
    main()
