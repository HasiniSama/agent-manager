-- Code generated from modules/observability/schema/002_credentials.yaml by `make schema`. DO NOT EDIT.

CREATE TABLE mod_observability_credentials (
    id UUID NOT NULL,
    subject VARCHAR(64) NOT NULL,
    self_made BOOLEAN NOT NULL,
    created_at TIMESTAMPTZ NOT NULL,
    CONSTRAINT pk_mod_observability_credentials PRIMARY KEY (id),
    CONSTRAINT uq_mod_observability_credentials_subject UNIQUE (subject)
);
