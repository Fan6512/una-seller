package procurement

import (
	"context"
	"fmt"
	"io"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestPUR01B1ARefreshBound(t *testing.T) {
	g := newRefreshGate()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	release := make(chan struct{})
	started := make(chan bool, 2)
	joined := make(chan Lease, 10)
	done := make(chan error, 10)
	launch := func(i int) {
		go func() {
			result, e := g.run(ctx, refreshKey{account: fmt.Sprint(i)}, func() (Lease, error) {
				select {
				case started <- true:
				default:
				}
				select {
				case <-release:
				case <-ctx.Done():
					return Lease{}, ctx.Err()
				}
				return Lease{}, nil
			})
			if result.Joined {
				joined <- result
			}
			done <- e
		}()
	}
	launch(0)
	launch(1)
	for i := 0; i < 2; i++ {
		select {
		case <-started:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	launch(0)
	for i := 2; i < 9; i++ {
		launch(i)
	}
	for {
		g.mu.Lock()
		n := g.queued
		g.mu.Unlock()
		if n == 8 {
			break
		}
		if ctx.Err() != nil {
			t.Fatal("queue")
		}
		runtime.Gosched()
	}
	for _, k := range []string{"0", "9"} {
		if _, err := g.run(ctx, refreshKey{account: k}, nil); err != errRefreshBusy {
			t.Fatal(err)
		}
	}
	close(release)
	for i := 0; i < 10; i++ {
		if e := <-done; e != nil {
			t.Fatal(e)
		}
	}
	if len(joined) != 1 || <-joined != (Lease{Joined: true}) {
		t.Fatal("joined caller must receive only completion")
	}
	if len(g.accounts) != 0 || g.queued != 0 || len(g.slots) != 0 || len(started) != 2 {
		t.Fatal("gate leaked")
	}
}
func TestPUR01B1AStagingBudget(t *testing.T) {
	pages := make([]string, 3)
	for page := 1; page <= 3; page++ {
		var entries []string
		for i := 0; i < 100; i++ {
			entries = append(entries, fmt.Sprintf(`{"goodsId":"%s","goodsSkuId":"%s%03d","stock":99,"available":0,"locked":1,"onWay":2}`, strings.Repeat("a", 128), strings.Repeat("b", 125), page*100+i))
		}
		pages[page-1] = fmt.Sprintf(`{"page":%d,"total":3,"rows":[%s]}`, page, strings.Join(entries, ","))
	}
	pages[2] += strings.Repeat(" ", (2<<20)-len(pages[0])-len(pages[1])-len(pages[2]))
	read := func(_ context.Context, p int) (io.ReadCloser, error) {
		return io.NopCloser(strings.NewReader(pages[p-1])), nil
	}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	rows, err := stageStockPages(context.Background(), read)
	runtime.ReadMemStats(&after)
	if err != nil || len(rows) != 300 {
		t.Fatal(err)
	}
	used := after.TotalAlloc - before.TotalAlloc
	t.Logf("300 rows / 2 MiB, process allocation delta %d bytes", used)
	if used > 8<<20 {
		t.Fatal("fixture exceeded 8 MiB")
	}
}
