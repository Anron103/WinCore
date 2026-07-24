# syntax=docker/dockerfile:1
FROM golang:1.22-bookworm AS build
WORKDIR /src
COPY go.mod go.sum* ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -o /out/nexuscore ./cmd/nexuscore

FROM gcr.io/distroless/static-debian12
COPY --from=build /out/nexuscore /nexuscore
EXPOSE 8080
ENTRYPOINT ["/nexuscore"]
