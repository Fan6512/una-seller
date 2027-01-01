package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Fan6512/una-seller/backend/internal/collections"
	"github.com/Fan6512/una-seller/backend/internal/media"
	"github.com/Fan6512/una-seller/backend/internal/meli"
	"github.com/Fan6512/una-seller/backend/internal/publication"
	"github.com/jackc/pgx/v5/pgconn"
)

var ownProductDateZone = time.FixedZone("Asia/Shanghai", 8*60*60)

func parseOwnProductDate(raw string) (*time.Time, error) {
	if raw == "" {
		return nil, nil
	}
	if len(raw) != len("2006-01-02") || raw[4] != '-' || raw[7] != '-' {
		return nil, errors.New("date must use YYYY-MM-DD")
	}
	value, err := time.ParseInLocation("2006-01-02", raw, ownProductDateZone)
	if err != nil || value.Format("2006-01-02") != raw {
		return nil, errors.New("invalid date")
	}
	return &value, nil
}

func parseOwnProductListFilter(r *http.Request) (collections.OwnProductListFilter, error) {
	from, err := parseOwnProductDate(r.URL.Query().Get("created_from"))
	if err != nil {
		return collections.OwnProductListFilter{}, err
	}
	to, err := parseOwnProductDate(r.URL.Query().Get("created_to"))
	if err != nil {
		return collections.OwnProductListFilter{}, err
	}
	if from != nil && to != nil && from.After(*to) {
		return collections.OwnProductListFilter{}, errors.New("start date is after end date")
	}
	sort := r.URL.Query().Get("sort")
	if sort == "" {
		sort = "created_at_desc"
	}
	if sort != "created_at_desc" && sort != "created_at_asc" {
		return collections.OwnProductListFilter{}, errors.New("invalid sort")
	}
	var before *time.Time
	if to != nil {
		nextDay := to.AddDate(0, 0, 1)
		before = &nextDay
	}
	view := r.URL.Query().Get("view")
	if view != "" && view != "active" && view != "trash" {
		return collections.OwnProductListFilter{}, errors.New("invalid library view")
	}
	return collections.OwnProductListFilter{Archived: view == "trash", CreatedFrom: from, CreatedBefore: before, Sort: sort}, nil
}

func (a collectionAPI) ownProducts(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	owner, ok := a.owner(w, r)
	if !ok {
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	limit, offset := 30, 0
	var err error
	if raw := r.URL.Query().Get("limit"); raw != "" {
		limit, err = strconv.Atoi(raw)
		if err != nil {
			writeError(w, 400, "invalid limit")
			return
		}
	}
	if raw := r.URL.Query().Get("offset"); raw != "" {
		offset, err = strconv.Atoi(raw)
		if err != nil {
			writeError(w, 400, "invalid offset")
			return
		}
	}
	if len(q) > 200 || limit < 1 || limit > 100 || offset < 0 || offset > 100000 {
		writeError(w, 400, "invalid query")
		return
	}
	filter, err := parseOwnProductListFilter(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "加入产品库时间筛选或排序条件无效")
		return
	}
	items, total, err := a.store.ListOwnProductPage(r.Context(), owner, q, filter, limit, offset, r.URL.Query().Get("include_total") == "1")
	if err != nil {
		writeError(w, 500, "product box unavailable")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	response := map[string]any{"items": items, "limit": limit, "offset": offset}
	if total != nil {
		response["total"] = *total
	}
	writeJSON(w, 200, response)
}

func (a collectionAPI) ownProductDetail(w http.ResponseWriter, r *http.Request) {
	owner, ok := a.owner(w, r)
	if !ok {
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/api/v1/products/")
	if !collections.ValidUserID(id) {
		writeError(w, 404, "product not found")
		return
	}
	switch r.Method {
	case http.MethodGet:
		p, err := a.store.GetOwnProduct(r.Context(), owner, id)
		if errors.Is(err, collections.ErrNotFound) {
			writeError(w, 404, "product not found")
			return
		}
		if err != nil {
			writeError(w, 500, "product unavailable")
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, p)
	case http.MethodPut:
		if !strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "application/json") {
			writeError(w, 415, "expected application/json")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 512<<10)
		dec := json.NewDecoder(r.Body)
		dec.DisallowUnknownFields()
		var input collections.OwnProductEdit
		if err := dec.Decode(&input); err != nil {
			writeError(w, 400, "invalid product edit JSON")
			return
		}
		if err := dec.Decode(new(any)); err != io.EOF {
			writeError(w, 400, "trailing product edit JSON")
			return
		}
		if err := input.Validate(); err != nil {
			writeError(w, 400, err.Error())
			return
		}
		p, err := a.store.UpdateOwnProduct(r.Context(), owner, id, input)
		var constraint *pgconn.PgError
		if errors.As(err, &constraint) && constraint.ConstraintName == "copy_product_managed_images" {
			writeError(w, 409, "复制商品图片请使用独立图片编辑入口")
			return
		}
		if errors.As(err, &constraint) && constraint.ConstraintName == "cbt_publication_variant_identity" {
			writeError(w, 409, "已关联或待核实的刊登规格必须保留")
			return
		}
		if errors.Is(err, collections.ErrNotFound) {
			writeError(w, 404, "product not found")
			return
		}
		if errors.Is(err, collections.ErrVariantUpgradeRequired) {
			writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": err.Error(), "code": "VARIANT_CLIENT_UPGRADE_REQUIRED"})
			return
		}
		if errors.Is(err, collections.ErrDraftConflict) {
			writeError(w, 409, "product changed; reload before saving")
			return
		}
		if errors.Is(err, collections.ErrLocalizedTitleTooLong) || errors.Is(err, collections.ErrInvalidTranslationSource) {
			writeError(w, 400, err.Error())
			return
		}
		if errors.Is(err, collections.ErrReadback) {
			writeJSON(w, http.StatusAccepted, map[string]any{"result": "saved_unverified", "id": p.ID, "revision": p.Revision})
			return
		}
		if err != nil {
			writeError(w, 500, "product not saved")
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, map[string]any{"product": p})
	default:
		w.Header().Set("Allow", "GET, PUT")
		writeError(w, 405, "method not allowed")
	}
}

// Explicit desktop-only promotion. A missing/incorrect draft revision
// receives 409 rather than copying data with unknown saved state.
func (a collectionAPI) approveCollection(w http.ResponseWriter, r *http.Request, owner, id string) {
	if origin := r.Header.Get("Origin"); origin != "" && !allowedAppOrigin(origin) {
		writeError(w, 403, "origin not allowed")
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		writeError(w, 405, "method not allowed")
		return
	}
	if !strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "application/json") {
		writeError(w, 415, "expected application/json")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	var input struct {
		ExpectedRevision *int64 `json:"expected_revision"`
	}
	if err := dec.Decode(&input); err != nil {
		writeError(w, 400, "invalid approval JSON")
		return
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		writeError(w, 400, "trailing approval JSON")
		return
	}
	if input.ExpectedRevision == nil || *input.ExpectedRevision < 0 {
		writeError(w, 400, "expected_revision required")
		return
	}
	product, created, err := a.store.Promote(r.Context(), owner, id, *input.ExpectedRevision)
	if errors.Is(err, collections.ErrProductArchived) {
		writeJSON(w, 409, map[string]string{"error": "请先从回收站恢复原商品。", "code": "product_archived", "product_id": product.ID})
		return
	}
	if errors.Is(err, collections.ErrNotFound) {
		writeError(w, 404, "collection not found")
		return
	}
	if errors.Is(err, collections.ErrDraftConflict) {
		writeError(w, 409, "working draft has changed; reload before approval")
		return
	}
	if errors.Is(err, collections.ErrReadback) {
		writeJSON(w, http.StatusAccepted, map[string]any{"result": "saved_unverified", "id": product.ID})
		return
	}
	if err != nil {
		writeError(w, 500, "approval state unknown; reread product box")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if created {
		writeJSON(w, 201, map[string]any{"result": "created", "product": product})
	} else {
		writeJSON(w, 200, map[string]any{"result": "already_approved", "product": product})
	}
}

func (a collectionAPI) productPublication(service *meli.Service, assets *media.AssetService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 50*time.Second)
		defer cancel()
		r = r.WithContext(ctx)
		owner, ok := a.owner(w, r)
		if !ok {
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodPost {
			w.Header().Set("Allow", "GET, POST")
			writeError(w, 405, "method not allowed")
			return
		}
		if service == nil {
			if r.Method == http.MethodGet {
				writeJSON(w, 200, map[string]any{"targets": []meli.PublicationTarget{}, "records": []meli.PublicationRecord{}})
			} else {
				writeError(w, 503, "刊登服务不可用")
			}
			return
		}
		p, err := a.store.GetOwnProduct(ctx, owner, r.PathValue("id"))
		if errors.Is(err, collections.ErrNotFound) {
			writeError(w, 404, "product not found")
			return
		}
		if err != nil {
			writeError(w, 500, "product unavailable")
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if p.Archived {
			if r.Method != http.MethodGet {
				writeError(w, 409, "请先恢复产品库商品，再操作刊登。")
				return
			}
			records, err := service.PublicationRecords(ctx, owner, p.ID)
			if err != nil {
				writeError(w, 503, "刊登记录暂不可用")
				return
			}
			writeJSON(w, 200, map[string]any{"targets": []meli.PublicationTarget{}, "records": records})
			return
		}
		if r.Method == http.MethodGet {
			targets, err := service.PublicationTargets(ctx, owner, p)
			if err != nil {
				writeError(w, 503, "刊登状态暂时不可用")
				return
			}
			records, err := service.PublicationRecords(ctx, owner, p.ID)
			if err != nil {
				writeError(w, 503, "刊登记录暂不可用")
				return
			}
			var pictures []meli.PictureTarget
			if assets != nil {
				pictures, err = service.PictureTargets(ctx, owner, p)
				if err != nil {
					writeError(w, 503, "图片授权暂不可用")
					return
				}
			}
			var copyIssues []string
			if p.ManagedCopyImages {
				state, readErr := a.store.GetCopyImageState(ctx, owner, p.ID)
				if readErr != nil || state.Revision != p.Revision {
					writeError(w, 409, "副本图片状态已变化，请重新加载商品")
					return
				}
				copyIssues = state.Reasons
				if !state.LocalReady {
					pictures = nil
				}
			}
			writeJSON(w, 200, map[string]any{"targets": targets, "records": records, "picture_targets": pictures, "copy_issues": copyIssues, "draft_issues": meli.PublicationDraftIssues(p.ListingFields), "product_revision": p.Revision})
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" && !allowedAppOrigin(origin) {
			writeError(w, 403, "origin not allowed")
			return
		}
		if !strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "application/json") {
			writeError(w, 415, "expected application/json")
			return
		}
		if strings.HasSuffix(r.URL.Path, "/publication/pictures") {
			var upload struct {
				Grant    string `json:"grant_id"`
				Revision int64  `json:"expected_revision"`
				Confirm  string `json:"confirm"`
			}
			dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
			dec.DisallowUnknownFields()
			if dec.Decode(&upload) != nil || dec.Decode(new(any)) != io.EOF || !collections.ValidUserID(upload.Grant) || upload.Confirm != "upload" {
				writeError(w, 400, "请确认上传已审批的商品图片")
				return
			}
			if assets == nil || upload.Revision != p.Revision {
				writeError(w, 409, "图片服务不可用或商品版本已变化")
				return
			}
			err = service.UploadApprovedPictures(ctx, owner, p.ID, upload.Grant, p.Revision, assets.PublicationOriginal)
			if errors.Is(err, meli.ErrMoreApprovedPictures) {
				writeJSON(w, 200, map[string]bool{"ready": false, "more": true})
				return
			}
			if errors.Is(err, publication.ErrPictureTooLarge) {
				writeError(w, 422, "单张刊登图片不能超过 10 MB；请在图片页替换后重新审批。")
				return
			}
			if errors.Is(err, meli.ErrPublicationReadback) {
				writeError(w, 409, "图片上传结果待核实，禁止重复上传")
				return
			}
			if err != nil {
				writeError(w, 409, "未完成图片上传，请核对授权、原图及商品版本")
				return
			}
			writeJSON(w, 200, map[string]bool{"ready": true})
			return
		}
		var input struct {
			meli.PublicationConfirmation
			Verify  bool   `json:"verify"`
			Retry   string `json:"retry_request_id"`
			Version *int   `json:"retry_version"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10))
		dec.DisallowUnknownFields()
		if dec.Decode(&input) != nil || dec.Decode(new(any)) != io.EOF {
			writeError(w, 400, "invalid publication JSON")
			return
		}
		var result meli.PublicationResult
		if (input.Retry != "") != (input.Version != nil) {
			writeError(w, 400, "invalid retry version")
			return
		}
		if input.Verify || input.Retry != "" {
			if input.AllowPartial || input.Sites != nil || input.Verify && input.Retry != "" || input.Revision != 0 || input.TitleMode != "" || input.Stock != nil || input.Brand != nil || input.RulesRevision != 0 || input.Chart != nil || input.Warranty != nil {
				writeError(w, 400, "invalid verification request")
				return
			}
			if input.Verify {
				result, err = service.VerifyPublication(ctx, owner, p.ID, input.StoreID, input.Site)
			} else {
				result, err = service.RetryPublicationSite(ctx, owner, p, input.StoreID, input.Site, input.Retry, *input.Version)
			}
		} else {
			result, err = service.SubmitPublication(ctx, owner, p, input.PublicationConfirmation)
		}
		var invalid meli.PublicationInputError
		switch {
		case err == nil:
			writeJSON(w, 200, result)
		case errors.As(err, &invalid):
			writeError(w, 422, invalid.Error())
		case errors.Is(err, meli.ErrPublicationConflict):
			writeError(w, 409, "产品修订、店铺规则或目标已变化，请重新加载核对")
		case errors.Is(err, meli.ErrStoreReadOnly):
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "店铺已开启只读保护，禁止刊登", "code": "store_read_only"})
		case errors.Is(err, meli.ErrStorePublicationDisabled):
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "店铺已关闭允许刊登", "code": "store_publication_disabled"})
		case errors.Is(err, meli.ErrStoreOperationsPaused):
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "店铺已停用，禁止刊登", "code": "store_operations_paused"})
		case errors.Is(err, meli.ErrPublicationNotReady):
			writeError(w, 422, "目标授权、刊登额度、官方图片或类目规则尚未核实")
		case errors.Is(err, meli.ErrStoreNotFound), errors.Is(err, meli.ErrSiteNotAuthorized), errors.Is(err, meli.ErrReauthorizationRequired):
			writeError(w, 422, "目标店铺授权不可用")
		default:
			writeError(w, 503, "刊登状态待核实，请重新读取已有尝试")
		}
	}
}

func (a collectionAPI) publicationHistory(service *meli.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			writeError(w, 405, "method not allowed")
			return
		}
		owner, ok := a.owner(w, r)
		if !ok {
			return
		}
		q := r.URL.Query()
		offset, err := strconv.Atoi(q.Get("offset"))
		if err != nil || offset < 0 || offset > 1000000 || len(q.Get("q")) > 512 || len(q.Get("state")) > 40 {
			writeError(w, 400, "invalid filter")
			return
		}
		if service == nil {
			writeError(w, 503, "publication history unavailable")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		records, err := service.PublicationHistoryWithItems(ctx, owner, strings.TrimSpace(q.Get("q")), q.Get("state"), offset)
		if err != nil {
			writeError(w, 503, "publication history unavailable")
			return
		}
		writeJSON(w, 200, map[string]any{"records": records[:min(len(records), 50)], "more": len(records) > 50})
	}
}

func (a collectionAPI) publicationBatches(s *meli.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		owner, ok := a.owner(w, r)
		if !ok {
			return
		}
		if s == nil {
			writeError(w, 503, "刊登服务不可用")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		switch r.Method {
		case http.MethodGet:
			offset, e := strconv.Atoi(r.URL.Query().Get("offset"))
			if e != nil || offset < 0 || offset > 1000000 {
				writeError(w, 400, "invalid offset")
				return
			}
			jobs, e := s.PublicationJobs(ctx, owner, offset)
			if e != nil {
				writeError(w, 503, "读取刊登进度失败")
				return
			}
			writeJSON(w, 200, map[string]any{"jobs": jobs})
		case http.MethodPost:
			if origin := r.Header.Get("Origin"); origin != "" && !allowedAppOrigin(origin) {
				writeError(w, 403, "origin not allowed")
				return
			}
			if !strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "application/json") {
				writeError(w, 415, "expected application/json")
				return
			}
			var b meli.PublicationBatch
			dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
			dec.DisallowUnknownFields()
			if dec.Decode(&b) != nil || dec.Decode(new(any)) != io.EOF {
				writeError(w, 400, "批次参数无效")
				return
			}
			e := s.QueuePublication(ctx, owner, &b)
			switch {
			case errors.Is(e, meli.ErrPublicationAllBusy):
				writeJSON(w, http.StatusOK, map[string]any{"batch_id": b.ID, "all_busy": true, "busy": b.Busy})
				return
			case errors.Is(e, meli.ErrPublicationAlreadyListed):
				writeJSON(w, 200, map[string]any{"batch_id": b.ID, "all_skipped": true})
				return
			case errors.Is(e, meli.ErrPublicationWorkerDisabled):
				writeError(w, 403, "后台刊登未启用，本次未提交")
				return
			case errors.Is(e, meli.ErrPublicationChartDraft):
				writeError(w, 400, "请完成或取消未保存的尺码表后再提交")
				return
			}
			if errors.Is(e, meli.ErrStoreReadOnly) {
				writeJSON(w, http.StatusForbidden, map[string]string{"error": "店铺已开启只读保护，禁止刊登", "code": "store_read_only"})
				return
			}
			if errors.Is(e, meli.ErrStoreNotFound) {
				writeError(w, 403, "店铺授权不可用")
				return
			}
			if errors.Is(e, meli.ErrStorePublicationDisabled) {
				writeJSON(w, http.StatusForbidden, map[string]string{"error": "店铺已关闭允许刊登", "code": "store_publication_disabled"})
				return
			}
			if errors.Is(e, meli.ErrStoreOperationsPaused) {
				writeJSON(w, http.StatusForbidden, map[string]string{"error": "店铺已停用，禁止刊登", "code": "store_operations_paused"})
				return
			}
			if errors.Is(e, meli.ErrPublicationConflict) {
				writeError(w, 409, "批次或商品状态已变化，请刷新刊登进度")
				return
			}
			if e != nil {
				writeError(w, 503, "无法确认批次，请核实刊登进度")
				return
			}
			writeJSON(w, 201, map[string]any{"batch_id": b.ID, "busy": b.Busy})
		default:
			w.Header().Set("Allow", "GET, POST")
			writeError(w, 405, "method not allowed")
		}
	}
}

func (a collectionAPI) publicationBatchReceipt(s *meli.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		owner, ok := a.owner(w, r)
		if !ok {
			return
		}
		if s == nil {
			writeError(w, 503, "刊登服务不可用")
			return
		}
		batch := r.URL.Query().Get("batch_id")
		if !collections.ValidUserID(batch) {
			writeError(w, 400, "批次编号无效")
			return
		}
		closeUnregistered := r.Method == http.MethodPost
		switch r.Method {
		case http.MethodGet:
		case http.MethodPost:
			if origin := r.Header.Get("Origin"); origin != "" && !allowedAppOrigin(origin) {
				writeError(w, 403, "origin not allowed")
				return
			}
			if !strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "application/json") {
				writeError(w, 415, "expected application/json")
				return
			}
			var confirmation *struct{}
			dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64))
			dec.DisallowUnknownFields()
			if dec.Decode(&confirmation) != nil || confirmation == nil || dec.Decode(new(any)) != io.EOF {
				writeError(w, 400, "批次核实参数无效")
				return
			}
		default:
			w.Header().Set("Allow", "GET, POST")
			writeError(w, 405, "method not allowed")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		receipt, err := s.PublicationBatchReceipt(ctx, owner, batch, closeUnregistered)
		if err != nil {
			writePublicationBatchReceiptError(w, err)
			return
		}
		writeJSON(w, 200, receipt)
	}
}

// SQLSTATE is diagnostic only. It never changes a failed read or commit
// into a negative admission receipt, and raw database details stay private.
func writePublicationBatchReceiptError(w http.ResponseWriter, err error) {
	code := "PUBLICATION_RECEIPT_UNAVAILABLE"
	message := "无法确认原批次，请保留本机回执"
	if errors.Is(err, meli.ErrPublicationReceiptFence) {
		code = "PUBLICATION_RECEIPT_SCHEMA_UNAVAILABLE"
		message = "服务版本或数据库结构未就绪，请联系管理员核对统一升级；保留原批次"
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "42501":
			code = "PUBLICATION_RECEIPT_ACCESS_UNAVAILABLE"
			message = "服务当前无法安全核实原批次，请联系管理员检查服务配置；保留原批次"
		case "42P01", "42703", "42883":
			code = "PUBLICATION_RECEIPT_SCHEMA_UNAVAILABLE"
			message = "服务版本或数据库结构未就绪，请联系管理员核对统一升级；保留原批次"
		}
	}
	writeJSON(w, http.StatusServiceUnavailable, map[string]string{"code": code, "error": message})
}
