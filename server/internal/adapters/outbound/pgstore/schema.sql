CREATE TABLE IF NOT EXISTS accounts (
    id            text PRIMARY KEY,
    name          text NOT NULL,
    secret_hash   bytea NOT NULL CHECK (octet_length(secret_hash) = 32),
    rating        double precision NOT NULL,
    rd            double precision NOT NULL,
    sigma         double precision NOT NULL,
    games         integer NOT NULL DEFAULT 0,
    wins          integer NOT NULL DEFAULT 0,
    dodges        integer NOT NULL DEFAULT 0,
    locked_until  timestamptz,
    created_at    timestamptz NOT NULL
);
