package httpapi

import (
	"net/http"
	"net/url"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/meli"
)

func financeReportFilters(q url.Values, now time.Time) (store, site, from, to string, ok bool) {
	for k, v := range q {
		if len(v) != 1 || (k != "store_id" && k != "site" && k != "from_day" && k != "to_day") {
			return "", "", "", "", false
		}
	}
	store, site, from, to = q.Get("store_id"), q.Get("site"), q.Get("from_day"), q.Get("to_day")
	return store, site, from, to, meli.ValidOperationsFilter(store, site) && meli.ValidFinanceReportRange(from, to, now)
}
func (a storeAPI) financeReport(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		writeError(w, http.StatusMethodNotAllowed, "finance_report_method_not_allowed")
		return
	}
	owner, ok := a.requireOwner(w, r)
	if !ok {
		return
	}
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		writeError(w, http.StatusBadRequest, "finance_report_filter_invalid")
		return
	}
	store, site, from, to, ok := financeReportFilters(query, time.Now())
	if !ok {
		writeError(w, http.StatusBadRequest, "finance_report_filter_invalid")
		return
	}
	result, err := a.service.FinanceReport(r.Context(), owner, store, site, from, to)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "finance_report_unavailable")
		return
	}
	writeJSON(w, http.StatusOK, result)
}
