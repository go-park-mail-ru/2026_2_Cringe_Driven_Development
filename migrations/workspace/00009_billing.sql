-- +goose Up
CREATE TABLE workspace.billing_quotes (
    id uuid PRIMARY KEY,
    owner_id bigint NOT NULL,
    plan text NOT NULL CHECK (plan IN ('lite', 'pro')),
    amount integer NOT NULL CHECK (amount > 0),
    recurring boolean NOT NULL,
    replaces_period_start timestamptz,
    expires_at timestamptz NOT NULL
);
CREATE INDEX billing_quotes_expiry ON workspace.billing_quotes(owner_id,expires_at);

CREATE TABLE workspace.billing_payments (
    id uuid PRIMARY KEY,
    owner_id bigint NOT NULL,
    quote_id uuid UNIQUE,
    idempotency_key uuid,
    plan text NOT NULL CHECK (plan IN ('lite', 'pro')),
    kind text NOT NULL CHECK (kind IN ('purchase', 'renewal')),
    amount integer NOT NULL CHECK (amount > 0),
    auto_renew boolean NOT NULL,
    renewal_disabled boolean NOT NULL DEFAULT false,
    shop text NOT NULL,
    test boolean NOT NULL,
    return_url text NOT NULL,
    method_id text NOT NULL DEFAULT '',
    status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'succeeded', 'failed', 'canceled')),
    provider_id text UNIQUE,
    confirmation_url text,
    created_at timestamptz NOT NULL,
    first_attempt timestamptz,
    request_id text NOT NULL DEFAULT '',
    notify_after timestamptz NOT NULL DEFAULT '-infinity',
    next_check timestamptz NOT NULL,
    claim bigint NOT NULL DEFAULT 0,
    UNIQUE (owner_id, idempotency_key)
);
CREATE UNIQUE INDEX billing_one_pending ON workspace.billing_payments(owner_id) WHERE status = 'pending';
CREATE INDEX billing_payment_reconcile ON workspace.billing_payments(next_check) WHERE status = 'pending';
CREATE INDEX billing_payment_history ON workspace.billing_payments(owner_id, created_at DESC, id DESC);

CREATE TABLE workspace.billing_renewals (
    owner_id bigint PRIMARY KEY,
    plan text NOT NULL CHECK (plan IN ('lite', 'pro')),
    amount integer NOT NULL CHECK (amount > 0),
    shop text NOT NULL,
    test boolean NOT NULL,
    method_id text NOT NULL,
    next_charge_at timestamptz NOT NULL,
    status text NOT NULL CHECK (status IN ('scheduled', 'processing', 'canceled', 'failed'))
);
CREATE INDEX billing_renewals_due ON workspace.billing_renewals(next_charge_at) WHERE status = 'scheduled';

-- +goose Down
DROP TABLE workspace.billing_renewals, workspace.billing_payments, workspace.billing_quotes;
