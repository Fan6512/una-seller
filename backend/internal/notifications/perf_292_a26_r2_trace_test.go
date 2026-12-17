package notifications

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

type a26R2TraceRow struct {
	atNS    int64
	action  string
	id      int
	total   int
	active  int
	bg      bool
	holders [8]int
}

// Opt-in bounded test observation. All mutations and timestamps occur
// under the existing gate mutex, before the next dispatch or unlock.
type a26R2Trace struct {
	origin   time.Time
	rows     []a26R2TraceRow
	live     map[*a25CWaiter]int
	limit    int
	overflow bool
}

func a26R2NewGate(origin time.Time, limit int) *a26R1Gate {
	g := &a26R1Gate{trace: &a26R2Trace{origin: origin, rows: make([]a26R2TraceRow, 0, limit), live: make(map[*a25CWaiter]int), limit: limit}}
	g.c.onGrant = func(w *a25CWaiter) { g.trace.add(g, "grant", g.trace.live[w]) }
	return g
}

func (tr *a26R2Trace) add(g *a26R1Gate, action string, id int) {
	at := time.Since(tr.origin).Nanoseconds()
	if len(tr.rows) >= tr.limit {
		tr.overflow = true
		return
	}
	r := a26R2TraceRow{atNS: at, action: action, id: id, total: g.c.total, active: g.c.active, bg: g.bg != nil}
	n := 0
	for w, holder := range tr.live {
		if w.bucket >= 0 {
			if n >= len(r.holders) {
				tr.overflow = true
				return
			}
			r.holders[n] = holder
			n++
		}
	}
	slices.Sort(r.holders[:n])
	tr.rows = append(tr.rows, r)
}

func a26R2TraceCheck(t *testing.T, g *a26R1Gate) {
	t.Helper()
	tr := g.trace
	if tr.overflow || len(tr.live) != 0 {
		t.Fatal("R2 trace overflow or live ownership")
	}
	last := int64(-1)
	live := make(map[int]bool)
	granted := make(map[int]bool)
	for _, r := range tr.rows {
		if r.atNS < last || r.total < 0 || r.total > 8 || r.active < 0 || r.active > 2 {
			t.Fatalf("R2 invalid trace row %+v", r)
		}
		last = r.atNS
		switch r.action {
		case "join":
			if live[r.id] || r.id <= 0 {
				t.Fatal("R2 duplicate or invalid join ID")
			}
			live[r.id] = true
		case "grant":
			if !live[r.id] || granted[r.id] {
				t.Fatal("R2 grant without unique ownership")
			}
			granted[r.id] = true
		case "release", "cancel":
			if !live[r.id] || (r.action == "release" && !granted[r.id]) {
				t.Fatal("R2 release/cancel without ownership")
			}
			delete(live, r.id)
			delete(granted, r.id)
		case "reject_full":
			if r.total != 8 || live[r.id] {
				t.Fatal("R2 full rejection without eight owners")
			}
		case "reject_cancelled", "reject_background":
			if live[r.id] {
				t.Fatal("R2 rejected ID already live")
			}
		default:
			t.Fatal("R2 invalid trace action")
		}
		n, active := 0, 0
		for _, id := range r.holders {
			if id != 0 {
				n++
				if granted[id] {
					active++
				}
				if !live[id] {
					t.Fatal("R2 holder not live")
				}
			}
		}
		if n != r.total || active != r.active || len(live) != r.total+a26R2BoolInt(r.bg) {
			t.Fatalf("R2 trace ownership mismatch %+v live=%d", r, len(live))
		}
	}
	if len(live) != 0 || len(granted) != 0 {
		t.Fatal("R2 trace not drained")
	}
}

func a26R2BoolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func a26R2TraceSave(t *testing.T, name string, tr *a26R2Trace) {
	t.Helper()
	dir := os.Getenv("A25_RAW_DIR")
	if dir == "" {
		t.Fatal("R2 missing raw directory")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	var raw bytes.Buffer
	raw.WriteString("seq,at_ns,action,id,total,active,background,holder1,holder2,holder3,holder4,holder5,holder6,holder7,holder8\n")
	for i, r := range tr.rows {
		fmt.Fprintf(&raw, "%d,%d,%s,%d,%d,%d,%t", i, r.atNS, r.action, r.id, r.total, r.active, r.bg)
		for _, id := range r.holders {
			fmt.Fprintf(&raw, ",%d", id)
		}
		raw.WriteByte('\n')
	}
	data := raw.Bytes()
	if err := os.WriteFile(filepath.Join(dir, name+"-trace.csv"), data, 0600); err != nil {
		t.Fatal(err)
	}
	t.Logf("A26R2 trace_case=%s rows=%d sha256=%x", name, len(tr.rows), sha256.Sum256(data))
}

func TestPERFB1A292A26R2Trace(t *testing.T) {
	ctx, stop := context.WithTimeout(context.Background(), 3*time.Second)
	defer stop()
	g := a26R2NewGate(time.Now(), 128)
	join := func(bucket, id int, bg bool) *a25CWaiter {
		t.Helper()
		w, err := g.joinID(ctx, bucket, bg, id)
		if err != nil {
			t.Fatal(err)
		}
		return w
	}
	wait := func(w *a25CWaiter) func() {
		t.Helper()
		release, err := g.wait(ctx, w)
		if err != nil {
			t.Fatal(err)
		}
		return release
	}
	leader := wait(join(1, 1, false))
	bg := join(0, 10, true)
	cold := join(2, 2, false)
	var queued []*a25CWaiter
	for id := 3; id <= 8; id++ {
		queued = append(queued, join(1, id, false))
	}
	if _, err := g.joinID(ctx, 2, false, 9); !errors.Is(err, errA24IngressFull) {
		t.Fatal("R2 ninth admitted")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := g.wait(cancelled, queued[5]); !errors.Is(err, context.Canceled) {
		t.Fatal("R2 queued cancel")
	}
	leader()
	wait(bg)()
	wait(cold)()
	for _, w := range queued[:5] {
		wait(w)()
	}
	a26R1GateState(t, g, 0, 0, false, false)
	a26R2TraceCheck(t, g)
	found := false
	for _, r := range g.trace.rows {
		if r.action == "reject_full" {
			found = r.id == 9 && r.holders == [8]int{1, 2, 3, 4, 5, 6, 7, 8}
		}
	}
	if !found {
		t.Fatal("R2 exact full owner snapshot missing")
	}
	if os.Getenv("A25_RAW_DIR") != "" {
		a26R2TraceSave(t, "saturation", g.trace)
	}
	t.Log("A26R2 trace mutex_order=PASS full_exact_8=PASS cancel=PASS background_resume=PASS drained=PASS")
}
