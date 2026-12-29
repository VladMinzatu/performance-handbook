// loadgen simulates an on-sale. Buyers arrive at a constant rate whether or
// not earlier ones have been served (open loop), and latency counts from the
// moment a buyer was due to arrive. A slow server therefore can't slow the
// test down and hide its own queue.
//
// Each buyer asks for 1-4 seats, then does one of three things:
//   - pays in time (after 10-60% of the hold TTL)
//   - walks away (ABANDON percent)
//   - pays too late, after the hold has expired (LATE percent)
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math/rand/v2"
	"net/http"
	"os"
	"slices"
	"strconv"
	"sync"
	"time"
)

var (
	target   = env("TARGET", "http://boxoffice:8080")
	rate     = envInt("RATE", 200)
	seats    = envInt("SEATS", 20000)
	abandon  = envInt("ABANDON", 20)
	late     = envInt("LATE", 10)
	duration = envDuration("DURATION", 30*time.Second)
	ttl      = envDuration("HOLD_TTL", 5*time.Second)
	slo      = envDuration("SLO", 300*time.Millisecond)
	client   = &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{MaxIdleConnsPerHost: 4096}}
)

type window struct {
	mu                               sync.Mutex
	hold, avail                      []time.Duration // latencies of answered requests
	held, soldOut, busy, failed, bad int
	paid, expired, payFailed         int
}

func (w *window) add(f func(*window)) { w.mu.Lock(); f(w); w.mu.Unlock() }

func main() {
	waitUp()
	code, body, err := post(fmt.Sprintf("/admin/reset?seats=%d", seats), nil)
	if err != nil || code != 200 {
		log.Fatalf("reset failed: code=%d err=%v %s", code, err, body)
	}
	fmt.Printf("on sale: %d seats, %d buyers/s for %s, %d%% abandon, %d%% pay late, hold TTL %s\n\n",
		seats, rate, duration, abandon, late, ttl)

	var cur, total window
	var buyers sync.WaitGroup
	start := time.Now()
	stopReport := make(chan struct{})
	go func() {
		for i := 1; ; i++ {
			select {
			case <-stopReport:
				return
			case <-time.After(time.Until(start.Add(time.Duration(i) * 5 * time.Second))):
				cur.mu.Lock()
				fmt.Printf("t=%3ds held=%4d sold_out=%4d no_conn=%4d | hold p50=%-7s p99=%-7s | availability p99=%s\n",
					i*5, cur.held, cur.soldOut, cur.busy, pct(cur.hold, 50), pct(cur.hold, 99), pct(cur.avail, 99))
				cur.hold, cur.avail, cur.held, cur.soldOut, cur.busy = nil, nil, 0, 0, 0
				cur.mu.Unlock()
			}
		}
	}()
	both := func(f func(*window)) { cur.add(f); total.add(f) }

	// The bystander: 20 availability checks per second.
	go func() {
		for i := 0; time.Since(start) < duration; i++ {
			due := start.Add(time.Duration(i) * 50 * time.Millisecond)
			time.Sleep(time.Until(due))
			go func() {
				resp, err := client.Get(target + "/availability")
				if err == nil {
					io.Copy(io.Discard, resp.Body)
					resp.Body.Close()
				}
				d := time.Since(due)
				both(func(w *window) { w.avail = append(w.avail, d) })
			}()
		}
	}()

	n := int(duration.Seconds() * float64(rate))
	for i := range n {
		due := start.Add(time.Duration(i) * time.Second / time.Duration(rate))
		time.Sleep(time.Until(due))
		buyers.Add(1)
		go func() {
			defer buyers.Done()
			buyer(i, due, both)
		}()
	}
	buyers.Wait()
	close(stopReport)
	time.Sleep(ttl) // let the last holds run out before the audit
	summary(&total, n)
}

func buyer(i int, due time.Time, both func(func(*window))) {
	id := fmt.Sprintf("buyer-%06d", i)
	code, body, err := post("/holds", map[string]any{"hold_id": id, "n": 1 + rand.IntN(4)})
	lat := time.Since(due)
	both(func(w *window) {
		w.hold = append(w.hold, lat)
		answered := false
		switch {
		case err != nil:
			w.failed++
		case code == 200:
			w.held++
			answered = true
		case code == 409:
			w.soldOut++
			answered = true
		case code == 503:
			w.busy++
		default:
			w.failed++
		}
		if !answered || lat > slo {
			w.bad++
		}
	})
	if err != nil || code != 200 {
		return
	}
	var h struct {
		Seats []int32 `json:"seats"`
	}
	if json.Unmarshal(body, &h) != nil {
		return
	}
	switch dice := rand.IntN(100); {
	case dice < abandon:
		return
	case dice < abandon+late:
		time.Sleep(ttl + time.Second + rand.N(2*time.Second))
	default:
		time.Sleep(ttl/10 + rand.N(ttl/2))
	}
	code, _, err = post("/payments", map[string]any{"hold_id": id, "seats": h.Seats})
	both(func(w *window) {
		switch {
		case err == nil && code == 200:
			w.paid++
		case err == nil && code == 410:
			w.expired++
		default:
			w.payFailed++
		}
	})
}

func summary(t *window, n int) {
	resp, err := client.Get(target + "/admin/audit")
	if err != nil {
		log.Fatal(err)
	}
	defer resp.Body.Close()
	var a map[string]int
	if err := json.NewDecoder(resp.Body).Decode(&a); err != nil {
		log.Fatal(err)
	}
	fmt.Printf("\nSLI     holds answered within %s: %.1f%% of %d\n", slo, 100*float64(n-t.bad)/float64(n), n)
	fmt.Printf("holds   held=%d sold_out=%d no_conn=%d failed=%d (%.0f holds/s) p50=%s p99=%s\n",
		t.held, t.soldOut, t.busy, t.failed, float64(t.held)/duration.Seconds(), pct(t.hold, 50), pct(t.hold, 99))
	fmt.Printf("reads   availability p50=%s p99=%s\n", pct(t.avail, 50), pct(t.avail, 99))
	fmt.Printf("pay     paid=%d rejected_expired=%d failed=%d\n", t.paid, t.expired, t.payFailed)
	fmt.Printf("audit   sold=%d of %d, free=%d, lapsed holds=%d, SOLD TWICE=%d\n",
		a["sold"], seats, a["free"], a["held_expired"], a["sold_twice"])
}

func waitUp() {
	for range 60 {
		if resp, err := client.Get(target + "/"); err == nil {
			resp.Body.Close()
			return
		}
		time.Sleep(time.Second)
	}
	log.Fatal("boxoffice did not come up within 60s")
}

func post(path string, v any) (int, []byte, error) {
	b, _ := json.Marshal(v)
	resp, err := client.Post(target+path, "application/json", bytes.NewReader(b))
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	return resp.StatusCode, body, err
}

func pct(d []time.Duration, p int) time.Duration {
	if len(d) == 0 {
		return 0
	}
	s := slices.Clone(d)
	slices.Sort(s)
	v := s[min(len(s)-1, len(s)*p/100)]
	if v > 100*time.Millisecond {
		return v.Round(time.Millisecond)
	}
	return v.Round(100 * time.Microsecond)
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
