package procurement

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func hxyPilotExample(t *testing.T) (hxyOrderEvidence, []hxyOrderPage) {
	t.Helper()
	s, pages := hxyExample(t)
	store := hxyCoreStore{s.owner, s.store, "CBT-PARENT", s.seller, s.site, s.logistic}
	e := hxyOrderEvidence{
		core:     hxyCoreOrder{store, s.order, s.storeGeneration, hxyOrderReferences{"DOM-TEST", "BUY-TEST"}},
		account:  Account{ID: s.account, OwnerUserID: s.owner, Status: "active", CanonicalTenant: &s.tenant, ExternalAccountID: &s.externalAccount, AuthRevision: s.authRevision, CredentialRevision: s.credentialRevision},
		merchant: hxyMerchantShop{store: store, account: s.account, tenant: s.tenant, customer: s.customer, externalAccount: s.externalAccount, shop: "SHOP", platformShop: s.platformShop, storeGeneration: s.storeGeneration, bindingRevision: 3, authRevision: 1, credentialRevision: 2},
		approval: hxyOrderFence{scope: s, parentSeller: store.parentSeller, shop: "SHOP", bindingRevision: 3, approvalRevision: 4, validThrough: time.Now().Add(time.Minute)},
	}
	return e, pages
}

func TestHXYOrderRoundScope(t *testing.T) {
	same := "other"
	cases := map[string]func(*hxyOrderEvidence){
		"missing independent binding": func(e *hxyOrderEvidence) { e.merchant = hxyMerchantShop{} },
		"display name not a binding": func(e *hxyOrderEvidence) {
			e.account.AccountName = e.merchant.platformShop
			e.merchant.platformShop = ""
		},
		"Core owner":          func(e *hxyOrderEvidence) { e.core.store.owner = "other" },
		"Core store":          func(e *hxyOrderEvidence) { e.core.store.store = "other" },
		"Core parent":         func(e *hxyOrderEvidence) { e.core.store.parentSeller = "other" },
		"Core child":          func(e *hxyOrderEvidence) { e.core.store.childSeller = "other" },
		"Core generation":     func(e *hxyOrderEvidence) { e.core.storeGeneration = "other" },
		"Core site":           func(e *hxyOrderEvidence) { e.core.store.site = "other" },
		"Core logistic":       func(e *hxyOrderEvidence) { e.core.store.logistic = "other" },
		"Core order":          func(e *hxyOrderEvidence) { e.core.order = "123" },
		"wrong local refs":    func(e *hxyOrderEvidence) { e.core.refs.domestic = " " },
		"account owner":       func(e *hxyOrderEvidence) { e.account.OwnerUserID = "other" },
		"account id":          func(e *hxyOrderEvidence) { e.account.ID = "other" },
		"revoked":             func(e *hxyOrderEvidence) { e.account.Status = "disconnected" },
		"account tenant":      func(e *hxyOrderEvidence) { e.account.CanonicalTenant = &same },
		"external account":    func(e *hxyOrderEvidence) { e.account.ExternalAccountID = &same },
		"nil account":         func(e *hxyOrderEvidence) { e.account.ExternalAccountID = nil },
		"auth revision":       func(e *hxyOrderEvidence) { e.account.AuthRevision++ },
		"credential revision": func(e *hxyOrderEvidence) { e.account.CredentialRevision++ },
		"customer id":         func(e *hxyOrderEvidence) { e.merchant.customer = "other" },
		"platform shop":       func(e *hxyOrderEvidence) { e.merchant.platformShop = "other" },
		"shop":                func(e *hxyOrderEvidence) { e.merchant.shop = "other" },
		"binding revision":    func(e *hxyOrderEvidence) { e.merchant.bindingRevision++ },
		"no approval":         func(e *hxyOrderEvidence) { e.approval = hxyOrderFence{} },
		"expired":             func(e *hxyOrderEvidence) { e.approval.validThrough = time.Now().Add(-time.Minute) },
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			e, _ := hxyPilotExample(t)
			r, err := newHXYOrderRound(e)
			if err != nil {
				t.Fatal(err)
			}
			change(&e)
			if got, err := newHXYOrderRound(e); got != nil || err != ErrConflict {
				t.Fatalf("invalid starting scope %v", err)
			}
			p, err := r.run(context.Background(), func(context.Context) (hxyOrderEvidence, error) { return e, nil }, func(context.Context, hxyOrderRequest) (int, io.ReadCloser, error) {
				t.Fatal("unauthorized read")
				return 0, nil, nil
			})
			if err != ErrConflict || p != (hxyOrderProjection{}) {
				t.Fatalf("invalid continuing scope %v", err)
			}
		})
	}
}

func TestHXYOrderRoundRead(t *testing.T) {
	for _, when := range []int{0, 1, 2, 3, 4, 5, 6, 7} {
		t.Run([]string{"complete", "before1", "before2", "before3", "before4", "before5", "before6", "final"}[when], func(t *testing.T) {
			e, pages := hxyPilotExample(t)
			r, err := newHXYOrderRound(e)
			if err != nil {
				t.Fatal(err)
			}
			checks, reads := 0, 0
			verify := func(context.Context) (hxyOrderEvidence, error) {
				checks++
				v := e
				if when == checks {
					v.approval.approvalRevision++
				}
				return v, nil
			}
			read := func(ctx context.Context, q hxyOrderRequest) (int, io.ReadCloser, error) {
				if reads >= 6 || q != pages[reads].request {
					t.Fatal("unexpected order or tab")
				}
				d, ok := ctx.Deadline()
				if !ok || time.Until(d) > hxyPilotPageTimeout {
					t.Fatal("missing deadline")
				}
				b := pages[reads].body
				reads++
				return 200, io.NopCloser(bytes.NewReader(b)), nil
			}
			p, err := r.run(context.Background(), verify, read)
			if when == 0 {
				if err != nil || reads != 6 || checks != 7 || p.domesticTracking != "match" || p.officialShipment != "not_provided" {
					t.Fatalf("incomplete %v", err)
				}
			} else if err != ErrConflict || p != (hxyOrderProjection{}) || checks != when || reads != when-1 {
				t.Fatalf("gate %d: reads %d checks %d err %v", when, reads, checks, err)
			}
			old := reads
			if _, err = r.run(context.Background(), verify, read); err != ErrConflict || old != reads {
				t.Fatal("reused round")
			}
		})
	}
}

type hxyPilotStream struct {
	io.Reader
	closed   int
	closeErr error
}

func (s *hxyPilotStream) Close() error { s.closed++; return s.closeErr }

type hxyNoProgress struct{}

func (hxyNoProgress) Read([]byte) (int, error) { return 0, nil }

func TestHXYOrderRoundFailure(t *testing.T) {
	private := errors.New("private provider data")
	for _, name := range []string{"resolve", "read", "nil stream", "redirect", "429", "oversize", "no progress", "bad envelope", "wrong vendor shop", "missing vendor shop", "bad identity", "close", "cancel after read", "cancel after resolve", "final refs changed", "all empty"} {
		t.Run(name, func(t *testing.T) {
			e, pages := hxyPilotExample(t)
			r, _ := newHXYOrderRound(e)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			reads, checks, closes := 0, 0, 0
			streams := []*hxyPilotStream{}
			resolve := func(context.Context) (hxyOrderEvidence, error) {
				checks++
				if name == "resolve" {
					return e, private
				}
				if name == "cancel after resolve" {
					cancel()
				}
				if name == "final refs changed" && checks == 7 {
					e.core.refs.domestic = "DOM-NEW"
				}
				return e, nil
			}
			p, err := r.run(ctx, resolve, func(_ context.Context, q hxyOrderRequest) (int, io.ReadCloser, error) {
				i := reads
				reads++
				p := pages[i]
				if name == "nil stream" {
					return 200, nil, nil
				}
				s := &hxyPilotStream{Reader: bytes.NewReader(p.body)}
				streams = append(streams, s)
				switch name {
				case "read":
					return 0, s, private
				case "redirect":
					return 302, s, nil
				case "429":
					return 429, s, nil
				case "oversize":
					s.Reader = strings.NewReader(strings.Repeat("a", hxyPageLimit+1))
				case "no progress":
					s.Reader = hxyNoProgress{}
				case "bad envelope":
					s.Reader = strings.NewReader("{}")
				case "wrong vendor shop":
					if i == 2 {
						s.Reader = strings.NewReader(strings.ReplaceAll(string(p.body), `"shopId": "SHOP"`, `"shopId":"OTHER"`))
					}
				case "missing vendor shop":
					if i == 2 {
						s.Reader = strings.NewReader(strings.ReplaceAll(string(p.body), `"shopId": "SHOP"`, `"unused":"IGNORE"`))
					}
				case "bad identity":
					if i == 2 {
						s.Reader = strings.NewReader(strings.ReplaceAll(string(p.body), e.merchant.platformShop, "OTHER"))
					}
				case "close":
					s.closeErr = private
				case "cancel after read":
					cancel()
				case "all empty":
					s.Reader = strings.NewReader(hxyEmpty)
				}
				return 200, s, nil
			})
			for _, s := range streams {
				if s.closed != 1 {
					t.Fatal("unclosed stream")
				}
				closes++
			}
			want := 1
			switch name {
			case "resolve", "cancel after resolve":
				want = 0
			case "bad identity", "wrong vendor shop", "missing vendor shop":
				want = 3
			case "all empty", "final refs changed":
				want = 6
			}
			if reads != want || p != (hxyOrderProjection{}) || err == nil || strings.Contains(err.Error(), "private") || (closes != reads && name != "nil stream") {
				t.Fatalf("reads %d closes %d err %v", reads, closes, err)
			}
			if (err == errHXYOrderNotObserved) != (name == "all empty") {
				t.Fatalf("wrong absence classification: %v", err)
			}
		})
	}
}

func TestHXYOrderRoundConcurrentUse(t *testing.T) {
	e, pages := hxyPilotExample(t)
	r, _ := newHXYOrderRound(e)
	var reads, ok, denied atomic.Int32
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := r.run(context.Background(), func(context.Context) (hxyOrderEvidence, error) { return e, nil }, func(context.Context, hxyOrderRequest) (int, io.ReadCloser, error) {
				i := int(reads.Add(1) - 1)
				if i >= 6 {
					return 429, nil, nil
				}
				return 200, io.NopCloser(bytes.NewReader(pages[i].body)), nil
			})
			if err == nil {
				ok.Add(1)
			} else if err == ErrConflict {
				denied.Add(1)
			}
		}()
	}
	wg.Wait()
	if ok.Load() != 1 || denied.Load() != 7 || reads.Load() != 6 {
		t.Fatal("concurrent reuse")
	}
}

func TestHXYOrderRoundDeadlines(t *testing.T) {
	for _, which := range []string{"page", "whole round", "approval expires"} {
		t.Run(which, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e, pages := hxyPilotExample(t)
				if which == "approval expires" {
					e.approval.validThrough = time.Now().Add(2 * time.Second)
				}
				r, err := newHXYOrderRound(e)
				if err != nil {
					t.Fatal(err)
				}
				reads := 0
				p, err := r.run(context.Background(), func(context.Context) (hxyOrderEvidence, error) { return e, nil }, func(ctx context.Context, _ hxyOrderRequest) (int, io.ReadCloser, error) {
					i := reads
					reads++
					switch which {
					case "page", "approval expires":
						<-ctx.Done()
					case "whole round":
						select {
						case <-ctx.Done():
						case <-time.After(2600 * time.Millisecond):
						}
					}
					return 200, io.NopCloser(bytes.NewReader(pages[i].body)), nil
				})
				if err == nil || p != (hxyOrderProjection{}) || (which == "whole round" && reads != 6) || (which != "whole round" && reads != 1) {
					t.Fatalf("deadline allowed %d reads; err=%v", reads, err)
				}
			})
		})
	}
}
