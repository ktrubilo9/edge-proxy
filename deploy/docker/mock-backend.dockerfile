FROM golang:1.25-alpine AS build
WORKDIR /app

COPY go.mod go.sum ./
RUN go mod download

COPY . .

RUN go build -o mock-backend ./cmd/mock-backend

FROM alpine:3.20
WORKDIR /app

COPY --from=build /app/mock-backend .

EXPOSE 3000
USER 10001:10001
CMD ["./mock-backend"]
