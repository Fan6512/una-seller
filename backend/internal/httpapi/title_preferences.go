package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type titlePreference struct {
	Mode     string `json:"mode"`
	Revision int64  `json:"revision"`
}

func (a collectionAPI) titlePreferences(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	owner, ok := a.owner(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	switch r.Method {
	case http.MethodGet:
		result := titlePreference{Mode: "localized"}
		err := a.store.DB.QueryRow(ctx, `SELECT mode,revision FROM app.user_title_preferences WHERE owner_user_id=$1::uuid`, owner).Scan(&result.Mode, &result.Revision)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusServiceUnavailable, "云端标题偏好暂不可读取")
			return
		}
		writeJSON(w, http.StatusOK, result)
	case http.MethodPut:
		if !strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "application/json") {
			writeError(w, http.StatusUnsupportedMediaType, "expected application/json")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1024)
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		var input struct {
			Mode     string `json:"mode"`
			Revision *int64 `json:"revision"`
		}
		if decoder.Decode(&input) != nil || decoder.Decode(new(any)) != io.EOF || input.Revision == nil || *input.Revision < 0 ||
			(input.Mode != "localized" && input.Mode != "platform_auto") {
			writeError(w, http.StatusBadRequest, "标题偏好无效")
			return
		}
		tx, err := a.store.DB.Begin(ctx)
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, "云端标题偏好暂不可保存")
			return
		}
		defer func() { _ = tx.Rollback(ctx) }()
		if _, err = tx.Exec(ctx, `INSERT INTO app.users(id) VALUES($1::uuid) ON CONFLICT (id) DO NOTHING`, owner); err != nil {
			writeError(w, http.StatusServiceUnavailable, "云端标题偏好暂不可保存")
			return
		}
		result := titlePreference{Mode: input.Mode}
		if *input.Revision == 0 {
			err = tx.QueryRow(ctx, `INSERT INTO app.user_title_preferences(owner_user_id,mode,revision)
                VALUES($1::uuid,$2,1) ON CONFLICT(owner_user_id) DO NOTHING RETURNING revision`, owner, input.Mode).Scan(&result.Revision)
		} else {
			err = tx.QueryRow(ctx, `UPDATE app.user_title_preferences SET mode=$2,revision=revision+1,updated_at=now()
                WHERE owner_user_id=$1::uuid AND revision=$3 RETURNING revision`, owner, input.Mode, *input.Revision).Scan(&result.Revision)
		}
		if errors.Is(err, pgx.ErrNoRows) {
			writeJSON(w, http.StatusConflict, map[string]string{"code": "TITLE_PREFERENCE_CONFLICT", "error": "云端标题偏好已变化，请重新读取"})
			return
		}
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, "云端标题偏好暂不可保存")
			return
		}
		if tx.Commit(ctx) != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"code": "OPERATION_OUTCOME_UNKNOWN", "error": "标题偏好保存结果待核实，请重新读取，勿重复提交"})
			return
		}
		writeJSON(w, http.StatusOK, result)
	default:
		w.Header().Set("Allow", "GET, PUT")
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}
