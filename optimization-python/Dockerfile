FROM python:3.12-slim
WORKDIR /app
COPY requirements.txt requirements.lock .
RUN pip install --no-cache-dir -r requirements.lock
COPY main.py jobs.py assignment.py matching.py route_plan.py crew_plan.py text_analysis.py train_matching.py .
COPY test_*.py ./
RUN python -m unittest discover -v && rm -f test_*.py
RUN useradd -m appuser
USER appuser
CMD ["uvicorn","main:app","--host","0.0.0.0","--port","8000"]
