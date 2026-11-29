-- Runs inside a transaction that is rolled back, so it never leaves data behind.
-- Usage: psql -v ON_ERROR_STOP=1 -f tests/sql/functions_test.sql <database>

\set QUIET on
BEGIN;

-- random codes use the right alphabet and length
DO $$
DECLARE c text;
BEGIN
    FOR i IN 1..200 LOOP
        c := snip_random_code(8);
        ASSERT length(c) = 8, 'code length';
        ASSERT c !~ '[0O1lI]', 'no look-alike characters: ' || c;
    END LOOP;
END $$;

-- create with generated code
DO $$
DECLARE l links;
BEGIN
    l := snip_create_link('https://example.com/a');
    ASSERT l.code ~ '^[A-Za-z0-9]{6,}$', 'generated code: ' || l.code;
    ASSERT l.click_count = 0;
END $$;

-- custom code, duplicate is rejected
DO $$
BEGIN
    PERFORM snip_create_link('https://example.com/b', 'my-link');
    BEGIN
        PERFORM snip_create_link('https://example.com/c', 'my-link');
        RAISE EXCEPTION 'duplicate code was accepted';
    EXCEPTION WHEN unique_violation THEN
        ASSERT SQLERRM = 'code_taken', 'unexpected message: ' || SQLERRM;
    END;
END $$;

-- invalid input is blocked by constraints
DO $$
BEGIN
    BEGIN
        PERFORM snip_create_link('ftp://example.com');
        RAISE EXCEPTION 'non-http url was accepted';
    EXCEPTION WHEN check_violation THEN NULL;
    END;
    BEGIN
        PERFORM snip_create_link('https://example.com', 'a b');
        RAISE EXCEPTION 'code with space was accepted';
    EXCEPTION WHEN check_violation THEN NULL;
    END;
    BEGIN
        PERFORM snip_create_link('https://example.com', NULL, now() - interval '1 minute');
        RAISE EXCEPTION 'expiry in the past was accepted';
    EXCEPTION WHEN check_violation THEN NULL;
    END;
END $$;

-- hit records the click and updates the rollup
DO $$
DECLARE r record;
BEGIN
    PERFORM snip_create_link('https://example.com/hit', 'hit-me');
    SELECT * INTO r FROM snip_hit('hit-me', '\x01', 'news.ycombinator.com', 'Firefox');
    ASSERT r.status = 'ok' AND r.target_url = 'https://example.com/hit';
    PERFORM snip_hit('hit-me', '\x01', NULL, 'Firefox');
    PERFORM snip_hit('hit-me', '\x02', 'news.ycombinator.com', 'Chrome');

    ASSERT (SELECT click_count FROM links WHERE code = 'hit-me') = 3, 'click_count';
    ASSERT (SELECT count(*) FROM clicks c JOIN links l ON l.id = c.link_id WHERE l.code = 'hit-me') = 3, 'raw clicks';
    ASSERT (SELECT clicks FROM snip_daily('hit-me', 1)) = 3, 'daily clicks';
    ASSERT (SELECT visitors FROM snip_daily('hit-me', 1)) = 2, 'unique visitors';
    ASSERT (SELECT count(*) FROM snip_daily('hit-me', 7)) = 7, 'gaps are filled';
    ASSERT (SELECT referrer FROM snip_top_referrers('hit-me') LIMIT 1) = 'news.ycombinator.com', 'top referrer';
    ASSERT (SELECT clicks_24h FROM link_overview WHERE code = 'hit-me') = 3, 'overview';
END $$;

-- unknown, disabled, expired and exhausted links
DO $$
BEGIN
    ASSERT (SELECT status FROM snip_hit('does-not-exist')) = 'not_found';

    PERFORM snip_create_link('https://example.com', 'off');
    UPDATE links SET disabled = true WHERE code = 'off';
    ASSERT (SELECT status FROM snip_hit('off')) = 'disabled';

    PERFORM snip_create_link('https://example.com', 'old', now() + interval '1 hour');
    UPDATE links SET expires_at = now() - interval '1 second' WHERE code = 'old';
    ASSERT (SELECT status FROM snip_hit('old')) = 'expired';
    ASSERT (SELECT status FROM link_overview WHERE code = 'old') = 'expired';

    PERFORM snip_create_link('https://example.com', 'twice', NULL, 2);
    ASSERT (SELECT status FROM snip_hit('twice')) = 'ok';
    ASSERT (SELECT status FROM snip_hit('twice')) = 'ok';
    ASSERT (SELECT status FROM snip_hit('twice')) = 'limit_reached';
    ASSERT (SELECT click_count FROM links WHERE code = 'twice') = 2, 'limit not exceeded';
END $$;

-- pruning keeps the daily totals
DO $$
BEGIN
    PERFORM snip_create_link('https://example.com', 'prune');
    PERFORM snip_hit('prune');
    UPDATE clicks SET clicked_at = now() - interval '200 days'
     WHERE link_id = (SELECT id FROM links WHERE code = 'prune');
    ASSERT snip_prune_clicks(interval '90 days') >= 1, 'pruned';
    ASSERT (SELECT sum(clicks) FROM daily_stats s JOIN links l ON l.id = s.link_id WHERE l.code = 'prune') = 1,
        'rollup survives pruning';
END $$;

-- deleting a link removes everything that belongs to it
DO $$
DECLARE deleted_id bigint;
BEGIN
    SELECT l.id INTO deleted_id FROM links l WHERE code = 'hit-me';
    DELETE FROM links WHERE code = 'hit-me';
    ASSERT NOT EXISTS (SELECT 1 FROM clicks WHERE link_id = deleted_id);
    ASSERT NOT EXISTS (SELECT 1 FROM daily_stats WHERE link_id = deleted_id);
END $$;

ROLLBACK;
\echo 'sql tests passed'
