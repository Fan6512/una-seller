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
	buf := make([]byte, 32<<10)
	remaining := maxBytes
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
		n, emptyReads := 0, 0
		for n <= remaining {
			if n == len(buf) {
				larger := make([]byte, remaining+1)
				copy(larger, buf)
				buf = larger
			}
			var got int
			got, err = body.Read(buf[n:min(len(buf), remaining+1)])
			n += got
			if got == 0 {
				emptyReads++
			} else {
				emptyReads = 0
			}
			if err != nil || emptyReads >= 8 || req.Err() != nil {
				break
			}
		}
		raw := bytes.Trim(buf[:n], " \t\r\n")
		_ = body.Close()
		requestErr := req.Err()
		cancel()
		if err != io.EOF || requestErr != nil || n > remaining || ctx.Err() != nil || !uniqueJSONFields(raw) {
			return nil, ErrInvalid
		}
		remaining -= n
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
			if ctx.Err() != nil {
				return nil, ErrInvalid
			}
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
	key := refreshKey{r, owner, accountID, warehouseID, revision}
	return stockRounds.run(ctx, key, func() (Lease, error) {
		return r.runWarehouseRound(ctx, owner, accountID, warehouseID, revision, read)
	})
}

func (r *Repository) runWarehouseRound(ctx context.Context, owner, accountID, warehouseID string, revision int64, read pageReader) (Lease, error) {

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

// uniqueJSONFields rejects duplicate object members, including escaped aliases,
// before typed decoding. Bounded depth protects the scanner from nesting bombs.
func uniqueJSONFields(raw []byte) bool {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var value func(int) bool
	value = func(depth int) bool {
		if depth > 8 {
			return false
		}
		token, err := dec.Token()
		if err != nil {
			return false
		}
		switch token {
		case json.Delim('{'):
			seen := make(map[string]bool)
			for dec.More() {
				key, err := dec.Token()
				k, ok := key.(string)
				if err != nil || !ok || seen[k] || !allowedPageField(depth, k) {
					return false
				}
				seen[k] = true
				if !value(depth + 1) {
					return false
				}
			}
			end, err := dec.Token()
			return err == nil && end == json.Delim('}')
		case json.Delim('['):
			if depth != 1 {
				return false
			}
			for n := 0; dec.More(); n++ {
				if n >= 100 {
					return false
				}
				if !value(depth + 1) {
					return false
				}
			}
			end, err := dec.Token()
			return err == nil && end == json.Delim(']')
		case json.Delim('}'), json.Delim(']'):
			return false
		default:
			return true
		}
	}
	if !value(0) {
		return false
	}
	_, err := dec.Token()
	return errors.Is(err, io.EOF)
}

// The normalized envelope accepts only exact field spellings at each level.
// In particular, encoding/json's case-insensitive aliases cannot override stock.
func allowedPageField(depth int, key string) bool {
	switch depth {
	case 0:
		return key == "page" || key == "total" || key == "rows"
	case 2:
		switch key {
		case "goodsId", "goodsSkuId", "stock", "available", "locked", "onWay":
			return true
		}
	}
	return false
}
