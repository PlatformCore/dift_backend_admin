# ── Builder ───────────────────────────────────────────────────────────────────
FROM rust:1.78-alpine AS builder
RUN apk add --no-cache musl-dev openssl-dev pkgconfig
WORKDIR /app
COPY Cargo.toml Cargo.lock* ./
COPY src ./src
RUN cargo build --release --locked

# ── Runtime ───────────────────────────────────────────────────────────────────
FROM alpine:3.19 AS runtime
RUN apk add --no-cache ca-certificates libgcc
RUN addgroup -g 1000 scs && adduser -u 1000 -G scs -s /bin/sh -D scs
WORKDIR /app
COPY --from=builder /app/target/release/scs-server /app/scs-server
RUN chown -R scs:scs /app
USER scs
EXPOSE 8080
ENTRYPOINT ["/app/scs-server"]
