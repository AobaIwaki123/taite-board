FROM golang:1.27.3-bookworm AS go-stage
FROM node:26-bookworm-slim AS node-stage

FROM python:3.12-slim-bookworm

RUN apt-get update \
    && apt-get install -y --no-install-recommends git ripgrep make ca-certificates libatomic1 \
    && rm -rf /var/lib/apt/lists/*

COPY --from=go-stage /usr/local/go /usr/local/go
COPY --from=node-stage /usr/local/bin/node /usr/local/bin/node
COPY --from=node-stage /usr/local/lib/node_modules /usr/local/lib/node_modules
RUN ln -s /usr/local/lib/node_modules/npm/bin/npm-cli.js /usr/local/bin/npm \
    && ln -s /usr/local/lib/node_modules/npm/bin/npx-cli.js /usr/local/bin/npx

ENV PATH="/usr/local/go/bin:${PATH}"
ENV PYTHONUNBUFFERED=1

WORKDIR /app
COPY requirements.txt .
RUN pip install --no-cache-dir -r requirements.txt

COPY main.py .

ENTRYPOINT ["python", "/app/main.py"]
