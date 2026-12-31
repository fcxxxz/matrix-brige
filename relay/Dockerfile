FROM python:3.11-slim
WORKDIR /app
COPY requirements.txt .
RUN pip install --no-cache-dir -r requirements.txt
COPY onebot_relay.py .
CMD ["python", "-Bu", "onebot_relay.py"]
