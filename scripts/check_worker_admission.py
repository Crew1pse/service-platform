"""Test real Redis scripts under a unique, disposable namespace (no flush)."""
import argparse
from concurrent.futures import ThreadPoolExecutor
from unittest.mock import Mock
from uuid import uuid4

import jobs


def main():
    namespace = "platform:test:solve:" + uuid4().hex + ":"
    registry = jobs.JobStore(jobs.store, namespace=namespace, broker_queue=namespace+"broker")
    redis = registry.redis

    def reserve(_):
        try:
            return registry.reserve(1, uuid4().hex, [[1]])["job_id"]
        except jobs.QueueFull:
            return None

    try:
        # A concurrent replay is one record, not another queue slot.
        key = uuid4().hex
        with ThreadPoolExecutor(max_workers=16) as pool:
            replays = list(pool.map(lambda _: registry.reserve(1, key, [[1]]), range(32)))
        job_id = replays[0]["job_id"]
        assert {job["job_id"] for job in replays} == {job_id}
        assert redis.zcard(registry.active) == 1
        assert registry.status(2, job_id) is None
        try:
            registry.reserve(1, key, [[2]])
        except jobs.RequestConflict:
            pass
        else:
            raise AssertionError("Changed payload accepted")
        # A producer may fail after reservation. Retry is scheduled in Redis,
        # not left in that process's memory.
        task = Mock()
        task.apply_async.side_effect = TimeoutError
        registry.publish_due(task)
        task.apply_async.assert_called_once()
        registry.publish_due(task)
        task.apply_async.assert_called_once()
        now = redis.time()[0]
        redis.zadd(registry.due, {job_id: now - 1})
        task.apply_async.side_effect = None
        registry.publish_due(task)
        assert task.apply_async.call_count == 2

        assert registry.begin(job_id, "old") == [[1]]
        assert registry.begin(job_id, "duplicate") is None
        # Simulate lease expiry in this synthetic namespace only.
        redis.hset(registry.job_key(job_id), "lease_until", now - 1)
        assert registry.begin(job_id, "new") == [[1]]
        assert not registry.finish(job_id, "old", {"total_cost": 99})
        assert registry.finish(job_id, "new", {"total_cost": 1})
        assert redis.zcard(registry.active) == 0
        assert registry.status(1, job_id)["result"] == {"total_cost": 1}
        assert registry.reserve(1, key, [[1]])["status"] == "completed"
        assert registry.begin(job_id, "late") is None

        # A global broker-depth guard avoids indefinitely accepting new work
        # when stale Celery messages accumulate and workers are offline.
        redis.rpush(registry.broker_queue, *["synthetic"] * jobs.MAX_BROKER_DEPTH)
        try:
            registry.reserve(1, uuid4().hex, [[1]])
        except jobs.QueueFull:
            pass
        else:
            raise AssertionError("Broker backlog accepted")
        redis.delete(registry.broker_queue)
        with ThreadPoolExecutor(max_workers=16) as pool:
            ids = [job for job in pool.map(reserve, range(80)) if job]
        assert len(ids) == jobs.MAX_ACTIVE
        assert redis.zcard(registry.active) == jobs.MAX_ACTIVE
        # Deadline frees the reservation; a late completion cannot win.
        expired = ids[0]
        assert registry.begin(expired, "late") == [[1]]
        redis.hset(registry.job_key(expired), "deadline", redis.time()[0]-1)
        assert registry.status(1, expired)["status"] == "expired"
        assert not registry.finish(expired, "late", {"total_cost": 2})
        assert reserve(0)
        print("PASS: concurrent idempotency, owner isolation, publication recovery, fencing, expiration, broker and capacity bounds")
    finally:
        keys = list(redis.scan_iter(match=namespace+"*"))
        if keys:
            redis.delete(*keys)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--confirm-disposable", action="store_true", required=True)
    main()
