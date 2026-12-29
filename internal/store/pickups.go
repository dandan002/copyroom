package store

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

// ServiceRecord is a DNS record that a service receiving mail for a domain asks for. An MX value starts with its
// priority.
type ServiceRecord struct {
	Type  string `json:"type"`
	Name  string `json:"name"`
	Value string `json:"value"`
}

func (s *Store) AllDomains(ctx context.Context) ([]Domain, error) {
	return many[Domain](ctx, s, `select `+domainCols+` from domains order by created_at`)
}

func (s *Store) SetServiceRecords(ctx context.Context, domainID string, rs []ServiceRecord) error {
	if rs == nil {
		rs = []ServiceRecord{}
	}
	_, err := s.pool.Exec(ctx, `update domains set service_records = $2 where id = $1`, domainID, rs)
	return err
}

// Pickup is an email waiting at the service that receives mail for this server.
type Pickup struct {
	ID        string    `db:"id"`
	ArrivedAt time.Time `db:"arrived_at"`
	Tries     int       `db:"tries"`
}

// AddPickups notes mail that's waiting, all or none, and skips what's known already.
func (s *Store) AddPickups(ctx context.Context, ps []Pickup) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		for _, p := range ps {
			if _, err := tx.Exec(ctx, `insert into pickups (id, arrived_at) values ($1, $2) on conflict do nothing`, p.ID, p.ArrivedAt); err != nil {
				return err
			}
		}
		// The service has forgotten mail this old, so it won't come up again.
		_, err := tx.Exec(ctx, `delete from pickups where arrived_at < now() - interval '60 days'`)
		return err
	})
}

// LastPickup is when the newest mail seen so far arrived, or ErrNotFound.
func (s *Store) LastPickup(ctx context.Context) (time.Time, error) {
	p, err := one[Pickup](ctx, s, `select id, arrived_at, tries from pickups order by arrived_at desc limit 1`)
	return p.ArrivedAt, err
}

// DuePickups are those to fetch now, oldest first.
func (s *Store) DuePickups(ctx context.Context) ([]Pickup, error) {
	return many[Pickup](ctx, s, `select id, arrived_at, tries from pickups where next_try <= now() order by arrived_at limit 50`)
}

func (s *Store) PickedUp(ctx context.Context, id string) error {
	_, err := s.pool.Exec(ctx, `update pickups set next_try = null where id = $1`, id)
	return err
}

func (s *Store) PickUpLater(ctx context.Context, id string, wait time.Duration) error {
	_, err := s.pool.Exec(ctx, `update pickups set tries = tries + 1, next_try = now() + make_interval(secs => $2) where id = $1`, id, wait.Seconds())
	return err
}
