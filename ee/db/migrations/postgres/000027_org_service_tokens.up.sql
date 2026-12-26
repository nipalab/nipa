-- Organization service tokens: like project_service_tokens, but valid for
-- every project of the organization. Only the SHA-256 of a token is stored.
CREATE TABLE org_service_tokens (
    id           BIGINT PRIMARY KEY,
    org_id       BIGINT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    name         TEXT NOT NULL,
    token_hash   TEXT NOT NULL UNIQUE,
    hint         TEXT NOT NULL DEFAULT '',
    scopes       TEXT NOT NULL,
    created_by   BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    expires_at   TIMESTAMPTZ,
    last_used_at TIMESTAMPTZ,
    revoked_at   TIMESTAMPTZ,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX idx_org_service_tokens_org ON org_service_tokens (org_id, id);
