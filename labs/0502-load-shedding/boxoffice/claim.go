package main

// Claiming and confirming seats. This file is finished: nothing to fix here.
// The problem in this lab is in admit.go.

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	errSoldOut = errors.New("sold out")
	errExpired = errors.New("hold expired")
)

// hold claims the n best available seats for holdID until ttl from now.
// price stands in for a call to another service (fees, discounts). It runs
// between choosing the seats and marking them, so inside the transaction.
func hold(ctx context.Context, db *pgxpool.Conn, eventID, n int, holdID string,
	ttl time.Duration, price func(context.Context) error) ([]int32, error) {

	tx, err := db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx) // no-op after a commit

	seats, err := pickSeats(ctx, tx, eventID, n)
	if err != nil {
		return nil, err
	}
	if len(seats) < n {
		return nil, errSoldOut
	}
	if err := price(ctx); err != nil {
		return nil, err
	}
	_, err = tx.Exec(ctx, `
		UPDATE seats
		   SET state = 'held', hold_id = $3, held_until = now() + $4::interval
		 WHERE event_id = $1 AND seat_no = ANY($2)`,
		eventID, seats, holdID, ttl)
	if err != nil {
		return nil, err
	}
	return seats, tx.Commit(ctx)
}

// pickSeats locks and returns up to n seats, front row first.
//
// SKIP LOCKED: a seat another buyer is claiming right now is as good as gone,
// so take the next one instead of waiting to find out.
//
// held_until < now(): an expired hold counts as free. No sweeper is needed for
// correctness, and the deadline is judged by one clock, the database's.
func pickSeats(ctx context.Context, tx pgx.Tx, eventID, n int) ([]int32, error) {
	rows, err := tx.Query(ctx, `
		SELECT seat_no
		  FROM seats
		 WHERE event_id = $1
		   AND state <> 'sold'
		   AND (state = 'free' OR held_until < now())
		 ORDER BY seat_no
		 LIMIT $2
		   FOR UPDATE SKIP LOCKED`, eventID, n)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[int32])
}

// confirm turns a hold into a sale once the buyer has paid. Return errExpired
// if the buyer no longer owns every one of these seats.
//
// The UPDATE only touches seats this hold still owns. If another buyer is
// reclaiming one at this moment, the UPDATE waits for that row, re-checks
// hold_id against the new version and skips it. The hold can lose some seats
// and not others that way, so anything short of all of them is rolled back.
func confirm(ctx context.Context, db *pgxpool.Conn, eventID int, holdID string, seats []int32) error {
	tx, err := db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	tag, err := tx.Exec(ctx, `
		UPDATE seats SET state = 'sold'
		 WHERE event_id = $1 AND seat_no = ANY($2)
		   AND state = 'held' AND hold_id = $3 AND held_until > now()`,
		eventID, seats, holdID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != int64(len(seats)) {
		return errExpired
	}
	if err := recordSale(ctx, tx, eventID, holdID, seats); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func recordSale(ctx context.Context, tx pgx.Tx, eventID int, holdID string, seats []int32) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO sales (event_id, seat_no, hold_id)
		SELECT $1, unnest($2::int[]), $3`, eventID, seats, holdID)
	return err
}
