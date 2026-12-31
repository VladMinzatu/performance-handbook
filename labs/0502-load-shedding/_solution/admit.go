package main

// Reference solution for boxoffice/admit.go. Try your own first.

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

const (
	// Slots that new holds can never take. Payments need about 150/s x 5ms,
	// so less than one slot on average. Two leaves room for bursts.
	reserved = 2
	// Payments and reads take a few ms each, so a line of 50 is still short.
	otherQueue = 50
)

// gate is a fixed number of slots with a line of limited length in front.
type gate struct {
	slots    chan struct{}
	waiting  atomic.Int64
	maxQueue int64
	maxWait  time.Duration
}

func newGate(slots, maxQueue int, maxWait time.Duration) *gate {
	return &gate{slots: make(chan struct{}, slots), maxQueue: int64(maxQueue), maxWait: maxWait}
}

func (g *gate) leave() { <-g.slots }

func (g *gate) enter() (leave func(), ok bool) {
	// A free slot: take it. This can't jump the line. While anyone waits, the
	// channel is full, and a slot given back goes straight to the first waiter.
	select {
	case g.slots <- struct{}{}:
		return g.leave, true
	default:
	}
	// Join the line only if there's room. Add first and check the result:
	// "load, compare, add" would let a burst overshoot the limit.
	defer g.waiting.Add(-1)
	if g.waiting.Add(1) > g.maxQueue {
		return nil, false
	}
	// maxWait stays as a safety net for when the database itself slows down
	// and the line moves slower than it was sized for.
	timer := time.NewTimer(g.maxWait)
	defer timer.Stop()
	select {
	case g.slots <- struct{}{}:
		return g.leave, true
	case <-timer.C:
		return nil, false
	}
}

// admission keeps new holds away from the last few slots, so that a buyer who
// already has seats can always pay for them.
type admission struct {
	holds, others *gate
}

func newAdmission(conns, maxQueue int, maxWait time.Duration) *admission {
	return &admission{
		holds:  newGate(conns-reserved, maxQueue, maxWait),
		others: newGate(reserved, otherQueue, maxWait),
	}
}

func (a *admission) enter(k kind) (leave func(), ok bool) {
	if k == kindHold {
		return a.holds.enter()
	}
	return a.others.enter()
}

func (a *admission) load() (running, waiting int) {
	return len(a.holds.slots) + len(a.others.slots),
		int(a.holds.waiting.Load() + a.others.waiting.Load())
}
