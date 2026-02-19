FROM golang:1.22-alpine AS builder

WORKDIR /app

COPY go.mod ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -o /bot ./main.go

FROM alpine:3.20

RUN adduser -D -g '' botuser
USER botuser
WORKDIR /home/botuser

COPY --from=builder /bot /usr/local/bin/bot

ENTRYPOINT ["/usr/local/bin/bot"]
