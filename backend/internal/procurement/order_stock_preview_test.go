package procurement

import (
	"math"
	"testing"
	"time"
)

func TestSpecialWarehouse(t *testing.T) {
	now := time.Now()
	n := int64(3)
	a := stockDemand{"1", "g", "01", 2, StockRow{WarehouseID: "w", GoodsID: "g", GoodsSKUID: "01", Available: &n, UsableNow: true, Status: "current", ObservedAt: now, AuthRevision: 1, WarehouseRevision: 2, SyncEpoch: 3}}
	b := a
	b.line = "2"
	run := func(x ...stockDemand) (map[string]stockBalance, error) { return previewWarehouse("w", 1, now, x) }
	got, err := run(a, b)
	if err != nil || got["01"].required != 4 || *got["01"].available != 3 {
		t.Fatal(got, err)
	}
	n = 0
	got, err = run(a)
	if err != nil || *got["01"].available != 0 {
		t.Fatal("explicit zero")
	}
	b.observation.UsableNow = false
	for _, pair := range [][]stockDemand{{a, b}, {b, a}} {
		got, err = run(pair...)
		if err != nil || got["01"].available != nil {
			t.Fatal("stale")
		}
	}
	b.observation.AuthRevision++
	if _, err = run(a, b); err != ErrConflict {
		t.Fatal("revision")
	}
	if _, err = run(a, a); err != ErrInvalid {
		t.Fatal("duplicate")
	}
	b = a
	b.line = "2"
	b.quantity = math.MaxInt64
	if _, err = run(a, b); err != ErrInvalid {
		t.Fatal("overflow")
	}
}
