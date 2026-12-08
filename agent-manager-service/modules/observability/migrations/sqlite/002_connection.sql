-- Code generated from modules/observability/schema/002_connection.yaml by `make schema`. DO NOT EDIT.

CREATE TABLE mod_observability_credentials (
    id TEXT NOT NULL,
    subject TEXT NOT NULL,
    self_made INTEGER NOT NULL,
    created_at TIMESTAMP NOT NULL,
    CONSTRAINT pk_mod_observability_credentials PRIMARY KEY (id),
    CONSTRAINT uq_mod_observability_credentials_subject UNIQUE (subject),
    CONSTRAINT ck_mod_observability_credentials_1 CHECK (self_made IN (0, 1))
);

CREATE TABLE mod_observability_settings (
    name TEXT NOT NULL,
    value TEXT NOT NULL,
    CONSTRAINT pk_mod_observability_settings PRIMARY KEY (name)
);
