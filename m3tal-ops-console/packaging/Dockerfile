# Hardened multi-stage container build for optional containerized Ops Console deployment
FROM golang:1.23-alpine AS backend-builder
WORKDIR /build
COPY src/go.mod src/go.sum* ./
RUN go mod download || true
COPY src/ ./
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o /out/m3tal-ops-console .

FROM node:20-alpine AS ui-builder
WORKDIR /ui
COPY ui/package*.json ./
RUN npm ci --no-audit --no-fund || npm install --no-audit --no-fund
COPY ui/ ./
RUN npm run build

FROM alpine:3.20
RUN apk add --no-cache bubblewrap bash ca-certificates tzdata \
    && addgroup -S -g 10001 m3tal \
    && adduser -S -u 10001 -G m3tal -h /var/lib/m3tal-ops -s /sbin/nologin m3tal \
    && mkdir -p /opt/m3tal-ops/bin /opt/m3tal-ops/ui/dist /opt/m3tal-ops/config /var/lib/m3tal-ops \
    && chown -R m3tal:m3tal /var/lib/m3tal-ops

WORKDIR /opt/m3tal-ops
COPY --from=backend-builder /out/m3tal-ops-console /opt/m3tal-ops/bin/m3tal-ops-console
COPY --from=ui-builder /ui/dist /opt/m3tal-ops/ui/dist
COPY config/ /opt/m3tal-ops/config/
COPY plugin.yaml /opt/m3tal-ops/plugin.yaml

USER 10001:10001
EXPOSE 7685

HEALTHCHECK --interval=30s --timeout=5s --start-period=5s --retries=3 \
  CMD ["/opt/m3tal-ops/bin/m3tal-ops-console", "--health-check"]

ENTRYPOINT ["/opt/m3tal-ops/bin/m3tal-ops-console"]
CMD ["--http-only"]
