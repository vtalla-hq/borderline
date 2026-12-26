CREATE TABLE runs (
    id          text PRIMARY KEY CHECK (id ~ '^r[01][0-9]{2}-[0-9a-f]{8}$'),
    slot        smallint NOT NULL CHECK (slot BETWEEN 0 AND 199),
    namespace   text NOT NULL,
    matcher     text NOT NULL CHECK (matcher IN ('plaintext', 'decoder')),
    status      text NOT NULL DEFAULT 'running' CHECK (status IN ('running', 'finished', 'failed')),
    started_at  timestamptz NOT NULL DEFAULT now(),
    finished_at timestamptz,
    CHECK ((status = 'running') = (finished_at IS NULL))
);
CREATE INDEX runs_slot_started ON runs (slot, started_at DESC);

CREATE TABLE markers (
    run_id    text NOT NULL REFERENCES runs ON DELETE CASCADE,
    person_id text NOT NULL CHECK (person_id ~ '^p[0-9]{2}$'),
    field     text NOT NULL CHECK (field IN ('given_name', 'family_name', 'email', 'phone', 'sin',
                  'date_of_birth', 'street_address', 'postal_code', 'account_number')),
    value     text NOT NULL,
    forms     text[] NOT NULL CHECK (cardinality(forms) > 0),
    PRIMARY KEY (run_id, person_id, field),
    UNIQUE (run_id, value)
);

CREATE TABLE sensors (
    run_id         text NOT NULL REFERENCES runs ON DELETE CASCADE,
    kind           text NOT NULL CHECK (kind IN ('proxy', 'ebpf')),
    instance       text NOT NULL,
    dropped_events bigint NOT NULL DEFAULT 0 CHECK (dropped_events >= 0),
    first_seen     timestamptz NOT NULL DEFAULT now(),
    last_seen      timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (run_id, kind, instance)
);

-- One row per place contacted in a run. "Left Quebec" and "left Canada" are
-- separate answers, each with its own grade.
CREATE TABLE destinations (
    id                bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    run_id            text NOT NULL REFERENCES runs ON DELETE CASCADE,
    host              text NOT NULL,
    ip                text NOT NULL,
    port              integer NOT NULL CHECK (port BETWEEN 1 AND 65535),
    vendor            text NOT NULL DEFAULT '',
    country           text NOT NULL DEFAULT '' CHECK (country ~ '^([A-Z]{2})?$'),
    region            text NOT NULL DEFAULT '',
    left_quebec       text NOT NULL CHECK (left_quebec IN ('yes', 'no', 'unknown')),
    left_quebec_grade text NOT NULL CHECK (left_quebec_grade IN ('confirmed', 'likely', 'unknown')),
    left_canada       text NOT NULL CHECK (left_canada IN ('yes', 'no', 'unknown')),
    left_canada_grade text NOT NULL CHECK (left_canada_grade IN ('confirmed', 'likely', 'unknown')),
    evidence          jsonb NOT NULL,
    UNIQUE (run_id, host, ip, port),
    UNIQUE (run_id, id),
    CHECK (host <> '' OR ip <> ''),
    CHECK ((left_quebec = 'unknown') = (left_quebec_grade = 'unknown')),
    CHECK ((left_canada = 'unknown') = (left_canada_grade = 'unknown')),
    CHECK (left_canada <> 'yes' OR left_quebec = 'yes'),
    CHECK (left_quebec <> 'no' OR left_canada = 'no')
);

CREATE TABLE captures (
    id               uuid PRIMARY KEY,
    run_id           text NOT NULL REFERENCES runs ON DELETE CASCADE,
    destination_id   bigint NOT NULL,
    source_namespace text NOT NULL,
    source_workload  text NOT NULL,
    source_pod       text NOT NULL,
    source_ip        text NOT NULL,
    method           text NOT NULL,
    path             text NOT NULL, -- no query string, which often holds API keys
    body_bytes       bigint NOT NULL CHECK (body_bytes >= 0),
    started_at       timestamptz NOT NULL,
    UNIQUE (run_id, id),
    FOREIGN KEY (run_id, destination_id) REFERENCES destinations (run_id, id) ON DELETE CASCADE
);

-- run_id is the run that saw the leak; marker_run_id is the run that planted the
-- value. They differ when an old value leaves late, for example in a batch job.
CREATE TABLE findings (
    id            uuid PRIMARY KEY,
    run_id        text NOT NULL,
    capture_id    uuid NOT NULL,
    marker_run_id text NOT NULL,
    person_id     text NOT NULL,
    field         text NOT NULL,
    fingerprint   text NOT NULL CHECK (fingerprint ~ '^[0-9a-f]{16}$'),
    part          text NOT NULL CHECK (part IN ('url', 'header', 'body')),
    header        text NOT NULL DEFAULT '',
    steps         text[] NOT NULL,
    byte_offset   bigint NOT NULL CHECK (byte_offset >= 0),
    excerpt       text NOT NULL,
    joined_with   uuid[] NOT NULL DEFAULT '{}',
    found_at      timestamptz NOT NULL DEFAULT now(),
    UNIQUE (capture_id, marker_run_id, person_id, field, part, header, steps),
    FOREIGN KEY (run_id, capture_id) REFERENCES captures (run_id, id) ON DELETE CASCADE,
    FOREIGN KEY (marker_run_id, person_id, field) REFERENCES markers (run_id, person_id, field) ON DELETE CASCADE
);
CREATE INDEX findings_run ON findings (run_id, fingerprint);

CREATE TABLE connections (
    id               uuid PRIMARY KEY,
    run_id           text NOT NULL REFERENCES runs ON DELETE CASCADE,
    destination_id   bigint NOT NULL,
    source_namespace text NOT NULL,
    source_workload  text NOT NULL,
    source_pod       text NOT NULL,
    source_ip        text NOT NULL,
    protocol         text NOT NULL CHECK (protocol IN ('tcp', 'udp')),
    route            text NOT NULL CHECK (route IN ('proxy', 'cluster', 'direct')),
    started_at       timestamptz NOT NULL,
    FOREIGN KEY (run_id, destination_id) REFERENCES destinations (run_id, id) ON DELETE CASCADE
);
CREATE INDEX connections_run ON connections (run_id, route);

CREATE TABLE unreadable (
    id               uuid PRIMARY KEY,
    run_id           text NOT NULL REFERENCES runs ON DELETE CASCADE,
    destination_id   bigint NOT NULL,
    capture_id       uuid REFERENCES captures ON DELETE CASCADE,
    connection_id    uuid REFERENCES connections ON DELETE CASCADE,
    source_namespace text NOT NULL,
    source_workload  text NOT NULL,
    source_pod       text NOT NULL,
    source_ip        text NOT NULL,
    reason           text NOT NULL CHECK (reason IN ('bypassed_proxy', 'tls_not_intercepted',
                         'unsupported_protocol', 'truncated', 'not_decoded', 'limit_reached')),
    detail           text NOT NULL,
    seen_at          timestamptz NOT NULL,
    FOREIGN KEY (run_id, destination_id) REFERENCES destinations (run_id, id) ON DELETE CASCADE
);
CREATE INDEX unreadable_run ON unreadable (run_id);
