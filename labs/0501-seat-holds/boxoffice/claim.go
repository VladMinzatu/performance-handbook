package main

// THIS IS THE FILE YOU FIX. It works, and a code review might let it
// through, but it has three problems:
//
//  1. pickSeats makes every buyer queue behind the same rows.
//  2. An abandoned hold is never given back: held_until is written, never read.
//  3. confirm believes whatever the client sends. That is harmless until you
//     fix (2). Then it sells seats twice.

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

// Original:
// func pickSeats(ctx context.Context, tx pgx.Tx, eventID, n int) ([]int32, error) {
// 	rows, err := tx.Query(ctx, `
// 		SELECT seat_no
// 		  FROM seats
// 		 WHERE event_id = $1
// 		   AND state <> 'sold'
// 		   AND state = 'free'
// 		 ORDER BY seat_no
// 		 LIMIT $2
// 		   FOR UPDATE`, eventID, n)
// 	if err != nil {
// 		return nil, err
// 	}
// 	return pgx.CollectRows(rows, pgx.RowTo[int32])
// }

// confirm turns a hold into a sale once the buyer has paid. Return errExpired
// if the buyer no longer owns every one of these seats.
func confirm(ctx context.Context, db *pgxpool.Conn, eventID int, holdID string, seats []int32) error {
	tx, err := db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	res, err := tx.Exec(ctx, `
		UPDATE seats SET state = 'sold'
		 WHERE event_id = $1 AND seat_no = ANY($2)
		   AND state = 'held' AND hold_id = $3 AND held_until > now()`,
		eventID, seats, holdID)
	if err != nil {
		return err
	}
	if res.RowsAffected() != int64(len(seats)) {
		return errExpired
	}
	if err := recordSale(ctx, tx, eventID, holdID, seats); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// Original:
// func confirm(ctx context.Context, db *pgxpool.Conn, eventID int, holdID string, seats []int32) error {
// 	tx, err := db.Begin(ctx)
// 	if err != nil {
// 		return err
// 	}
// 	defer tx.Rollback(ctx)

//		_, err = tx.Exec(ctx, `
//			UPDATE seats SET state = 'sold'
//			 WHERE event_id = $1 AND seat_no = ANY($2)`,
//			eventID, seats)
//		if err != nil {
//			return err
//		}
//		if err := recordSale(ctx, tx, eventID, holdID, seats); err != nil {
//			return err
//		}
//		return tx.Commit(ctx)
//	}
func recordSale(ctx context.Context, tx pgx.Tx, eventID int, holdID string, seats []int32) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO sales (event_id, seat_no, hold_id)
		SELECT $1, unnest($2::int[]), $3`, eventID, seats, holdID)
	return err
}
