FROM node:24-alpine@sha256:deb5d6677935319519001805859a80efb24b45a7e9e291f574809f3b938eba6f AS ui
WORKDIR /console
COPY frontend/package*.json ./
RUN npm ci --ignore-scripts --no-audit
COPY frontend ./
RUN npm run build

FROM golang:1.27.5-alpine@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download && go mod verify
COPY cmd ./cmd
COPY internal ./internal
COPY migrations ./migrations
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/ ./cmd/...

FROM scratch AS base
COPY --from=builder /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
USER 65532:65532
FROM base AS demo
COPY --from=builder /out/demo /demo
ENTRYPOINT ["/demo"]

FROM base AS sample
COPY --from=builder /out/sample /sample
ENTRYPOINT ["/sample"]

FROM base AS gateway
COPY --from=builder /out/gateway /out/migrate /
COPY api /api
COPY --from=ui /console/dist /frontend/dist
ENTRYPOINT ["/gateway"]
