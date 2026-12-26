package procurement

import (
	"math"
	"time"
)

// One authorized order and one HXY account/warehouse per preview.
// The caller must bind each ListMappedStock result to its confirmed order
// line before calling. No reservation, pricing or order mutation occurs.
type stockDemand struct {
	line, goods, sku string
	quantity         int64
	observation      StockRow
}
type stockBalance struct {
	required  int64
	available *int64
}

func previewWarehouse(warehouse string, authRevision int64, now time.Time, lines []stockDemand) (map[string]stockBalance, error) {
	if !validID(warehouse) || authRevision <= 0 || len(lines) == 0 || len(lines) > 500 {
		return nil, ErrInvalid
	}
	seen := map[string]bool{}
	first := map[string]StockRow{}
	balances := map[string]stockBalance{}
	var revision int64
	for _, d := range lines {
		r := d.observation
		if !validID(d.line) || seen[d.line] || !validID(d.goods) || !validID(d.sku) || d.quantity <= 0 {
			return nil, ErrInvalid
		}
		seen[d.line] = true
		if warehouse != r.WarehouseID || d.goods != r.GoodsID || d.sku != r.GoodsSKUID || authRevision != r.AuthRevision || r.WarehouseRevision <= 0 || revision != 0 && revision != r.WarehouseRevision {
			return nil, ErrConflict
		}
		revision = r.WarehouseRevision
		b := balances[d.sku]
		if d.quantity > math.MaxInt64-b.required {
			return nil, ErrInvalid
		}
		b.required += d.quantity
		if prev, ok := first[d.sku]; ok {
			if prev.GoodsID != r.GoodsID || prev.SyncEpoch != r.SyncEpoch || !prev.ObservedAt.Equal(r.ObservedAt) {
				return nil, ErrConflict
			}
		} else {
			first[d.sku] = r
		}
		if !r.UsableNow || r.Status != "current" || r.SyncEpoch <= 0 || r.Available == nil || *r.Available < 0 || r.ObservedAt.After(now) || now.Sub(r.ObservedAt) > 5*time.Minute {
			b.available = nil
		} else if b.required == d.quantity {
			n := *r.Available
			b.available = &n
		} else if b.available != nil && *b.available != *r.Available {
			return nil, ErrConflict
		}
		balances[d.sku] = b
	}
	return balances, nil
}
