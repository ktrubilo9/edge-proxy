FROM golang:1.25-alpine AS build
WORKDIR /app

COPY go.mod go.sum ./configs/config.json ./
RUN go mod download

COPY . .

RUN go build -o reverse-proxy ./cmd/reverse-proxy

FROM alpine:3.20
WORKDIR /app

COPY --from=build /app/reverse-proxy .
COPY --from=build /app/config.json .

# Saving the configuration creates a file next to it, so the user must be able to
# write to the directory. A new volume mounted at /config takes over its owner.
RUN mkdir /config && chown 10001:10001 /app /config

EXPOSE 8080 50051 9091
USER 10001:10001
CMD ["./reverse-proxy"]
