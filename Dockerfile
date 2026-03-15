FROM golang:1.22-bullseye AS builder
WORKDIR /app
COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
COPY config.yaml ./
RUN CGO_ENABLED=0 GOOS=linux go build -o vesseltracker .

FROM debian:bullseye-slim
RUN apt-get update && apt-get install -y \
    chromium \
    ca-certificates \
    --no-install-recommends \
    && rm -rf /var/lib/apt/lists/*

ENV CHROME_BIN=/usr/bin/chromium

WORKDIR /app
COPY --from=builder /app/vesseltracker .
COPY config.yaml .

CMD ["./vesseltracker"]
