// boxoffice is the service under test: hold seats, pay for them, and show how
// many are left. Everything worth changing is in claim.go.
package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

const eventID = 1

type server struct {
	pool           *pgxpool.Pool
	ttl            time.Duration
	price          time.Duration
	acquireTimeout time.Duration

	held, soldOut, sold, expired, busy, failed atomic.Int64
	dbNanos, dbCalls                           atomic.Int64
}

type holdRequest struct {
	HoldID string `json:"hold_id"`
	N      int    `json:"n"`
}

type payRequest struct {
	HoldID string  `json:"hold_id"`
	Seats  []int32 `json:"seats"`
}

func main() {
	ctx := context.Background()
	cfg, err := pgxpool.ParseConfig(env("DATABASE_URL", "postgres://postgres:postgres@postgres:5432/labdb"))
	if err != nil {
		log.Fatal(err)
	}
	cfg.MaxConns = int32(envInt("DB_CONNS", 20))
	cfg.MinConns = cfg.MaxConns
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		log.Fatal(err)
	}
	for i := 0; pool.Ping(ctx) != nil; i++ {
		if i == 60 {
			log.Fatal("postgres did not come up within 60s")
		}
		time.Sleep(time.Second)
	}
	s := &server{
		pool:           pool,
		ttl:            envDuration("HOLD_TTL", 5*time.Second),
		price:          time.Duration(envInt("PRICE_MS", 10)) * time.Millisecond,
		acquireTimeout: envDuration("ACQUIRE_TIMEOUT", 2*time.Second),
	}
	go s.report()

	mux := http.NewServeMux()
	mux.HandleFunc("POST /holds", s.handleHold)
	mux.HandleFunc("POST /payments", s.handlePay)
	mux.HandleFunc("GET /availability", s.handleAvailability)
	mux.HandleFunc("POST /admin/reset", s.handleReset)
	mux.HandleFunc("GET /admin/audit", s.handleAudit)
	log.Printf("boxoffice up: db_conns=%d hold_ttl=%s price=%s acquire_timeout=%s",
		cfg.MaxConns, s.ttl, s.price, s.acquireTimeout)
	log.Fatal(http.ListenAndServe(":8080", mux))
}

// withConn runs f on a pooled connection. Waiting for a connection is bounded
// by acquireTimeout. Once f has one it runs to the end even if the client has
// gone away: cancelling would close the connection and mix reconnect churn
// into the effect this lab is about.
func (s *server) withConn(w http.ResponseWriter, f func(context.Context, *pgxpool.Conn) error) {
	ctx := context.Background()
	acquireCtx, cancel := context.WithTimeout(ctx, s.acquireTimeout)
	conn, err := s.pool.Acquire(acquireCtx)
	cancel()
	if err != nil {
		s.busy.Add(1)
		http.Error(w, "no database connection available", http.StatusServiceUnavailable)
		return
	}
	defer conn.Release()
	start := time.Now()
	err = f(ctx, conn)
	s.dbNanos.Add(int64(time.Since(start)))
	s.dbCalls.Add(1)
	switch {
	case err == nil:
	case errors.Is(err, errSoldOut):
		s.soldOut.Add(1)
		http.Error(w, err.Error(), http.StatusConflict)
	case errors.Is(err, errExpired):
		s.expired.Add(1)
		http.Error(w, err.Error(), http.StatusGone)
	default:
		s.failed.Add(1)
		log.Printf("error: %v", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
	}
}

func (s *server) handleHold(w http.ResponseWriter, r *http.Request) {
	var req holdRequest
	if json.NewDecoder(r.Body).Decode(&req) != nil || req.N < 1 || req.HoldID == "" {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	s.withConn(w, func(ctx context.Context, c *pgxpool.Conn) error {
		seats, err := hold(ctx, c, eventID, req.N, req.HoldID, s.ttl, func(context.Context) error {
			time.Sleep(s.price)
			return nil
		})
		if err != nil {
			return err
		}
		s.held.Add(1)
		return json.NewEncoder(w).Encode(map[string]any{"hold_id": req.HoldID, "seats": seats})
	})
}

func (s *server) handlePay(w http.ResponseWriter, r *http.Request) {
	var req payRequest
	if json.NewDecoder(r.Body).Decode(&req) != nil || len(req.Seats) == 0 || req.HoldID == "" {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	s.withConn(w, func(ctx context.Context, c *pgxpool.Conn) error {
		if err := confirm(ctx, c, eventID, req.HoldID, req.Seats); err != nil {
			return err
		}
		s.sold.Add(1)
		return nil
	})
}

// handleAvailability is the innocent bystander: a cheap read that shares the
// connection pool with the holds.
func (s *server) handleAvailability(w http.ResponseWriter, r *http.Request) {
	s.withConn(w, func(ctx context.Context, c *pgxpool.Conn) error {
		var unsold int
		if err := c.QueryRow(ctx, `SELECT count(*) FROM seats WHERE event_id = $1 AND state <> 'sold'`,
			eventID).Scan(&unsold); err != nil {
			return err
		}
		return json.NewEncoder(w).Encode(map[string]int{"unsold": unsold})
	})
}

func (s *server) handleReset(w http.ResponseWriter, r *http.Request) {
	seats, err := strconv.Atoi(r.URL.Query().Get("seats"))
	if err != nil || seats < 1 {
		http.Error(w, "seats must be a positive number", http.StatusBadRequest)
		return
	}
	s.withConn(w, func(ctx context.Context, c *pgxpool.Conn) error {
		for _, q := range []string{
			schema,
			`TRUNCATE seats, sales`,
			`INSERT INTO seats (event_id, seat_no) SELECT ` + strconv.Itoa(eventID) +
				`, generate_series(1, ` + strconv.Itoa(seats) + `)`,
			`VACUUM ANALYZE seats`,
		} {
			if _, err := c.Exec(ctx, q); err != nil {
				return err
			}
		}
		return nil
	})
}

// handleAudit answers the questions that matter once the sale is over.
func (s *server) handleAudit(w http.ResponseWriter, r *http.Request) {
	s.withConn(w, func(ctx context.Context, c *pgxpool.Conn) error {
		var sold, free, holding, stuck, twice int
		err := c.QueryRow(ctx, `
			SELECT count(*) FILTER (WHERE state = 'sold'),
			       count(*) FILTER (WHERE state = 'free'),
			       count(*) FILTER (WHERE state = 'held' AND held_until >= now()),
			       count(*) FILTER (WHERE state = 'held' AND held_until < now()),
			       (SELECT count(*) FROM (SELECT 1 FROM sales WHERE event_id = $1
			                              GROUP BY seat_no HAVING count(*) > 1) d)
			  FROM seats WHERE event_id = $1`, eventID).Scan(&sold, &free, &holding, &stuck, &twice)
		if err != nil {
			return err
		}
		return json.NewEncoder(w).Encode(map[string]int{
			"sold": sold, "free": free, "held": holding, "held_expired": stuck, "sold_twice": twice})
	})
}

// report logs one line per 5s window.
func (s *server) report() {
	prev := s.pool.Stat()
	for range time.Tick(5 * time.Second) {
		st := s.pool.Stat()
		waited := st.EmptyAcquireCount() - prev.EmptyAcquireCount()
		waitTime := st.AcquireDuration() - prev.AcquireDuration()
		acquires := st.AcquireCount() - prev.AcquireCount()
		prev = st
		calls := s.dbCalls.Swap(0)
		db := time.Duration(s.dbNanos.Swap(0))
		h, so, p, ex, b, f := s.held.Swap(0), s.soldOut.Swap(0), s.sold.Swap(0), s.expired.Swap(0), s.busy.Swap(0), s.failed.Swap(0)
		if calls+b == 0 {
			continue
		}
		log.Printf("held=%d sold_out=%d paid=%d expired=%d no_conn=%d errors=%d | pool in_use=%d/%d waited=%d avg_acquire=%s avg_in_db=%s",
			h, so, p, ex, b, f, st.AcquiredConns(), st.MaxConns(), waited, avg(waitTime, acquires), avg(db, calls))
	}
}

func avg(total time.Duration, n int64) time.Duration {
	if n == 0 {
		return 0
	}
	return (total / time.Duration(n)).Round(100 * time.Microsecond)
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func envInt(k string, def int) int {
	v, err := strconv.Atoi(env(k, strconv.Itoa(def)))
	if err != nil {
		log.Fatalf("%s: %v", k, err)
	}
	return v
}

func envDuration(k string, def time.Duration) time.Duration {
	v, err := time.ParseDuration(env(k, def.String()))
	if err != nil {
		log.Fatalf("%s: %v", k, err)
	}
	return v
}

//go:embed schema.sql
var schema string
