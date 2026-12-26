package meli

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/collections"
)

// The sole batch executor is test-only. Every admitted attempt goes back
// through SubmitPublication, including fresh C0, quota and reservation CAS.
func (s *Service) runMockRecovery(ctx context.Context, server *httptest.Server, owner string, now, start, end time.Time, jobs []recoveryJob) ([]recoveryOutcome, error) {
	if server == nil || server.URL != s.apiURL || s.client != server.Client() {
		return nil, ErrPublicationNotReady
	}
	started := time.Now()
	out, err := s.recoveryBatch(ctx, owner, now, start, end, jobs)
	if err != nil {
		return nil, err
	}
	box := &collections.Store{DB: s.db}
	for i, j := range jobs {
		if out[i].decision != "preflight_requires_new_approval" {
			continue
		}
		release, _, err := s.listingWorkerRequests.acquire(withListingWorkerRequestGate(ctx))
		if err != nil {
			out[i].decision = "wait"
			continue
		}
		func() {
			defer release()
			out[i].decision = "hold"
			p, err := box.GetOwnProduct(ctx, owner, j.product)
			if err != nil || p.Revision != j.confirmation.Revision {
				return
			}
			fresh, err := s.recoveryBatch(ctx, owner, now.Add(time.Since(started)), start, end, []recoveryJob{j})
			if err != nil || fresh[0].decision != "preflight_requires_new_approval" {
				return
			}
			got, err := s.SubmitPublication(ctx, owner, p, j.confirmation)
			if err != nil {
				return
			}
			out[i].result = got
			out[i].decision = got.State
		}()
	}
	return out, nil
}

// Capture Retry-After from the actual mock response and bind it to the
// original X-Request-ID. No durable timer is assumed on application restart.
type mockRetryReceipt struct {
	http.RoundTripper
	id       string
	deadline time.Time
}

func (m *mockRetryReceipt) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := m.RoundTripper.RoundTrip(req)
	if err == nil && req.Method == "POST" && (resp.StatusCode == 429 || resp.StatusCode == 500) {
		m.id = req.Header.Get("X-Request-ID")
		m.deadline = time.Now().Add(listingRetryDelay(0, resp.Header.Get("Retry-After")))
	}
	return resp, err
}

// Two other stores in the same owner's queue. Neither permits dispatch.
func (s *Service) addMockSibling(ctx context.Context, owner, product, site, state string) (recoveryJob, error) {
	var store, parent, request string
	err := s.db.QueryRow(ctx, `INSERT INTO app.meli_store_connections(owner_user_id,seller_id,access_token_ciphertext,refresh_token_ciphertext,access_token_expires_at,marketplaces,marketplaces_status)
 VALUES($1,$3,decode('01','hex'),decode('02','hex'),now()+interval '1 hour',
 jsonb_build_array(jsonb_build_object('user_id',876543,'site_id',$2::text,'logistic_type','remote')),'verified') RETURNING id::text,seller_id`, owner, site, strconv.FormatInt(time.Now().UnixNano(), 10)).Scan(&store, &parent)
	if err != nil {
		return recoveryJob{}, err
	}
	err = s.db.QueryRow(ctx, `INSERT INTO app.cbt_publication_attempts(owner_user_id,own_product_id,store_id,product_revision,site_id,logistic_type,parent_seller_id,site_seller_id,title_mode,site_family_name,payload,payload_sha256,state,platform_http_status)
 VALUES($1,$2,$3,1,$4,'remote',$5,'876543','platform_auto','fixture',decode('7b7d','hex'),decode(repeat('00',32),'hex'),$6,CASE WHEN $6='success' THEN 201 ELSE 500 END) RETURNING request_id::text`, owner, product, store, site, parent, state).Scan(&request)
	return recoveryJob{product: product, request: request, originalRevision: 1, logistic: "remote", confirmation: PublicationConfirmation{StoreID: store, Site: site, Revision: 2}}, err
}
