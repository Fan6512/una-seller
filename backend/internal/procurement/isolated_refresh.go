package procurement

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"time"
)

// normalizedStockPage is the isolation harness envelope, not the HXY wire
// contract. No live endpoint or credential is configured in this package.
type normalizedStockPage struct {
	Page  int                  `json:"page"`
	Total int                  `json:"total"`
	Rows  []normalizedStockRow `json:"rows"`
}

type normalizedStockRow struct {
	GoodsID    string          `json:"goodsId"`
	GoodsSKUID string          `json:"goodsSkuId"`
	Stock      json.RawMessage `json:"stock"`
	Available  json.RawMessage `json:"available"`
	Locked     json.RawMessage `json:"locked"`
	OnWay      json.RawMessage `json:"onWay"`
}

type pageReader func(context.Context, int) (io.ReadCloser, error)

func stageStockPages(ctx context.Context, read pageReader) ([]StockRow, error) {
	if read == nil {
		return nil, ErrInvalid
	}
	const maxBytes = 2 << 20
	remaining := int64(maxBytes)
	total := 0
	out := make([]StockRow, 0, 300)
	seen := make(map[string]bool)
	for page := 1; page <= 3; page++ {
		req, cancel := context.WithTimeout(ctx, 3*time.Second)
		body, err := read(req, page)
		if err != nil || body == nil {
			cancel()
			if body != nil {
				_ = body.Close()
			}
			return nil, ErrInvalid
		}
		raw, err := io.ReadAll(io.LimitReader(body, remaining+1))
		_ = body.Close()
		cancel()
		if err != nil || int64(len(raw)) > remaining {
			return nil, ErrInvalid
		}
		remaining -= int64(len(raw))
		var p normalizedStockPage
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&p); err != nil {
			return nil, ErrInvalid
		}
		var trailing any
		if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
			return nil, ErrInvalid
		}
		if p.Page != page || p.Total < page || p.Total > 3 || (total != 0 && p.Total != total) || p.Rows == nil || len(p.Rows) > 100 || (len(p.Rows) == 0 && p.Total > 1) {
			return nil, ErrInvalid
		}
		total = p.Total
		for _, x := range p.Rows {
			if !validID(x.GoodsID) || !validID(x.GoodsSKUID) || seen[x.GoodsSKUID] {
				return nil, ErrInvalid
			}
			seen[x.GoodsSKUID] = true
			q := StockRow{GoodsID: x.GoodsID, GoodsSKUID: x.GoodsSKUID}
			for i, value := range []json.RawMessage{x.Stock, x.Available, x.Locked, x.OnWay} {
				n, err := ParseQuantity(value)
				if err != nil || (i == 1 && n == nil) {
					return nil, ErrInvalid
				}
				switch i {
				case 0:
					q.Stock = n
				case 1:
					q.Available = n
				case 2:
					q.Locked = n
				case 3:
					q.OnWay = n
				}
			}
			out = append(out, q)
		}
		if page == total {
			return out, nil
		}
	}
	return nil, ErrInvalid
}

// refreshIsolatedWarehouse deliberately has no platform client dependency.
// The lease acquisition commits and releases its connection before reading.
// Failed reads stale only the warehouse under the same still-valid lease.
func (r *Repository) refreshIsolatedWarehouse(ctx context.Context, owner, accountID, warehouseID string, revision int64, read pageReader) (Lease, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	lease, err := r.AcquireSyncLease(ctx, owner, accountID, 20*time.Second)
	if err != nil {
		return lease, err
	}
	items, err := stageStockPages(ctx, read)
	if err != nil {
		cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		defer stop()
		return lease, errors.Join(err, r.PublishWarehouseSnapshot(cleanup, owner, accountID, warehouseID, lease, revision, nil, false))
	}
	return lease, r.PublishWarehouseSnapshot(ctx, owner, accountID, warehouseID, lease, revision, items, true)
}
