package main

// THIS IS THE FILE YOU FIX. It decides who gets one of the database slots, who
// waits for one, and who is turned away. It has three problems:
//
//  1. The line has a time limit but no length limit, and the time limit is far
//     longer than the 300ms promise. Under overload everyone who is served has
//     first waited nearly all of it.
//  2. maxQueue is passed in and ignored.
//  3. A buyer paying for seats they already hold stands in the same line as a
//     buyer who has nothing yet, and is turned away just as easily.

import (
	"sync/atomic"
	"time"
)

// kind is what a request wants: a new hold, to pay for one, or a cheap read.
type kind int

const (
	kindHold kind = iota
	kindPay
	kindRead
)

type admission struct {
	slots    chan struct{} // one per database connection
	waiting  atomic.Int64
	maxQueue int
	maxWait  time.Duration
}

// newAdmission is called once at startup. conns is the size of the database
// pool, maxQueue is the MAX_QUEUE knob, maxWait is the MAX_WAIT knob.
func newAdmission(conns, maxQueue int, maxWait time.Duration) *admission {
	return &admission{slots: make(chan struct{}, conns), maxQueue: maxQueue, maxWait: maxWait}
}

// enter blocks until the request may use the database. The caller must call
// leave when it is done. ok is false if the request is turned away.
func (a *admission) enter(k kind) (leave func(), ok bool) {
	// A free slot: take it. This can't jump the line. While anyone waits, the
	// channel is full, and a slot given back goes straight to the first waiter.
	select {
	case a.slots <- struct{}{}:
		return a.leave, true
	default:
	}
	// Join the line only if there's room. Add first and check the result:
	// "load, compare, add" would let a burst overshoot the limit.
	defer a.waiting.Add(-1)
	if a.waiting.Add(1) > int64(a.maxQueue) {
		return nil, false
	}
	// maxWait stays as a safety net for when the database itself slows down
	// and the line moves slower than it was sized for.
	timer := time.NewTimer(a.maxWait)
	defer timer.Stop()
	select {
	case a.slots <- struct{}{}:
		return a.leave, true
	case <-timer.C:
		return nil, false
	}
}

func (a *admission) leave() { <-a.slots }

// load reports how many requests are running and how many wait, for the log.
func (a *admission) load() (running, waiting int) {
	return len(a.slots), int(a.waiting.Load())
}
