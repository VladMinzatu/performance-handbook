// loadgen simulates an on-sale that is too popular. Buyers arrive at a constant
// rate whether or not earlier ones have been served (open loop), and latency
// counts from the moment a buyer was due to arrive. A slow server therefore
// can't slow the test down and hide its own queue.
//
// Each buyer asks once for 1-4 seats. A buyer who is turned away leaves and
// does not retry. A buyer who gets seats either walks away (ABANDON percent)
// or tries once to pay for them, after 10-60% of the hold TTL.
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
	rate     = envInt("RATE", 1000)
	burst    = envInt("BURST", 1) // buyers who arrive at the same instant
	seats    = envInt("SEATS", 20000)
	abandon  = envInt("ABANDON", 20)
	duration = envDuration("DURATION", 30*time.Second)
	ttl      = envDuration("HOLD_TTL", 5*time.Second)
	slo      = envDuration("SLO", 300*time.Millisecond)
	client   = &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{MaxIdleConnsPerHost: 4096}}
)

// tally counts what happened to one kind of request. A request is accepted if
// the service did the work, even if the answer was "sold out" or "expired".
type tally struct {
	ok, no        []time.Duration // latencies of accepted and refused requests
	inTime, error int
}

func (t *tally) add(code int, err error, lat time.Duration) {
	switch {
	case err == nil && (code == 200 || code == 409 || code == 410):
		t.ok = append(t.ok, lat)
		if lat <= slo {
			t.inTime++
		}
	case err == nil && code == 503:
		t.no = append(t.no, lat)
	default:
		t.error++
	}
}

func (t *tally) total() int { return len(t.ok) + len(t.no) + t.error }

type window struct {
	mu              sync.Mutex
	hold, pay, read tally
}

func main() {
	waitUp()
	code, body, err := post(fmt.Sprintf("/admin/reset?seats=%d", seats), nil)
	if err != nil || code != 200 {
		log.Fatalf("reset failed: code=%d err=%v %s", code, err, body)
	}
	fmt.Printf("on sale: %d seats, %d buyers/s in groups of %d for %s, %d%% abandon, hold TTL %s\n\n",
		seats, rate, burst, duration, abandon, ttl)

	var cur, total window
	both := func(f func(*window)) {
		for _, w := range []*window{&cur, &total} {
			w.mu.Lock()
			f(w)
			w.mu.Unlock()
		}
	}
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
				fmt.Printf("t=%3ds holds: accepted=%4d p50=%-7s p99=%-7s refused=%4d in %-7s | payments: accepted=%3d p99=%-7s refused=%3d\n",
					i*5, len(cur.hold.ok), pct(cur.hold.ok, 50), pct(cur.hold.ok, 99), len(cur.hold.no), pct(cur.hold.no, 50),
					len(cur.pay.ok), pct(cur.pay.ok, 99), len(cur.pay.no))
				cur.hold, cur.pay, cur.read = tally{}, tally{}, tally{}
				cur.mu.Unlock()
			}
		}
	}()

	// 20 availability checks per second alongside the buyers.
	go func() {
		for i := 0; time.Since(start) < duration; i++ {
			due := start.Add(time.Duration(i) * 50 * time.Millisecond)
			time.Sleep(time.Until(due))
			go func() {
				code := 0
				resp, err := client.Get(target + "/availability")
				if err == nil {
					io.Copy(io.Discard, resp.Body)
					resp.Body.Close()
					code = resp.StatusCode
				}
				lat := time.Since(due)
				both(func(w *window) { w.read.add(code, err, lat) })
			}()
		}
	}()

	n := int(duration.Seconds() * float64(rate))
	for i := range n {
		due := start.Add(time.Duration(i/burst*burst) * time.Second / time.Duration(rate))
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
	summary(&total)
}

func buyer(i int, due time.Time, both func(func(*window))) {
	id := fmt.Sprintf("buyer-%06d", i)
	code, body, err := post("/holds", map[string]any{"hold_id": id, "n": 1 + rand.IntN(4)})
	lat := time.Since(due)
	both(func(w *window) { w.hold.add(code, err, lat) })
	if err != nil || code != 200 {
		return
	}
	var h struct {
		Seats []int32 `json:"seats"`
	}
	if json.Unmarshal(body, &h) != nil || rand.IntN(100) < abandon {
		return
	}
	time.Sleep(ttl/10 + rand.N(ttl/2))
	payDue := time.Now()
	code, _, err = post("/payments", map[string]any{"hold_id": id, "seats": h.Seats})
	lat = time.Since(payDue)
	both(func(w *window) { w.pay.add(code, err, lat) })
}

func summary(t *window) {
	resp, err := client.Get(target + "/admin/audit")
	if err != nil {
		log.Fatal(err)
	}
	defer resp.Body.Close()
	var a map[string]int
	if err := json.NewDecoder(resp.Body).Decode(&a); err != nil {
		log.Fatal(err)
	}
	secs := duration.Seconds()
	fmt.Printf("\nHOLD SLI     accepted holds answered within %s: %.1f%% of %d\n", slo, share(t.hold.inTime, len(t.hold.ok)), len(t.hold.ok))
	fmt.Printf("PAYMENT SLI  payments accepted within %s:       %.1f%% of %d\n", slo, share(t.pay.inTime, t.pay.total()), t.pay.total())
	fmt.Printf("holds        accepted=%.0f/s, in time=%.0f/s, p50=%s p99=%s\n",
		float64(len(t.hold.ok))/secs, float64(t.hold.inTime)/secs, pct(t.hold.ok, 50), pct(t.hold.ok, 99))
	fmt.Printf("refused      holds=%d (%.0f%%) after p50=%s, payments=%d, reads=%d, errors=%d\n",
		len(t.hold.no), share(len(t.hold.no), t.hold.total()), pct(t.hold.no, 50), len(t.pay.no), len(t.read.no),
		t.hold.error+t.pay.error+t.read.error)
	fmt.Printf("audit        sold=%d of %d, sold twice=%d\n", a["sold"], seats, a["sold_twice"])
}

func share(n, of int) float64 {
	if of == 0 {
		return 0
	}
	return 100 * float64(n) / float64(of)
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
