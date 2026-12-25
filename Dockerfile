FROM golang:1.25-alpine AS build

WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 go build -trimpath -o /out/ ./cmd/api ./cmd/loadgen ./cmd/seed

FROM alpine:3.21

RUN addgroup -S -g 10001 app && adduser -S -D -H -u 10001 -G app app

COPY --from=build /out/ /usr/local/bin/

USER 10001:10001

EXPOSE 8080

ENTRYPOINT ["api"]
