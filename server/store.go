package main

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrCodeTaken = errors.New("code is already taken")
	ErrNotFound  = errors.New("link not found")
)

// InvalidInputError wraps a check constraint violation from the database.
type InvalidInputError struct{ Detail string }

func (e *InvalidInputError) Error() string { return e.Detail }

type Link struct {
	Code        string     `json:"code"`
	TargetURL   string     `json:"target_url"`
	CreatedAt   time.Time  `json:"created_at"`
	ExpiresAt   *time.Time `json:"expires_at"`
	MaxClicks   *int32     `json:"max_clicks"`
	ClickCount  int64      `json:"click_count"`
	Disabled    bool       `json:"disabled"`
	Status      string     `json:"status"`
	Clicks24h   int64      `json:"clicks_24h"`
	Visitors24h int64      `json:"visitors_24h"`
	LastClickAt *time.Time `json:"last_click_at"`
}

type NewLink struct {
	URL       string
	Code      *string
	ExpiresAt *time.Time
	MaxClicks *int32
}

type Hit struct {
	Code        string
	VisitorHash []byte
	Referrer    string
	Browser     string
}

type DayStat struct {
	Day      string `json:"day"`
	Clicks   int32  `json:"clicks"`
	Visitors int32  `json:"visitors"`
}

type Referrer struct {
	Host   string `json:"host"`
	Clicks int64  `json:"clicks"`
}

// Store is what the HTTP layer needs. The Postgres implementation is below,
// tests use a fake.
type Store interface {
	CreateLink(ctx context.Context, n NewLink) (Link, error)
	Hit(ctx context.Context, h Hit) (status, target string, err error)
	ListLinks(ctx context.Context, limit int) ([]Link, error)
	GetLink(ctx context.Context, code string) (Link, error)
	SetDisabled(ctx context.Context, code string, disabled bool) (Link, error)
	DeleteLink(ctx context.Context, code string) error
	Daily(ctx context.Context, code string, days int) ([]DayStat, error)
	TopReferrers(ctx context.Context, code string, days, limit int) ([]Referrer, error)
}

type PgStore struct {
	pool *pgxpool.Pool
}

const overviewCols = `code, target_url, created_at, expires_at, max_clicks, click_count, disabled,
	status, clicks_24h, visitors_24h, last_click_at`

func scanLink(row pgx.Row) (Link, error) {
	var l Link
	err := row.Scan(&l.Code, &l.TargetURL, &l.CreatedAt, &l.ExpiresAt, &l.MaxClicks, &l.ClickCount,
		&l.Disabled, &l.Status, &l.Clicks24h, &l.Visitors24h, &l.LastClickAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return l, ErrNotFound
	}
	return l, err
}

func mapPgError(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505": // unique_violation
			return ErrCodeTaken
		case "23514": // check_violation
			return &InvalidInputError{Detail: describeCheck(pgErr)}
		}
	}
	return err
}

func describeCheck(e *pgconn.PgError) string {
	switch e.ConstraintName {
	case "links_code_format":
		return "code must be 3-32 characters: letters, digits, - or _"
	case "links_url_format":
		return "url must start with http:// or https://"
	case "links_max_clicks":
		return "max_clicks must be positive"
	}
	return e.Message
}

func (s *PgStore) CreateLink(ctx context.Context, n NewLink) (Link, error) {
	var code string
	err := s.pool.QueryRow(ctx,
		`SELECT code FROM snip_create_link($1, $2, $3, $4)`,
		n.URL, n.Code, n.ExpiresAt, n.MaxClicks,
	).Scan(&code)
	if err != nil {
		return Link{}, mapPgError(err)
	}
	return s.GetLink(ctx, code)
}

func (s *PgStore) Hit(ctx context.Context, h Hit) (string, string, error) {
	var status string
	var target *string
	err := s.pool.QueryRow(ctx, `SELECT status, target_url FROM snip_hit($1, $2, $3, $4)`,
		h.Code, h.VisitorHash, nullIfEmpty(h.Referrer), nullIfEmpty(h.Browser),
	).Scan(&status, &target)
	if err != nil {
		return "", "", err
	}
	if target == nil {
		return status, "", nil
	}
	return status, *target, nil
}

func (s *PgStore) ListLinks(ctx context.Context, limit int) ([]Link, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT `+overviewCols+` FROM link_overview ORDER BY created_at DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	links := []Link{}
	for rows.Next() {
		l, err := scanLink(rows)
		if err != nil {
			return nil, err
		}
		links = append(links, l)
	}
	return links, rows.Err()
}

func (s *PgStore) GetLink(ctx context.Context, code string) (Link, error) {
	return scanLink(s.pool.QueryRow(ctx, `SELECT `+overviewCols+` FROM link_overview WHERE code = $1`, code))
}

func (s *PgStore) SetDisabled(ctx context.Context, code string, disabled bool) (Link, error) {
	tag, err := s.pool.Exec(ctx, `UPDATE links SET disabled = $2 WHERE code = $1`, code, disabled)
	if err != nil {
		return Link{}, err
	}
	if tag.RowsAffected() == 0 {
		return Link{}, ErrNotFound
	}
	return s.GetLink(ctx, code)
}

func (s *PgStore) DeleteLink(ctx context.Context, code string) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM links WHERE code = $1`, code)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PgStore) Daily(ctx context.Context, code string, days int) ([]DayStat, error) {
	rows, err := s.pool.Query(ctx, `SELECT day::text, clicks, visitors FROM snip_daily($1, $2)`, code, days)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (DayStat, error) {
		var d DayStat
		err := r.Scan(&d.Day, &d.Clicks, &d.Visitors)
		return d, err
	})
}

func (s *PgStore) TopReferrers(ctx context.Context, code string, days, limit int) ([]Referrer, error) {
	rows, err := s.pool.Query(ctx, `SELECT referrer, clicks FROM snip_top_referrers($1, $2, $3)`, code, days, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Referrer, error) {
		var ref Referrer
		err := r.Scan(&ref.Host, &ref.Clicks)
		return ref, err
	})
}

func nullIfEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
