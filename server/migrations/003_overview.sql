-- Everything the link list needs in one query.
CREATE VIEW link_overview AS
SELECT l.code,
       l.target_url,
       l.created_at,
       l.expires_at,
       l.max_clicks,
       l.click_count,
       l.disabled,
       CASE
           WHEN l.disabled                                         THEN 'disabled'
           WHEN l.expires_at IS NOT NULL AND l.expires_at <= now() THEN 'expired'
           WHEN l.max_clicks IS NOT NULL AND l.click_count >= l.max_clicks THEN 'limit_reached'
           ELSE 'active'
       END AS status,
       recent.clicks_24h,
       recent.visitors_24h,
       (SELECT max(c.clicked_at) FROM clicks c WHERE c.link_id = l.id) AS last_click_at
  FROM links l
  LEFT JOIN LATERAL (
        SELECT count(*)                     AS clicks_24h,
               count(DISTINCT visitor_hash) AS visitors_24h
          FROM clicks c
         WHERE c.link_id = l.id
           AND c.clicked_at >= now() - interval '24 hours'
       ) recent ON true;
