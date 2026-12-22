FROM python:3.12-slim
RUN pip install --no-cache-dir 'psycopg[binary]==3.2.10'
WORKDIR /app
COPY projection.py /app/projection.py
CMD ["python", "-u", "/app/projection.py"]
