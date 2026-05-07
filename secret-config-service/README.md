# 🔐 Secret Config Service (SCS)

Enterprise-grade secret / config / token / API key management service written in **Rust**.

## Architecture

```
┌──────────────────────────────────────────────────────────────┐
│                    REST API (Axum + Tower)                    │
│  JWT Auth · RBAC · Rate limiting · Compression · CORS        │
├───────────────┬───────────────────┬──────────────────────────┤
│  AuthEngine   │   AuditLogger     │      SecretVault         │
│  JWT HS512    │  Hash-chained     │  CRUD + versioning       │
│  RBAC roles   │  tamper-evident   │  namespace isolation     │
│  IP allowlist │  append-only      │  soft-delete             │
├───────────────┴───────────────────┴──────────────────────────┤
│                     CryptoEngine                             │
│  Argon2id KEK derivation (per-namespace salts)               │
│  AES-256-GCM   → wrap/unwrap DEK (Key Envelope)              │
│  ChaCha20-Poly1305 → encrypt secret payload                  │
│  HMAC-SHA256   → tamper detection (AAD binding)              │
├───────────────────────────────────────────────────────────────┤
│                  SQLite (WAL mode)                            │
│  namespaces · secrets · secret_versions · audit_log          │
└───────────────────────────────────────────────────────────────┘
```

## Security Model

| Layer | Mechanism |
|-------|-----------|
| Key derivation | Argon2id (64 MiB, 3 iter, 4-lane) — unique salt per namespace |
| Key envelope | AES-256-GCM wraps DEK with KEK — DEK is per-secret |
| Payload encryption | ChaCha20-Poly1305 with AAD = `namespace:name` |
| Integrity | HMAC-SHA256 over all sealed fields |
| Copy-paste attack prevention | AAD binds ciphertext to exact namespace+name |
| Memory safety | `zeroize` + `ZeroizeOnDrop` on all key material |
| Auth | JWT HS-512, token revocation, IP allowlist |
| Audit | SHA-256 hash-chained log — cryptographically verifiable |
| Timing attacks | Constant-time comparison for HMAC and passwords |

## Quick Start

```bash
# 1. Generate secrets
export MASTER_PASSWORD=$(openssl rand -base64 48)
export JWT_SECRET_HEX=$(openssl rand -hex 32)
export BOOTSTRAP_ADMIN_PASSWORD="changeme123"

# 2. Run
cargo run --release

# 3. Login
TOKEN=$(curl -s -X POST http://localhost:8080/auth/login \
  -H 'Content-Type: application/json' \
  -d '{"username":"admin","password":"changeme123"}' | jq -r .token)

# 4. Create namespace
curl -X POST http://localhost:8080/v1/namespaces \
  -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"name":"production","description":"Production secrets"}'

# 5. Store a secret
curl -X POST http://localhost:8080/v1/production/secrets \
  -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{
    "name":        "DATABASE_URL",
    "value":       "postgresql://user:pass@db:5432/myapp",
    "description": "Main database connection string",
    "secret_type": "database_url",
    "tags":        ["infra","db"]
  }'

# 6. Read a secret
curl http://localhost:8080/v1/production/secrets/DATABASE_URL \
  -H "Authorization: Bearer $TOKEN"
```

## API Reference

### Auth
| Method | Path | Description |
|--------|------|-------------|
| POST | `/auth/login` | Password login → JWT |
| POST | `/auth/login/apikey` | API key login → JWT |
| POST | `/auth/logout` | Revoke current token |
| GET  | `/auth/whoami` | Current principal info |

### Namespaces
| Method | Path | Description |
|--------|------|-------------|
| GET  | `/v1/namespaces` | List all namespaces |
| POST | `/v1/namespaces` | Create namespace |

### Secrets
| Method | Path | Description |
|--------|------|-------------|
| GET    | `/v1/:ns/secrets` | List secrets (metadata only) |
| POST   | `/v1/:ns/secrets` | Create secret |
| GET    | `/v1/:ns/secrets/:name` | Get secret value |
| PUT    | `/v1/:ns/secrets/:name` | Update (creates new version) |
| DELETE | `/v1/:ns/secrets/:name` | Soft-delete |
| GET    | `/v1/:ns/secrets/:name/versions` | List version history |
| GET    | `/v1/:ns/secrets/:name/versions/:v` | Get specific version |
| POST   | `/v1/:ns/secrets/batch` | Batch get multiple secrets |

### Audit
| Method | Path | Description |
|--------|------|-------------|
| GET | `/v1/audit` | Query audit log |
| GET | `/v1/audit/verify` | Verify chain integrity |

### Health
| Method | Path | Description |
|--------|------|-------------|
| GET | `/health` | Liveness probe |
| GET | `/readiness` | Readiness probe |

## Environment Variables

| Variable | Required | Default | Description |
|----------|----------|---------|-------------|
| `MASTER_PASSWORD` | ✅ | — | KEK derivation password |
| `JWT_SECRET_HEX` | ✅ | — | 32 bytes as hex |
| `DATABASE_URL` | | `sqlite://./scs.db` | SQLite path |
| `BIND_ADDR` | | `0.0.0.0:8080` | Listen address |
| `KEK_ID` | | `kek-v1` | Current KEK version |
| `TOKEN_TTL_SECS` | | `3600` | JWT lifetime |
| `BOOTSTRAP_ADMIN_PASSWORD` | | — | First-run admin password |

## RBAC Roles

| Role | Permissions |
|------|------------|
| `admin` | Everything |
| `operator` | Read + Write + List + Audit |
| `developer` | Read + List |
| `read_only` | Read + List |
| `service_account` | Read + List |
| `custom` | Any combination |

## Key Rotation

To rotate the KEK:
1. Set `KEK_ID=kek-v2` and new `MASTER_PASSWORD` in env
2. Call `POST /v1/admin/rotate-keys` (not yet implemented — extend `api/handlers.rs`)
3. Service re-encrypts all DEKs with new KEK in the background
4. Old KEK password can be retired

## File Structure

```
src/
├── main.rs              ← Server bootstrap, routing, middleware
├── config/mod.rs        ← Env-based config loader
├── crypto/engine.rs     ← 🔑 CORE: KEK/DEK, seal/unseal, Argon2id
├── storage/vault.rs     ← 🗄️  CORE: Secret CRUD, versioning, namespaces
├── auth/engine.rs       ← 🛡️  CORE: JWT, RBAC, service accounts
├── audit/logger.rs      ← 📋 CORE: Hash-chained tamper-evident audit log
├── api/handlers.rs      ← 🌐 CORE: HTTP handlers for all endpoints
└── models/mod.rs        ← Shared domain model re-exports
```

## Production Checklist

- [ ] Store `MASTER_PASSWORD` in HSM or KMS (AWS KMS, HashiCorp Vault, etc.)
- [ ] Use TLS termination (nginx / cloud LB in front)
- [ ] Move SQLite → PostgreSQL for HA (swap `sqlx` feature flags)
- [ ] Add Redis for token revocation blacklist (replace in-memory)
- [ ] Configure IP allowlists on service accounts
- [ ] Set up alerting on expiring secrets (`GET /v1/audit?action=secret_read`)
- [ ] Remove `BOOTSTRAP_ADMIN_PASSWORD` after first login
- [ ] Enable WAL mode checkpoint on a schedule
- [ ] Backup SQLite file (it's just a file — easy to snapshot)
