"""Read-only V30 forecast API smoke test on local demonstration installation."""
from smoke import Session


def main():
    client, worker, admin, guest = (Session() for _ in range(4))
    client.login("client@demo.local")
    worker.login("executor@demo.local")
    admin.login("admin@demo.local")
    service = next(s for s in client.call("/catalog") if s["skill"] == "plumbing")
    payload = {"service_id": service["id"], "competency": "leaks", "provider_preference": "any"}
    guest.call("/catalog/forecast", "POST", payload, 401)
    worker.call("/catalog/forecast", "POST", payload, 403)
    client.call("/catalog/forecast", "POST", {**payload, "competency": "lighting"}, 400)
    client.call("/catalog/forecast", "POST", {**payload, "provider_preference": "invalid"}, 400)
    result = client.call("/catalog/forecast", "POST", payload)
    assert result["status"] in {"available", "insufficient", "outside_limit"}, result
    assert "client_id" not in result and "orders" not in result
    if result["status"] == "available":
        assert result["samples"] >= 20
        assert result["lower_minutes"] <= result["median_minutes"] <= result["upper_minutes"]
        minutes = result["suggested_minutes"]
        assert 15 <= minutes <= 480
        quote = client.call("/catalog/quote", "POST", {"service_id": service["id"], "duration_minutes": minutes})
        if quote["revision"] == result["tariff_revision"]:
            assert quote["price_minor"] == result["price_suggested_minor"]
    elif result["status"] == "insufficient":
        assert "suggested_minutes" not in result and "samples" not in result
    worker.call("/admin/demand-forecast", expected=403)
    client.call("/admin/demand-forecast", expected=403)
    admin.call("/admin/demand-forecast?skill=invalid", expected=400)
    forecast = admin.call("/admin/demand-forecast?skill=plumbing")
    assert forecast["status"] in {"available", "insufficient"}
    if forecast["status"] == "available":
        assert len(forecast["days"]) == 7 and 4 <= forecast["weeks"] <= 8
    else:
        assert forecast["days"] == []
    print("PASS: forecast access, validation, truthful sparse response, quote consistency, admin demand")


if __name__ == "__main__":
    main()
