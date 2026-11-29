-- Tables for links, raw clicks and per-day rollups.

CREATE TABLE links (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    code        text        NOT NULL UNIQUE,
    target_url  text        NOT NULL,
    created_at  timestamptz NOT NULL DEFAULT now(),
    expires_at  timestamptz,
    max_clicks  integer,
    click_count bigint      NOT NULL DEFAULT 0,
    disabled    boolean     NOT NULL DEFAULT false,

    CONSTRAINT links_code_format CHECK (code ~ '^[A-Za-z0-9_-]{3,32}$'),
    CONSTRAINT links_url_format  CHECK (target_url ~* '^https?://[^\s/$.?#].[^\s]*$' AND length(target_url) <= 2048),
    CONSTRAINT links_max_clicks  CHECK (max_clicks IS NULL OR max_clicks > 0)
);

-- One row per redirect. Visitors are stored as a salted hash, never as an IP.
CREATE TABLE clicks (
    id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    link_id       bigint      NOT NULL REFERENCES links (id) ON DELETE CASCADE,
    clicked_at    timestamptz NOT NULL DEFAULT now(),
    visitor_hash  bytea,
    referrer_host text,
    browser       text
);

CREATE INDEX clicks_link_time ON clicks (link_id, clicked_at DESC);

-- Kept forever, so old raw clicks can be pruned without losing the totals.
CREATE TABLE daily_stats (
    link_id bigint  NOT NULL REFERENCES links (id) ON DELETE CASCADE,
    day     date    NOT NULL,
    clicks  integer NOT NULL DEFAULT 0,
    PRIMARY KEY (link_id, day)
);
