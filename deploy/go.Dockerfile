# Builds one Go binary from cmd/$BIN. Build context: repository root.
#   docker build -f deploy/go.Dockerfile --build-arg BIN=api .
FROM golang:1.27-alpine AS build
ARG BIN
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
COPY gen ./gen
COPY sql ./sql
RUN test -n "$BIN" && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/app ./cmd/"$BIN"

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/app /app
USER nonroot:nonroot
ENTRYPOINT ["/app"]
