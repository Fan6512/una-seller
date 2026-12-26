package httpapi

import (
	"net/http"
	"net/url"
	"strconv"

	"github.com/Fan6512/una-seller/backend/internal/meli"
)

func operationsDashboardFilters(query url.Values) (string, string, int, bool) {
	for key, values := range query {
		if (key != "store_id" && key != "site" && key != "days") || len(values) != 1 {
			return "", "", 0, false
		}
	}
	store, site := query.Get("store_id"), query.Get("site")
	days := 1
	if query.Has("days") {
		var err error
		days, err = strconv.Atoi(query.Get("days"))
		if err != nil {
			return "", "", 0, false
		}
	}
	return store, site, days, meli.ValidOperationsFilter(store, site) && meli.ValidOperationsDashboardDays(days)
}

func (a storeAPI) operationsDashboard(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		writeError(w, http.StatusMethodNotAllowed, "operations_dashboard_method_not_allowed")
		return
	}
	owner, ok := a.requireOwner(w, r)
	if !ok {
		return
	}
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		writeError(w, http.StatusBadRequest, "operations_dashboard_filter_invalid")
		return
	}
	store, site, days, ok := operationsDashboardFilters(query)
	if !ok {
		writeError(w, http.StatusBadRequest, "operations_dashboard_filter_invalid")
		return
	}
	result, err := a.service.OperationsDashboard(r.Context(), owner, store, site, days)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "operations_dashboard_unavailable")
		return
	}
	writeJSON(w, http.StatusOK, result)
}
