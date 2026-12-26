package procurement

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
)

func TestPUR01B1AIsolatedPageFaults(t *testing.T) {
	const valid = `{"page":1,"total":1,"rows":[{"goodsId":"g","goodsSkuId":"s","available":0,"locked":3,"onWay":5}]}`
	cases := []struct {
		name  string
		pages []string
	}{
		{"valid", []string{valid}},
		{"missing_page", []string{`{"page":1,"total":2,"rows":[{"goodsId":"g","goodsSkuId":"s","available":1}]}`}},
		{"duplicate_page", []string{`{"page":1,"total":2,"rows":[{"goodsId":"g","goodsSkuId":"s","available":1}]}`, `{"page":1,"total":2,"rows":[{"goodsId":"g","goodsSkuId":"t","available":1}]}`}},
		{"duplicate_sku", []string{`{"page":1,"total":2,"rows":[{"goodsId":"g","goodsSkuId":"s","available":1}]}`, `{"page":2,"total":2,"rows":[{"goodsId":"g","goodsSkuId":"s","available":1}]}`}},
		{"page_budget", []string{`{"page":1,"total":4,"rows":[]}`}},
		{"byte_budget", []string{strings.Repeat(" ", (2<<20)+1)}},
		{"missing_available", []string{`{"page":1,"total":1,"rows":[{"goodsId":"g","goodsSkuId":"s"}]}`}},
		{"fraction", []string{`{"page":1,"total":1,"rows":[{"goodsId":"g","goodsSkuId":"s","available":1.5}]}`}},
		{"duplicate_quantity_field", []string{`{"page":1,"total":1,"rows":[{"goodsId":"g","goodsSkuId":"s","available":7,"available":0}]}`}},
		{"duplicate_escaped_field", []string{`{"page":1,"total":1,"rows":[{"goodsId":"g","goodsSkuId":"s","available":7,"availabl\u0065":0}]}`}},
		{"case_alias", []string{`{"page":1,"total":1,"rows":[{"goodsId":"g","goodsSkuId":"s","available":7,"Available":0}]}`}},
		{"overflow", []string{`{"page":1,"total":1,"rows":[{"goodsId":"g","goodsSkuId":"s","available":9223372036854775808}]}`}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			read := func(_ context.Context, page int) (io.ReadCloser, error) {
				if page > len(tc.pages) {
					return nil, io.ErrUnexpectedEOF
				}
				return io.NopCloser(strings.NewReader(tc.pages[page-1])), nil
			}
			rows, err := stageStockPages(context.Background(), read)
			if tc.name == "valid" {
				if err != nil || len(rows) != 1 || rows[0].Available == nil || *rows[0].Available != 0 || rows[0].Locked == nil || *rows[0].Locked != 3 || rows[0].OnWay == nil || *rows[0].OnWay != 5 {
					t.Fatalf("valid stock was altered: %v", err)
				}
				return
			}
			if !errors.Is(err, ErrInvalid) || rows != nil {
				t.Fatalf("invalid partial snapshot returned rows: %v", err)
			}
		})
	}
}

type truncatedPage struct{ *strings.Reader }

func (p truncatedPage) Read(buf []byte) (int, error) {
	n, e := p.Reader.Read(buf)
	if e == io.EOF {
		return n, io.ErrUnexpectedEOF
	}
	return n, e
}
func TestPUR01B1ATruncatedCompleteJSON(t *testing.T) {
	_, err := stageStockPages(context.Background(), func(context.Context, int) (io.ReadCloser, error) {
		return io.NopCloser(truncatedPage{strings.NewReader(`{"page":1,"total":1,"rows":[]}`)}), nil
	})
	if err == nil {
		t.Fatal("truncated body accepted as complete empty snapshot")
	}
}
