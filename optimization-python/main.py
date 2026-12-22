import os
from contextlib import asynccontextmanager
from threading import BoundedSemaphore
from jobs import celery, job_store, JobPublisher, QueueFull, RequestConflict, validate_costs
from redis.exceptions import RedisError
from kombu.exceptions import OperationalError
from fastapi import Depends, FastAPI, HTTPException
from pydantic import BaseModel, Field, StrictInt
from ortools.sat.python import cp_model
@asynccontextmanager
async def lifespan(app):
    publisher = JobPublisher(job_store, solve_task)
    app.state.publisher = publisher
    publisher.start()
    try:
        yield
    finally:
        publisher.stop()


app = FastAPI(title="Optimization service", lifespan=lifespan)

@app.get("/internal/worker-health")
def worker_health():
    # A broker connection alone is not proof that a Celery worker responds.
    try:
        with celery.connection_for_read(connect_timeout=1) as conn:
            conn.ensure_connection(max_retries=0)
            workers = celery.control.ping(timeout=1, connection=conn)
    except Exception as exc:
        raise HTTPException(503, "Broker or worker unavailable") from exc
    if not workers:
        raise HTTPException(503, "No responding worker")
    return {"status": "ok", "workers": len(workers)}


def read_optimizer_capacity():
    value = int(os.getenv("OPTIMIZER_CONCURRENCY", "4"))
    if not 1 <= value <= 32:
        raise ValueError("OPTIMIZER_CONCURRENCY must be between 1 and 32")
    return value


# OR-Tools itself uses multiple threads. Bound the total number of concurrent
# HTTP solves independently of the web server's general thread pool.
optimization_capacity = BoundedSemaphore(read_optimizer_capacity())


def optimization_slot():
    if not optimization_capacity.acquire(blocking=False):
        raise HTTPException(503, "Optimizer busy", headers={"Retry-After": "1"})
    try:
        yield
    finally:
        optimization_capacity.release()


class Matrix(BaseModel):
    costs: list[list[StrictInt]] = Field(min_length=1, max_length=50)
@app.get('/health')
def health():
    return {'status': 'ok'}
def solve(costs):
    validate_costs(costs)
    n, m = len(costs), len(costs[0])
    model = cp_model.CpModel()
    x = {(i,j): model.NewBoolVar(f'x_{i}_{j}') for i in range(n) for j in range(m)}
    for i in range(n): model.AddExactlyOne(x[i,j] for j in range(m))
    for j in range(m): model.AddAtMostOne(x[i,j] for i in range(n))
    model.Minimize(sum(costs[i][j]*x[i,j] for i in range(n) for j in range(m)))
    solver = cp_model.CpSolver()
    solver.parameters.max_time_in_seconds = 3
    solver.parameters.num_search_workers = 2
    status = solver.Solve(model)
    if status not in (cp_model.OPTIMAL, cp_model.FEASIBLE): return {'status': solver.StatusName(status), 'assignments': []}
    return {'status': solver.StatusName(status), 'total_cost': solver.ObjectiveValue(), 'assignments': [{'order_index':i,'executor_index':j} for i in range(n) for j in range(m) if solver.Value(x[i,j])]}
@celery.task(name="optimizer.solve.v2", ignore_result=True)
def solve_task(job_id):
    return job_store.execute(job_id, solve)


class JobRequest(Matrix):
    owner_id: StrictInt = Field(gt=0)
    request_key: str = Field(pattern=r"^[0-9a-f]{32}$")


@app.post("/internal/jobs/solve", status_code=202)
def start_solve(data: JobRequest):
    try:
        return job_store.reserve(data.owner_id, data.request_key, data.costs)
    except ValueError as exc:
        raise HTTPException(422, str(exc)) from exc
    except RequestConflict as exc:
        raise HTTPException(409, "Request key already used for a different matrix") from exc
    except QueueFull as exc:
        raise HTTPException(503, "Background queue is full", headers={"Retry-After": "5"}) from exc
    except (RedisError, OperationalError, TimeoutError) as exc:
        raise HTTPException(503, "Background queue is unavailable") from exc


@app.get("/internal/jobs/solve/{job_id}")
def read_solve(job_id: str, owner_id: int):
    try:
        result = job_store.status(owner_id, job_id)
    except (RedisError, OperationalError, TimeoutError) as exc:
        raise HTTPException(503, "Background results are unavailable") from exc
    if result is None:
        raise HTTPException(404, "Unknown or expired job")
    return result


@app.get("/internal/jobs/health")
def job_health():
    publisher = getattr(app.state, "publisher", None)
    if not publisher or not publisher.ready():
        raise HTTPException(503, "Background publisher unavailable")
    return {"status": "ok"}


@app.post('/internal/optimize', dependencies=[Depends(optimization_slot)])
def optimize(data: Matrix):
    try: return solve(data.costs)
    except ValueError as exc: raise HTTPException(422, str(exc)) from exc

from assignment import Candidate, assign

class CandidateInput(BaseModel):
    order_id: int
    executor_id: int
    eta_minutes: int
    rating: int
    load: int
    cost_points: int
    eligible: bool = True

class AssignmentInput(BaseModel):
    order_ids: list[int] = Field(min_length=1, max_length=200)
    candidates: list[CandidateInput] = Field(max_length=10000)
    weights: list[int] = Field(default_factory=lambda: [40, 20, 25, 15], min_length=4, max_length=4)

@app.post('/internal/assignment', dependencies=[Depends(optimization_slot)])
def optimize_assignment(data: AssignmentInput):
    try:
        return assign(data.order_ids, [Candidate(**c.model_dump()) for c in data.candidates], data.weights)
    except ValueError as exc:
        raise HTTPException(422, str(exc)) from exc

from matching import load_model, match
from text_analysis import analyze

# Loading is explicit. No synthetic or unreviewed model is activated by default.
MATCH_MODEL = load_model(os.getenv("MATCH_MODEL_PATH", ""))


class MatchingFeatures(BaseModel):
    qualification: int
    eta_minutes: int
    rating: int
    experience: int
    recent_jobs: int
    successful: int
    decided: int
    on_time: int
    arrivals: int
    reserved_minutes: int | None = Field(default=None, ge=0, le=600)


class MatchingCandidate(BaseModel):
    order_id: int = Field(gt=0)
    executor_id: int = Field(gt=0)
    features: MatchingFeatures


class MatchingInput(BaseModel):
    order_ids: list[int] = Field(min_length=1, max_length=50)
    candidates: list[MatchingCandidate] = Field(max_length=2500)


class DescriptionInput(BaseModel):
    description: str = Field(min_length=1, max_length=1500)


@app.post("/internal/analyze")
def analyze_order(data: DescriptionInput):
    return analyze(data.description)


@app.post("/internal/matching", dependencies=[Depends(optimization_slot)])
def match_workers(data: MatchingInput):
    try:
        return match(data.order_ids, [candidate.model_dump() for candidate in data.candidates], MATCH_MODEL)
    except ValueError as exc:
        raise HTTPException(422, str(exc)) from exc


from route_plan import schedule


class StartWindow(BaseModel):
    earliest: int = Field(gt=0)
    latest: int = Field(gt=0)


class RouteCandidate(MatchingCandidate):
    provider_id: int = Field(default=0, ge=0)
    earliest: int = Field(gt=0)
    latest: int = Field(gt=0)
    duration: int = Field(ge=15, le=480)
    windows: list[StartWindow] = Field(default_factory=list, max_length=97)


class RouteInput(BaseModel):
    order_ids: list[int] = Field(min_length=1, max_length=25)
    candidates: list[RouteCandidate] = Field(max_length=750)
    travel_minutes: list[list[int | None]] = Field(min_length=1, max_length=25)


@app.post("/internal/route-plan", dependencies=[Depends(optimization_slot)])
def plan_route(data: RouteInput):
    try:
        return schedule(data.order_ids, [candidate.model_dump() for candidate in data.candidates],
                        data.travel_minutes, MATCH_MODEL)
    except ValueError as exc:
        raise HTTPException(422, str(exc)) from exc


from crew_plan import CrewCandidate, find_crew


class CrewCandidateInput(BaseModel):
    provider_id: int = Field(gt=0)
    worker_id: int = Field(gt=0)
    earliest: int = Field(gt=0)
    latest: int = Field(gt=0)
    rating: int = Field(ge=0, le=100)
    eta_minutes: int = Field(ge=0, le=1440)
    reserved_minutes: int = Field(default=0, ge=0, le=600)
    skills: list[str] = Field(default_factory=list, max_length=4)
    windows: list[StartWindow] = Field(default_factory=list, max_length=97)


class CrewInput(BaseModel):
    size: int = Field(ge=2, le=4)
    requirements: list[str] | None = Field(default=None, min_length=2, max_length=4)
    candidates: list[CrewCandidateInput] = Field(max_length=500)


@app.post("/internal/crew-plan", dependencies=[Depends(optimization_slot)])
def plan_crew(data: CrewInput):
    try:
        return find_crew(data.size, [CrewCandidate(**c.model_dump()) for c in data.candidates], data.requirements)
    except ValueError as exc:
        raise HTTPException(422, str(exc)) from exc
