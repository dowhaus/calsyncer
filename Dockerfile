FROM golang:1.27-alpine AS builder

ARG VERSION=dev

WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath \
    -ldflags "-s -w -X github.com/dowhaus/apprun.Version=${VERSION}" \
    -o /calsyncer ./cmd/calsyncer

FROM alpine:3.21

RUN apk add --no-cache ca-certificates tzdata

COPY --from=builder /calsyncer /usr/local/bin/calsyncer

ENTRYPOINT ["calsyncer"]
