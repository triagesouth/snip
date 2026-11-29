-- Business logic lives in the database so every client gets the same rules.

-- Random code from an alphabet without look-alike characters (no 0/O, 1/l/I).
CREATE FUNCTION snip_random_code(len integer DEFAULT 6)
RETURNS text
LANGUAGE plpgsql
VOLATILE
AS $$
DECLARE
    alphabet constant text := 'abcdefghijkmnopqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789';
    result text := '';
BEGIN
    FOR i IN 1..len LOOP
        result := result || substr(alphabet, 1 + floor(random() * length(alphabet))::int, 1);
    END LOOP;
    RETURN result;
END;
$$;


-- Creates a link. Without a custom code a random one is generated and
-- retried on collision. Raises 'code_taken' if a custom code exists.
CREATE FUNCTION snip_create_link(
    p_url        text,
    p_code       text        DEFAULT NULL,
    p_expires_at timestamptz DEFAULT NULL,
    p_max_clicks integer     DEFAULT NULL
)
RETURNS links
LANGUAGE plpgsql
AS $$
DECLARE
    new_link links;
BEGIN
    IF p_expires_at IS NOT NULL AND p_expires_at <= now() THEN
        RAISE EXCEPTION 'expiry must be in the future' USING ERRCODE = 'check_violation';
    END IF;

    IF p_code IS NOT NULL THEN
        INSERT INTO links (code, target_url, expires_at, max_clicks)
        VALUES (p_code, p_url, p_expires_at, p_max_clicks)
        ON CONFLICT (code) DO NOTHING
        RETURNING * INTO new_link;

        -- Use FOUND: "row IS NULL" is only true when every column is null.
        IF NOT FOUND THEN
            RAISE EXCEPTION 'code_taken' USING ERRCODE = 'unique_violation';
        END IF;
        RETURN new_link;
    END IF;

    -- 57^6 is ~34 billion codes, collisions are rare. Grow the length if we keep hitting them.
    FOR attempt IN 1..10 LOOP
        INSERT INTO links (code, target_url, expires_at, max_clicks)
        VALUES (snip_random_code(6 + attempt / 4), p_url, p_expires_at, p_max_clicks)
        ON CONFLICT (code) DO NOTHING
        RETURNING * INTO new_link;

        IF FOUND THEN
            RETURN new_link;
        END IF;
    END LOOP;

    RAISE EXCEPTION 'could not generate a free code';
END;
$$;


-- Resolves a code and records the click in one round trip.
-- status is one of: ok, not_found, disabled, expired, limit_reached.
CREATE FUNCTION snip_hit(
    p_code         text,
    p_visitor_hash bytea DEFAULT NULL,
    p_referrer     text  DEFAULT NULL,
    p_browser      text  DEFAULT NULL
)
RETURNS TABLE (status text, target_url text)
LANGUAGE plpgsql
AS $$
DECLARE
    hit links;
    found_link boolean;
BEGIN
    -- The conditions sit in the UPDATE itself, so max_clicks holds even
    -- when many requests for the same link arrive at once.
    UPDATE links l
       SET click_count = l.click_count + 1
     WHERE l.code = p_code
       AND NOT l.disabled
       AND (l.expires_at IS NULL OR l.expires_at > now())
       AND (l.max_clicks IS NULL OR l.click_count < l.max_clicks)
    RETURNING l.* INTO hit;

    IF FOUND THEN
        INSERT INTO clicks (link_id, visitor_hash, referrer_host, browser)
        VALUES (hit.id, p_visitor_hash, left(p_referrer, 255), left(p_browser, 40));
        RETURN QUERY SELECT 'ok'::text, hit.target_url;
        RETURN;
    END IF;

    SELECT * INTO hit FROM links l WHERE l.code = p_code;
    found_link := FOUND;
    RETURN QUERY SELECT
        CASE
            WHEN NOT found_link             THEN 'not_found'
            WHEN hit.disabled               THEN 'disabled'
            WHEN hit.expires_at <= now()    THEN 'expired'
            ELSE 'limit_reached'
        END,
        NULL::text;
END;
$$;


-- Keeps daily_stats in sync with every new click.
CREATE FUNCTION snip_rollup_click()
RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    INSERT INTO daily_stats (link_id, day, clicks)
    VALUES (NEW.link_id, (NEW.clicked_at AT TIME ZONE 'UTC')::date, 1)
    ON CONFLICT (link_id, day) DO UPDATE SET clicks = daily_stats.clicks + 1;
    RETURN NEW;
END;
$$;

CREATE TRIGGER clicks_rollup
AFTER INSERT ON clicks
FOR EACH ROW EXECUTE FUNCTION snip_rollup_click();


-- Clicks and unique visitors per day for the last p_days days (UTC), gaps filled with 0.
CREATE FUNCTION snip_daily(p_code text, p_days integer DEFAULT 30)
RETURNS TABLE (day date, clicks integer, visitors integer)
LANGUAGE sql
STABLE
AS $$
    WITH link AS (
        SELECT id FROM links WHERE code = p_code
    ),
    days AS (
        SELECT generate_series(
            (now() AT TIME ZONE 'UTC')::date - (p_days - 1),
            (now() AT TIME ZONE 'UTC')::date,
            interval '1 day'
        )::date AS day
    ),
    uniques AS (
        SELECT (c.clicked_at AT TIME ZONE 'UTC')::date AS day,
               count(DISTINCT c.visitor_hash)::integer AS visitors
          FROM clicks c, link
         WHERE c.link_id = link.id
           AND c.clicked_at >= now() - make_interval(days => p_days)
         GROUP BY 1
    )
    SELECT d.day,
           coalesce(s.clicks, 0),
           coalesce(u.visitors, 0)
      FROM days d
      CROSS JOIN link
      LEFT JOIN daily_stats s ON s.link_id = link.id AND s.day = d.day
      LEFT JOIN uniques u     ON u.day = d.day
     ORDER BY d.day;
$$;


CREATE FUNCTION snip_top_referrers(p_code text, p_days integer DEFAULT 30, p_limit integer DEFAULT 10)
RETURNS TABLE (referrer text, clicks bigint)
LANGUAGE sql
STABLE
AS $$
    SELECT coalesce(c.referrer_host, 'direct'), count(*)
      FROM clicks c
      JOIN links l ON l.id = c.link_id
     WHERE l.code = p_code
       AND c.clicked_at >= now() - make_interval(days => p_days)
     GROUP BY 1
     ORDER BY 2 DESC, 1
     LIMIT p_limit;
$$;


-- Deletes raw clicks older than the given age. daily_stats keeps the totals.
CREATE FUNCTION snip_prune_clicks(p_older_than interval DEFAULT interval '90 days')
RETURNS bigint
LANGUAGE plpgsql
AS $$
DECLARE
    removed bigint;
BEGIN
    DELETE FROM clicks WHERE clicked_at < now() - p_older_than;
    GET DIAGNOSTICS removed = ROW_COUNT;
    RETURN removed;
END;
$$;
