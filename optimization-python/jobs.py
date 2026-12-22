"""Recoverable background solver. Redis is the authoritative job state.

Celery transports wake-up messages, not the result or job payload. A durable
record is created before publication. Duplicate messages are harmless; a
leased execution can publish its result only while it owns the lease.
Business order dispatch remains independent (PostgreSQL transactions).
"""
from hashlib import sha256
import json
import logging
import os
import re
from threading import Event, Thread
from time import monotonic
from uuid import NAMESPACE_URL, UUID, uuid4, uuid5

from celery import Celery
from redis import Redis
from redis.exceptions import RedisError

LOG = logging.getLogger(__name__)
BROKER_URL = os.getenv("REDIS_URL", "redis://localhost:6379/1")
RESULT_URL = os.getenv("CELERY_RESULT_URL", BROKER_URL)
QUEUE = "platform.solve.v2"
MAX_ACTIVE = 64
MAX_RETAINED = 4096
MAX_BROKER_DEPTH = 128
JOB_DEADLINE = 180
RESULT_TTL = 3600
EXECUTION_LEASE = 20
PUBLISH_INTERVAL = 20
MAX_PUBLICATIONS = 9
REQUEST_KEY = re.compile(r"[0-9a-f]{32}\Z")

celery = Celery("optimizer", broker=BROKER_URL, backend=RESULT_URL)
celery.conf.update(
    task_default_queue=QUEUE,
    task_default_priority=0,
    task_serializer="json",
    result_serializer="json",
    accept_content=["json"],
    result_accept_content=["json"],
    result_expires=RESULT_TTL,
    result_backend_transport_options={"retry_policy": {"timeout": 3.0}},
    broker_transport_options={"socket_connect_timeout": 1, "socket_timeout": 2, "visibility_timeout": 60},
    broker_connection_retry_on_startup=True,
    task_publish_retry=False,
    worker_prefetch_multiplier=1,
    worker_cancel_long_running_tasks_on_connection_loss=True,
    task_track_started=False,
    task_soft_time_limit=10,
    task_time_limit=15,
    task_acks_late=True,
    task_reject_on_worker_lost=True,
    task_acks_on_failure_or_timeout=True,
)
store = Redis.from_url(BROKER_URL, socket_connect_timeout=1, socket_timeout=2, decode_responses=True)

# Redis scripts use only server time and update all indices together. This
# implementation targets the single Redis instance used by the Compose stack.
RESERVE = """
local now = tonumber(redis.call('TIME')[1])
if redis.call('EXISTS', KEYS[3]) == 1 then
  if redis.call('HGET', KEYS[3], 'owner') ~= ARGV[1]
    or redis.call('HGET', KEYS[3], 'fingerprint') ~= ARGV[2] then return -1 end
  return 1
end
local expired = redis.call('ZRANGEBYSCORE', KEYS[1], '-inf', now)
for _, id in ipairs(expired) do redis.call('ZREM', KEYS[2], id) end
redis.call('ZREMRANGEBYSCORE', KEYS[1], '-inf', now)
redis.call('ZREMRANGEBYSCORE', KEYS[4], '-inf', now)
if redis.call('ZCARD', KEYS[1]) >= tonumber(ARGV[5])
  or redis.call('ZCARD', KEYS[4]) >= tonumber(ARGV[6])
  or redis.call('LLEN', KEYS[5]) >= tonumber(ARGV[7]) then return 0 end
local deadline = now + tonumber(ARGV[8])
local lifetime = tonumber(ARGV[8]) + tonumber(ARGV[9])
redis.call('HSET', KEYS[3], 'owner', ARGV[1], 'fingerprint', ARGV[2],
  'payload', ARGV[3], 'state', 'queued', 'deadline', deadline, 'publications', 0)
redis.call('EXPIRE', KEYS[3], lifetime)
redis.call('ZADD', KEYS[1], deadline, ARGV[4])
redis.call('ZADD', KEYS[2], now, ARGV[4])
redis.call('ZADD', KEYS[4], now+lifetime, ARGV[4])
for _, i in ipairs({1,2,4}) do redis.call('EXPIRE', KEYS[i], lifetime+60) end
return 1
"""

PUBLISH = """
local now = tonumber(redis.call('TIME')[1])
local due = tonumber(redis.call('ZSCORE', KEYS[2], ARGV[1]))
if not due or due > now then return 0 end
local state = redis.call('HGET', KEYS[3], 'state')
local deadline = tonumber(redis.call('HGET', KEYS[3], 'deadline') or '0')
if not state or state == 'completed' or state == 'failed' or state == 'expired' or deadline <= now then
  redis.call('ZREM', KEYS[1], ARGV[1])
  redis.call('ZREM', KEYS[2], ARGV[1])
  if state == 'queued' or state == 'running' then
    redis.call('HSET', KEYS[3], 'state', 'expired')
    redis.call('HDEL', KEYS[3], 'payload', 'lease', 'lease_until')
  end
  return 0
end
local lease_until = tonumber(redis.call('HGET', KEYS[3], 'lease_until') or '0')
if state == 'running' and lease_until > now then
  redis.call('ZADD', KEYS[2], lease_until, ARGV[1])
  return 0
end
if tonumber(redis.call('HGET', KEYS[3], 'publications')) >= tonumber(ARGV[2]) then
  redis.call('ZADD', KEYS[2], deadline, ARGV[1])
  return 0
end
-- Celery's configured priority-zero Redis list. This is a soft backlog
-- guard: concurrent publishers can claim different jobs before their sends.
if redis.call('LLEN', KEYS[4]) >= tonumber(ARGV[3]) then
  redis.call('ZADD', KEYS[2], math.min(deadline, now+5), ARGV[1])
  return 0
end
redis.call('HINCRBY', KEYS[3], 'publications', 1)
redis.call('HSET', KEYS[3], 'state', 'queued')
redis.call('HDEL', KEYS[3], 'lease', 'lease_until')
redis.call('ZADD', KEYS[2], math.min(deadline, now+tonumber(ARGV[4])), ARGV[1])
return deadline-now
"""

BEGIN = """
local now = tonumber(redis.call('TIME')[1])
local state = redis.call('HGET', KEYS[3], 'state')
local deadline = tonumber(redis.call('HGET', KEYS[3], 'deadline') or '0')
if not state or (state ~= 'queued' and state ~= 'running') or deadline <= now then return false end
if state == 'running' and tonumber(redis.call('HGET', KEYS[3], 'lease_until') or '0') > now then return false end
local until_at = math.min(deadline, now+tonumber(ARGV[3]))
redis.call('HSET', KEYS[3], 'state', 'running', 'lease', ARGV[2], 'lease_until', until_at)
redis.call('ZADD', KEYS[2], until_at, ARGV[1])
return redis.call('HGET', KEYS[3], 'payload')
"""

FINISH = """
local now = tonumber(redis.call('TIME')[1])
if redis.call('HGET', KEYS[3], 'state') ~= 'running'
  or redis.call('HGET', KEYS[3], 'lease') ~= ARGV[2]
  or tonumber(redis.call('HGET', KEYS[3], 'lease_until') or '0') <= now
  or tonumber(redis.call('HGET', KEYS[3], 'deadline') or '0') <= now then return 0 end
redis.call('HSET', KEYS[3], 'state', ARGV[3], 'result', ARGV[4])
redis.call('HDEL', KEYS[3], 'payload', 'lease', 'lease_until')
redis.call('ZREM', KEYS[1], ARGV[1])
redis.call('ZREM', KEYS[2], ARGV[1])
return 1
"""

READ = """
if redis.call('HGET', KEYS[3], 'owner') ~= ARGV[2] then return {} end
local state = redis.call('HGET', KEYS[3], 'state')
local now = tonumber(redis.call('TIME')[1])
local deadline = tonumber(redis.call('HGET', KEYS[3], 'deadline'))
if (state == 'queued' or state == 'running') and deadline <= now then
  state = 'expired'
  redis.call('HSET', KEYS[3], 'state', state)
  redis.call('HDEL', KEYS[3], 'payload', 'lease', 'lease_until')
  redis.call('ZREM', KEYS[1], ARGV[1])
  redis.call('ZREM', KEYS[2], ARGV[1])
end
return {state, redis.call('HGET', KEYS[3], 'result') or ''}
"""


class QueueFull(Exception):
    pass


class RequestConflict(Exception):
    pass


def validate_costs(costs):
    if not isinstance(costs, list) or not 1 <= len(costs) <= 50:
        raise ValueError("Need 1–50 rows")
    if not isinstance(costs[0], list):
        raise ValueError("Need a rectangular matrix")
    columns = len(costs[0])
    if not len(costs) <= columns <= 50 or any(
        not isinstance(row, list) or len(row) != columns or
        any(type(v) is not int or not 0 <= v <= 1000000 for v in row)
        for row in costs
    ):
        raise ValueError("Need rectangular nonnegative integer matrix, rows <= columns <= 50")


def valid_job_id(job_id):
    try:
        parsed = UUID(job_id)
        return parsed.version == 5 and str(parsed) == job_id
    except (ValueError, AttributeError, TypeError):
        return False


def job_identity(owner, request_key):
    if type(owner) is not int or owner < 1 or not isinstance(request_key, str) or not REQUEST_KEY.fullmatch(request_key):
        raise ValueError("Invalid owner or request key")
    return str(uuid5(NAMESPACE_URL, f"platform.solve.v2:{owner}:{request_key}"))


class JobStore:
    def __init__(self, redis, namespace="platform:solve:v2:", broker_queue=QUEUE):
        self.redis = redis
        self.namespace = namespace
        self.active = namespace + "active"
        self.due = namespace + "due"
        self.retained = namespace + "retained"
        self.broker_queue = broker_queue

    def job_key(self, job_id):
        return self.namespace + "job:" + job_id

    def keys(self, job_id):
        return self.active, self.due, self.job_key(job_id)

    def reserve(self, owner, request_key, costs):
        validate_costs(costs)
        job_id = job_identity(owner, request_key)
        payload = json.dumps(costs, separators=(",", ":"))
        fingerprint = sha256(payload.encode("ascii")).hexdigest()
        result = self.redis.eval(RESERVE, 5, *self.keys(job_id), self.retained, self.broker_queue,
                                 owner, fingerprint, payload, job_id, MAX_ACTIVE, MAX_RETAINED,
                                 MAX_BROKER_DEPTH, JOB_DEADLINE, RESULT_TTL)
        if result == -1:
            raise RequestConflict()
        if result != 1:
            raise QueueFull()
        response = self.status(owner, job_id)
        if response is None:
            raise RedisError("Reserved job state unavailable")
        return response

    def status(self, owner, job_id):
        if not valid_job_id(job_id) or type(owner) is not int or owner < 1:
            return None
        row = self.redis.eval(READ, 3, *self.keys(job_id), job_id, owner)
        if not row:
            return None
        state, result = row
        response = {"job_id": job_id, "status": state}
        if state == "completed":
            response["result"] = json.loads(result)
        return response

    def publish_due(self, task, batch=16):
        now = int(self.redis.time()[0])
        candidates = self.redis.zrangebyscore(self.due, "-inf", now, start=0, num=batch)
        for job_id in candidates:
            remaining = self.redis.eval(PUBLISH, 4, *self.keys(job_id), self.broker_queue,
                                        job_id, MAX_PUBLICATIONS, MAX_BROKER_DEPTH, PUBLISH_INTERVAL)
            if remaining <= 0:
                continue
            try:
                # A message can be delivered twice after an uncertain publish;
                # it carries only the durable job ID and cannot bypass BEGIN.
                task.apply_async(args=[job_id], queue=QUEUE, expires=remaining, retry=False)
            except Exception:
                LOG.warning("Background publication not confirmed; scheduled retry remains")

    def begin(self, job_id, lease):
        if not valid_job_id(job_id):
            return None
        payload = self.redis.eval(BEGIN, 3, *self.keys(job_id), job_id, lease, EXECUTION_LEASE)
        return json.loads(payload) if payload else None

    def finish(self, job_id, lease, result=None):
        state = "completed" if result is not None else "failed"
        data = json.dumps(result, separators=(",", ":"), allow_nan=False) if result is not None else ""
        return self.redis.eval(FINISH, 3, *self.keys(job_id), job_id, lease, state, data) == 1

    def execute(self, job_id, solve):
        lease = uuid4().hex
        costs = self.begin(job_id, lease)
        if costs is None:
            return False
        try:
            result = solve(costs)
        except Exception:
            LOG.warning("Background solver failed")
            self.finish(job_id, lease)
            return False
        return self.finish(job_id, lease, result)


job_store = JobStore(store)


class JobPublisher:
    def __init__(self, jobs, task):
        self.jobs, self.task = jobs, task
        self.stop_event = Event()
        self.thread = Thread(target=self.run, name="solve-publisher", daemon=True)
        self.last_tick = 0.0

    def start(self):
        self.thread.start()

    def stop(self):
        self.stop_event.set()
        self.thread.join(timeout=3)

    def run(self):
        while not self.stop_event.is_set():
            try:
                self.jobs.publish_due(self.task)
                self.last_tick = monotonic()
                delay = 1
            except RedisError:
                LOG.warning("Background publication store unavailable")
                delay = 3
            except Exception:
                LOG.exception("Background publication loop failed")
                delay = 3
            self.stop_event.wait(delay)

    def ready(self):
        return self.thread.is_alive() and self.last_tick > 0 and monotonic() - self.last_tick < 15
