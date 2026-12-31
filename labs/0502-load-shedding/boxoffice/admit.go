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
	slots   chan struct{} // one per database connection
	waiting atomic.Int64
	maxWait time.Duration
}

// newAdmission is called once at startup. conns is the size of the database
// pool, maxQueue is the MAX_QUEUE knob, maxWait is the MAX_WAIT knob.
func newAdmission(conns, maxQueue int, maxWait time.Duration) *admission {
	return &admission{slots: make(chan struct{}, conns), maxWait: maxWait}
}

// enter blocks until the request may use the database. The caller must call
// leave when it is done. ok is false if the request is turned away.
func (a *admission) enter(k kind) (leave func(), ok bool) {
	a.waiting.Add(1)
	defer a.waiting.Add(-1)
	select {
	case a.slots <- struct{}{}:
		return func() { <-a.slots }, true
	case <-time.After(a.maxWait):
		return nil, false
	}
}

// load reports how many requests are running and how many wait, for the log.
func (a *admission) load() (running, waiting int) {
	return len(a.slots), int(a.waiting.Load())
}
