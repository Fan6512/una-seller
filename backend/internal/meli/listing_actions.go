package meli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Fan6512/una-seller/backend/internal/media"
	"github.com/Fan6512/una-seller/backend/internal/publication"
	"github.com/jackc/pgx/v5"
)

type ListingAction struct {
	Image     []byte            `json:"image,omitempty"`
	Request   string            `json:"request_id"`
	Site      string            `json:"site"`
	Logistic  string            `json:"logistic_type"`
	Kind      string            `json:"kind"`
	Confirm   string            `json:"confirm"`
	Value     string            `json:"value,omitempty"`
	Package   map[string]string `json:"package,omitempty"`
	Pictures  []string          `json:"pictures,omitempty"`
	Warehouse string            `json:"warehouse,omitempty"`
	Node      string            `json:"node,omitempty"`
	Original  []string          `json:"original,omitempty"`
}
type ListingActionResult struct {
	State     string             `json:"state"`
	Message   string             `json:"message,omitempty"`
	Locations []listingStockNode `json:"locations,omitempty"`
}

type listingStockNode struct {
	Warehouse string `json:"store_id"`
	Node      string `json:"network_node_id"`
	Quantity  *int   `json:"quantity"`
	Type      string `json:"type"`
}

func (s *Service) listingStockNodes(ctx context.Context, token string, d listingDetail) ([]listingStockNode, error) {
	siteUP := *d.UserProduct
	if !actionIdentifier.MatchString(siteUP) || !strings.HasPrefix(siteUP, d.Site+"U") {
		return nil, ErrListingIdentity
	}
	var result struct {
		ID        string
		Seller    json.Number `json:"user_id"`
		Locations []listingStockNode
	}
	code, err := s.listingGET(ctx, token, "/user-products/"+siteUP+"/stock", &result, nil)
	if err != nil || code != 200 || result.ID != siteUP || result.Seller.String() != d.Seller.String() {
		return nil, ErrListingIdentity
	}
	var nodes []listingStockNode
	for _, node := range result.Locations {
		if node.Type != "seller_warehouse" {
			continue
		}
		if !actionIdentifier.MatchString(node.Warehouse) || !actionIdentifier.MatchString(node.Node) || node.Quantity == nil || *node.Quantity < 0 ||
			slices.ContainsFunc(nodes, func(n listingStockNode) bool { return n.Warehouse == node.Warehouse && n.Node == node.Node }) {
			return nil, ErrListingIdentity
		}
		nodes = append(nodes, node)
	}
	return nodes, nil
}

func (a ListingAction) stockAt(nodes []listingStockNode) (int, bool) {
	for _, node := range nodes {
		if node.Warehouse == a.Warehouse && node.Node == a.Node {
			return *node.Quantity, true
		}
	}
	return 0, false
}

var actionErrorCode = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,100}$`)
var actionIdentifier = regexp.MustCompile(`^[A-Za-z0-9_-]{1,120}$`)
var actionAmount = regexp.MustCompile(`^(0|[1-9][0-9]{0,6})(\.[0-9]{1,2})?$`)
var actionRequest = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
var packKeys = map[string]string{"weight_g": "PACKAGE_WEIGHT", "length_cm": "PACKAGE_LENGTH", "width_cm": "PACKAGE_WIDTH", "height_cm": "PACKAGE_HEIGHT"}

func actionPictures(d listingDetail) ([]string, bool) {
	var rows []struct{ ID string }
	if json.Unmarshal(d.Pictures, &rows) != nil || rows == nil {
		return nil, false
	}
	ids := make([]string, 0, len(rows))
	seen := make(map[string]bool, len(rows))
	for _, p := range rows {
		if !actionIdentifier.MatchString(p.ID) || seen[p.ID] {
			return nil, false
		}
		seen[p.ID] = true
		ids = append(ids, p.ID)
	}
	return ids, true
}
func (a ListingAction) payload(d listingDetail) (map[string]any, error) {
	bad := errors.New("输入无效或影响范围未确认，请重新检查")
	local := map[string]any{"listing_id": d.ID}
	body := map[string]any{"listing_sites": []any{local}}
	impact := "item"
	switch a.Kind {
	case "upload":
		impact = "upload"
	case "pause", "resume":
		if d.Status == nil || (*d.Status != "active" && *d.Status != "paused") {
			return nil, errors.New("只有在售或暂停中的刊登可以切换销售状态")
		}
		local["status"] = "paused"
		if a.Kind == "resume" {
			local["status"] = "active"
		}
	case "delete":
		if d.Status == nil || (*d.Status != "paused" && *d.Status != "closed") {
			return nil, errors.New("美客多要求先暂停或关闭此站点的刊登，再单独确认删除")
		}
		impact = "delete"
		local["deleted"] = true
	case "net":
		n, _ := strconv.ParseFloat(a.Value, 64)
		if !actionAmount.MatchString(a.Value) || n <= 0 {
			return nil, errors.New("净回款必须为正数，最多两位小数")
		}
		if d.NetProceeds == nil || d.NetProceeds.Currency != "USD" || slices.Contains(d.Tags, "dynamic_standard_price") {
			return nil, errors.New("平台自动调价或无法确认当前 USD 净回款，禁止改价")
		}
		local["net_proceeds"] = json.Number(a.Value)
	case "title", "description":
		if strings.TrimSpace(a.Value) == "" || strings.ContainsAny(a.Value, "<>\x00") || utf8.RuneCountInString(a.Value) > 50000 {
			return nil, bad
		}
		if a.Kind == "title" {
			if d.Family == nil || !publicationNumericID.MatchString(d.Family.String()) || utf8.RuneCountInString(a.Value) > 60 || strings.ContainsAny(a.Value, "\r\n") {
				return nil, errors.New("需确认家族编号，标题限 60 字符")
			}
			impact = "family:" + d.Family.String()
			local["family_name"] = a.Value
		} else {
			local["description"] = map[string]string{"plain_text": a.Value}
		}
	case "stock":
		impact = "shared"
		n, e := strconv.Atoi(a.Value)
		if e != nil || n < 0 || n > 99999999 || strconv.Itoa(n) != a.Value {
			return nil, errors.New("库存请输入非负整数")
		}
		if a.Logistic == "cross_docking" {
			body = map[string]any{"available_quantity": n}
		} else {
			if a.Logistic == "fulfillment" || !actionIdentifier.MatchString(a.Warehouse) || !actionIdentifier.MatchString(a.Node) {
				return nil, errors.New("不可修改平台仓库存，其他仓库须指定仓库及物流节点")
			}
			body = map[string]any{"locations": []any{map[string]any{"store_id": a.Warehouse, "network_node_id": a.Node, "quantity": n}}}
		}
	case "pictures":
		impact = "shared"
		ids, ok := actionPictures(d)
		if !ok || (!slices.Equal(ids, a.Original) && !slices.Equal(ids, a.Pictures)) {
			return nil, errors.New("平台图片已变化，请刷新后再编辑")
		}
		if len(a.Pictures) == 0 || len(a.Pictures) > 30 {
			return nil, bad
		}
		pics := []map[string]string{}
		for i, id := range a.Pictures {
			if !actionIdentifier.MatchString(id) || slices.Contains(a.Pictures[:i], id) {
				return nil, bad
			}
			pics = append(pics, map[string]string{"id": id})
		}
		body = map[string]any{"pictures": pics}
	case "package":
		impact = "shared"
		if len(a.Package) == 0 {
			return nil, bad
		}
		var attrs []publication.Attribute
		for key, value := range a.Package {
			unit, maxV := "cm", 10000.0
			if key == "weight_g" {
				unit, maxV = "g", 1000000
			}
			n, e := strconv.ParseFloat(value, 64)
			if e != nil || packKeys[key] == "" || !actionAmount.MatchString(value) || n <= 0 || n > maxV || (unit == "g" && strings.Contains(value, ".")) {
				return nil, errors.New("重量请输入正整数克，尺寸请输入正数厘米，最多两位小数")
			}
			attrs = append(attrs, publication.Attribute{ID: packKeys[key], Values: []publication.Value{{Name: value + " " + unit}}})
		}
		body = map[string]any{"attributes": attrs}
	default:
		return nil, bad
	}
	if a.Confirm != impact {
		return nil, bad
	}
	return body, nil
}

type actionOutcome struct {
	ID        string
	ListingID string `json:"listing_id"`
	Warehouse string `json:"store_id"`
	Node      string `json:"network_node_id"`
	Success   *bool
	Errors    json.RawMessage
	Task      string          `json:"task_id"`
	Sites     []actionOutcome `json:"listing_sites"`
	Locations []actionOutcome `json:"locations"`
}

func (s *Service) sendListingAction(ctx context.Context, token, up, id string, a ListingAction, payload map[string]any) (task, rejection string, acknowledged bool) {
	raw, e := json.Marshal(payload)
	if e != nil {
		return "", "无法编码商品修改", false
	}
	req, e := http.NewRequestWithContext(ctx, http.MethodPut, s.apiURL+"/global/user-products/"+up, bytes.NewReader(raw))
	if e != nil {
		return "", "无法构造平台请求", false
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Request-ID", a.Request)
	req.GetBody = nil
	client := *s.client
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, e := client.Do(req)
	if e != nil {
		return "", "", false
	}
	defer resp.Body.Close()
	var result actionOutcome
	raw, e = io.ReadAll(io.LimitReader(resp.Body, (1<<20)+1))
	status := resp.StatusCode
	if status >= 400 && status < 500 && status != 408 {
		if status == 429 {
			return "", "平台限频，本次未更新，请稍后重试", false
		}
		return "", fmt.Sprintf("平台拒绝修改（HTTP %d），请检查权限、商品状态及字段限制", status), false
	}
	if (status != 200 && status != 206) || e != nil || len(raw) > 1<<20 || json.Unmarshal(raw, &result) != nil || result.ID != up {
		return "", "", false
	}
	check := func(o actionOutcome) string {
		if len(o.Errors) > 0 && string(o.Errors) != "null" && string(o.Errors) != "[]" {
			type issue struct {
				Code  any
				Cause []struct {
					ID   int `json:"cause_id"`
					Code string
				}
			}
			var list []issue
			var single issue
			if json.Unmarshal(o.Errors, &list) != nil && json.Unmarshal(o.Errors, &single) == nil {
				list = []issue{single}
			}
			if len(list) > 0 {
				code := fmt.Sprint(list[0].Code)
				if len(list[0].Cause) > 0 {
					c := list[0].Cause[0]
					code = c.Code
					if c.ID > 0 {
						code = strconv.Itoa(c.ID)
					}
				}
				switch code {
				case "5014":
					return "当前刊登状态不允许修改此字段（5014）"
				case "5018":
					return "平台拒绝此净回款金额，请检查数值（5018）"
				case "5171":
					return "平台定价服务更新失败，请稍后重试（5171）"
				}
				if actionErrorCode.MatchString(code) {
					return "平台拒绝修改，错误码 " + code
				}
			}
			return "平台拒绝此项修改"
		}
		if o.Success != nil && !*o.Success {
			return "平台未接受此项修改，请检查刊登状态和字段限制"
		}
		return ""
	}
	// A matching HTTP response is not by itself a completed modification.
	// Only an explicit, consistently scoped success/rejection or task receipt
	// proves the platform answered for this request; ambiguous transport/206
	// outcomes cannot safely release the variant reservation on matching reads.
	receipt := func(o actionOutcome, inheritedTask string) (string, string, bool) {
		if o.Task != "" && inheritedTask != "" && o.Task != inheritedTask {
			return "", "", false
		}
		task := o.Task
		if task == "" {
			task = inheritedTask
		}
		if msg := check(o); msg != "" {
			if task != "" || o.Success == nil || *o.Success {
				return "", "", false
			}
			return "", msg, false
		}
		if task != "" {
			return task, "", actionIdentifier.MatchString(task)
		}
		return "", "", o.Success != nil && *o.Success
	}
	if status == http.StatusOK && len(result.Sites) == 0 && len(result.Locations) == 0 {
		return receipt(result, "")
	}
	if check(result) != "" {
		return "", "", false
	}
	shared := a.Kind == "pictures" || a.Kind == "stock" || a.Kind == "package"
	if shared {
		// The only node-specific receipt we can bind is the exact warehouse/node
		// that was sent. Other nodes and partial site fan-out are not authoritative.
		if a.Kind != "stock" || a.Logistic == "cross_docking" || len(result.Sites) != 0 || len(result.Locations) != 1 {
			return "", "", false
		}
		node := result.Locations[0]
		if node.Warehouse != a.Warehouse || node.Node != a.Node {
			return "", "", false
		}
		task, refusal, acknowledged := receipt(node, result.Task)
		if refusal != "" {
			// Keep mixed/shared rejection fail-closed; only a scoped success/task
			// receipt makes subsequent exact node read-back terminal.
			return "", "", false
		}
		return task, "", acknowledged
	}
	if len(result.Locations) != 0 {
		return "", "", false
	}
	var target *actionOutcome
	for i := range result.Sites {
		entry := &result.Sites[i]
		if entry.ID != id && entry.ListingID != id {
			continue
		}
		if target != nil || (entry.ID != "" && entry.ID != id) || (entry.ListingID != "" && entry.ListingID != id) {
			return "", "", false
		}
		target = entry
	}
	if target == nil {
		return "", "", false
	}
	return receipt(*target, result.Task)
}

// A finished task is evidence only when the response identifies a unique
// target and every product has a consistent final status. Shared/family
// operations may have partially changed siblings even when a row failed.
type listingActionTaskProduct struct {
	ID, Status string
	Reasons    []struct{ Code string }
}

func listingActionTaskOutcome(products []listingActionTaskProduct, up, siteUP string, a ListingAction) (warning, refusal string, known bool) {
	seen := make(map[string]bool, len(products))
	matched := 0
	for _, p := range products {
		if !actionIdentifier.MatchString(p.ID) || seen[p.ID] || (p.Status != "succeeded" && p.Status != "failed") {
			return "", "", false
		}
		seen[p.ID] = true
		if p.ID == up || (siteUP != "" && p.ID == siteUP) {
			matched++
		}
	}
	if matched != 1 {
		return "", "", false
	}
	for _, p := range products {
		if p.Status != "failed" {
			continue
		}
		reason := "平台异步任务存在失败的变体，请刷新家族资料"
		if len(p.Reasons) > 0 && publicationCode(p.Reasons[0].Code) != "" {
			reason += "（" + p.Reasons[0].Code + "）"
		}
		if a.Confirm == "shared" || a.Kind == "title" {
			return "共享或家族修改存在失败，无法证实整体结果", "", false
		}
		if p.ID == up || (siteUP != "" && p.ID == siteUP) {
			refusal = reason
		} else {
			warning = reason
		}
	}
	return warning, refusal, true
}

func (s *Service) ApplyListingAction(ctx context.Context, owner, store, id string, a ListingAction) ListingActionResult {
	fail := func(msg string) ListingActionResult { return ListingActionResult{State: "failed", Message: msg} }
	unknown := ListingActionResult{State: "pending", Message: "平台结果待核实，请点击「核实结果」，不会重复提交"}
	verifying := a.Kind == "verify"
	if !s.cfg.ListingActionsEnabled {
		return fail("服务端尚未开启商品修改")
	}
	if !listingID.MatchString(id) || !strings.HasPrefix(id, a.Site) || a.Site == "CBT" || a.Logistic == "" || !actionRequest.MatchString(a.Request) {
		return fail("请指定站点刊登和有效请求编号")
	}
	ctx, cancel := context.WithTimeout(withStoreOperationScope(ctx, owner, store, false), 30*time.Second)
	defer cancel()
	scope := ListingScope{Site: a.Site, Logistic: a.Logistic}
	row, seller, e := s.listingScope(ctx, owner, store, scope)
	if e != nil || row.expires == nil || !row.expires.After(time.Now().Add(30*time.Second)) || checkLockedStoreOperations(ctx, s.db, owner, store) != nil {
		return fail("店铺授权或操作权限不可用，请刷新授权")
	}
	auth, e := s.accessFromSnapshot(owner, row)
	if e != nil {
		return fail("店铺授权不可用")
	}
	var cached listingDetail
	var raw []byte
	e = s.db.QueryRow(ctx, `SELECT details FROM app.meli_published_listings WHERE store_id=$1 AND site_id=$2 AND logistic_type=$3 AND listing_id=$4 AND details->>'seller_id'=$5`, store, a.Site, a.Logistic, id, seller).Scan(&raw)
	if e != nil || json.Unmarshal(raw, &cached) != nil || cached.ID != id || cached.Site != a.Site {
		return fail("未找到本店站点对应的刊登")
	}
	var file bytes.Buffer
	var mime string
	const unknownUpload = "该图片上传结果待核实，刊登图集未修改。若已在平台查到图片，请直接添加图片 ID"
	if a.Kind == "upload" {
		if len(a.Image) > 5<<20 || a.Confirm != "upload" {
			return fail("请确认上传不超过此编辑入口 5 MiB 上限的图片")
		}
		meta, data, err := media.InspectOriginal(bytes.NewReader(a.Image))
		if err != nil {
			return fail("图片无效，请选择 JPEG 或 PNG 原图")
		}
		a.Value = meta.SHA256
		a.Image = nil
		writer := multipart.NewWriter(&file)
		ext := "jpg"
		if meta.ContentType == "image/png" {
			ext = "png"
		}
		part, err := writer.CreateFormFile("file", "picture."+ext)
		if err != nil {
			return fail("无法准备图片")
		}
		if _, err = part.Write(data); err != nil || writer.Close() != nil {
			return fail("无法准备图片")
		}
		mime = writer.FormDataContentType()
		unknown.Message = unknownUpload
	} else if a.Image != nil {
		return fail("仅上传图片时允许提交文件")
	}
	var task, up, siteUPID, state, message, request, dispatchPhase string
	var saved []byte
	e = s.db.QueryRow(ctx, `SELECT request_id::text,input,up_id,COALESCE(input->>'site_up_id',''),task_id,state,message,COALESCE(input->>'dispatch_phase','') FROM app.meli_listing_actions
 WHERE store_id=$1 AND owner_user_id=$2 AND site_id=$3 AND logistic_type=$4 AND listing_id=$5 AND parent_seller=$6 AND seller=$7
 AND (request_id=$8 OR ($9 NOT IN ('stock_nodes','upload') AND state='pending' AND input->>'kind'<>'upload')) ORDER BY request_id=$8 DESC LIMIT 1`, store, owner, a.Site, a.Logistic, id, row.sellerID, seller, a.Request, a.Kind).Scan(&request, &saved, &up, &siteUPID, &task, &state, &message, &dispatchPhase)
	existing := e == nil
	if existing {
		if a.Kind != "verify" && request != a.Request {
			unknown.Message = "已有原修改待核实，请使用原站点核实，不会再次提交。原请求编号：" + request
			return unknown
		}
		var original ListingAction
		if json.Unmarshal(saved, &original) != nil {
			return unknown
		}
		if a.Kind != "verify" && !reflect.DeepEqual(a, original) {
			return fail("请求编号已用于不同的修改")
		}
		a = original
		if state != "pending" {
			return ListingActionResult{State: state, Message: message}
		}
	} else if !errors.Is(e, pgx.ErrNoRows) {
		return fail("无法读取商品修改记录")
	} else if a.Kind == "verify" {
		return fail("此站点刊登没有待核实的修改，请刷新列表")
	}
	token := auth.AccessToken
	if existing && a.Kind == "upload" {
		return ListingActionResult{State: "pending", Message: unknownUpload}
	}
	fetch := func() (listingDetail, error) {
		d, _, err := s.fetchListingDetail(ctx, token, seller, scope, id, &listingGETTiming{})
		if err != nil || d.Partial || d.Logistic != a.Logistic || d.UserProduct == nil || *d.UserProduct == "" || d.Status == nil ||
			(cached.UserProduct != nil && *d.UserProduct != *cached.UserProduct) || (siteUPID != "" && *d.UserProduct != siteUPID) ||
			(d.SitelessID != nil && up != "" && *d.SitelessID != up) {
			return d, ErrListingIdentity
		}
		return d, nil
	}
	if existing && dispatchPhase == "prepared" && verifying {
		// No dispatch permit has been consumed. This exact immutable receipt can
		// be closed even if the initiating process is alive: its pre-PUT CAS
		// must win the very same row. The verifier never revokes a granted permit.
		msg := "原请求在派发许可前已关闭，未提交平台。原请求编号：" + request
		tag, err := s.db.Exec(ctx, `UPDATE app.meli_listing_actions SET state='rejected',message=$1,
 input=input||jsonb_build_object('dispatch_phase','not_dispatched','recovery_reason','pre_dispatch_cancelled','recovered_at',clock_timestamp(),'recovered_by',owner_user_id)
 WHERE request_id=$2 AND owner_user_id=$3 AND store_id=$4 AND parent_seller=$5 AND seller=$6 AND site_id=$7 AND logistic_type=$8 AND listing_id=$9 AND up_id=$10
 AND state='pending' AND input=$11::jsonb AND input->>'dispatch_phase'='prepared' AND task_id=''`,
			msg, request, owner, store, row.sellerID, seller, a.Site, a.Logistic, id, up, saved)
		if err == nil && tag.RowsAffected() == 1 {
			return ListingActionResult{State: "rejected", Message: msg}
		}
		unknown.Message = "原请求状态已变化，尚不能确认未派发，保持待核实。原请求编号：" + request
		return unknown
	}
	if existing && dispatchPhase != "acknowledged" {
		// Neither a value that already matches nor elapsed time proves the original
		// dispatcher has finished. Keep the reservation even if its process died.
		reason := "尚无可核实的平台派发回执"
		switch dispatchPhase {
		case "prepared":
			reason = "原请求尚未取得派发许可，可在原站点核实未派发状态"
		case "registered":
			reason = "原请求已取得派发许可，尚无可核实的平台派发回执"
		case "unknown":
			reason = "平台派发回执不明确，不能确认迟到请求已结束"
		}
		unknown.Message = reason + "，保持待核实，不会再次提交。原请求编号：" + request
		if _, err := fetch(); err == nil {
			unknown.Message = "已只读核对站点和变体；" + unknown.Message
		}
		return unknown
	}
	reject := func(msg string) ListingActionResult {
		tag, err := s.db.Exec(ctx, `UPDATE app.meli_listing_actions SET state='rejected',message=$2 WHERE request_id=$1 AND state='pending'`, a.Request, msg)
		if err != nil || tag.RowsAffected() != 1 {
			return unknown
		}
		return ListingActionResult{State: "rejected", Message: msg}
	}
	if !existing {
		if s.requireStoreAction(ctx, owner, store, storePublish, false) != nil {
			return fail("店铺只读、已停用或未开启刊登权限")
		}
		ctx = withStoreActionScope(ctx, owner, store, storePublish, false)
		d, err := fetch()
		if err != nil {
			return fail("平台详情不完整或站点变体身份不匹配，未提交")
		}
		siteUPID = *d.UserProduct
		if d.SitelessID != nil {
			up = *d.SitelessID
		} else {
			err = s.db.QueryRow(ctx, `SELECT verified_listing->>'SitelessUPID' FROM app.cbt_publication_identities WHERE store_id=$1 AND verified_listing->>'ItemID'=$2 AND verified_listing->>'SiteUPID'=$3`, store, id, *d.UserProduct).Scan(&up)
			if err != nil {
				return fail("缺少已核实的全球变体编号，不能操作父体或旧式变体")
			}
		}
		if !strings.HasPrefix(up, "U") || !publicationNumericID.MatchString(up[1:]) || (cached.SitelessID != nil && *cached.SitelessID != up) {
			return fail("全球变体身份已变化，请重新同步")
		}
		var links []struct {
			Parent json.Number `json:"owner_id"`
			Site   string      `json:"site_id"`
			UP     string      `json:"siteless_user_product_id"`
			Items  []struct {
				ID       string `json:"item_id"`
				Site     string `json:"site_id"`
				Logistic string `json:"logistic_type"`
			} `json:"site_items"`
		}
		code, err := s.listingGET(ctx, token, "/marketplace/user-products/"+up+"/mapping", &links, nil)
		if err != nil || code != 200 || len(links) != 1 || links[0].Parent.String() != row.sellerID || links[0].Site != "CBT" || links[0].UP != up {
			return fail("平台无法确认全球变体归属，未提交")
		}
		found := 0
		for _, v := range links[0].Items {
			if v.ID == id && v.Site == a.Site && v.Logistic == a.Logistic {
				found++
			}
		}
		if found != 1 {
			return fail("变体与站点刊登映射不唯一，未提交")
		}
		if a.Kind == "stock_nodes" {
			if a.Logistic == "cross_docking" || a.Logistic == "fulfillment" {
				return fail("当前物流方式不支持按卖家仓节点修改库存")
			}
			nodes, err := s.listingStockNodes(ctx, token, d)
			if err != nil || len(nodes) == 0 {
				return fail("平台未返回可核实的卖家库存节点，请检查站点授权和仓库配置")
			}
			return ListingActionResult{State: "verified", Locations: nodes}
		}
		payload, err := a.payload(d)
		if err != nil {
			return fail(err.Error())
		}
		if a.Kind == "net" {
			result, err := s.GetPublishedPriceAutomation(ctx, owner, store, scope, id)
			if err != nil || (result.State != "inactive" && result.State != "not_applicable") {
				return fail("已开启自动调价或无法即时确认调价状态，未改价")
			}
		}
		tx, err := s.db.Begin(ctx)
		if err != nil {
			return fail("无法登记修改请求")
		}
		defer tx.Rollback(ctx)
		if lockListingTaskScope(ctx, tx, owner, store, row) != nil || checkLockedStoreAction(ctx, tx, owner, store, storePublish, false) != nil {
			return fail("店铺权限变化，未提交")
		}
		if a.Kind == "upload" {
			err = tx.QueryRow(ctx, `
    SELECT state,message FROM app.meli_listing_actions
    WHERE store_id=$1 AND owner_user_id=$2 AND parent_seller=$3 AND up_id=$4
      AND input->>'kind'='upload' AND input->>'value'=$5 AND state IN ('verified','pending')
    ORDER BY state='verified' DESC, created_at DESC LIMIT 1`, store, owner, row.sellerID, up, a.Value).Scan(&state, &message)
			if err == nil {
				if state == "verified" && actionIdentifier.MatchString(message) {
					return ListingActionResult{State: state, Message: message}
				}
				return unknown
			}
			if !errors.Is(err, pgx.ErrNoRows) {
				return fail("无法核对图片上传记录，未上传")
			}
		}
		data, err := json.Marshal(a)
		if err != nil {
			return fail("修改内容不可用")
		}
		phase := "prepared"
		if a.Kind == "upload" {
			phase = "registered"
		}
		tag, err := tx.Exec(ctx, `INSERT INTO app.meli_listing_actions(request_id,store_id,owner_user_id,parent_seller,seller,site_id,logistic_type,listing_id,up_id,input)
  VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10::jsonb||jsonb_build_object('site_up_id',$11::text,'dispatch_phase',$12::text)) ON CONFLICT DO NOTHING`, a.Request, store, owner, row.sellerID, seller, a.Site, a.Logistic, id, up, data, siteUPID, phase)
		if err != nil {
			return fail("登记修改失败，未提交")
		}
		if tag.RowsAffected() != 1 {
			return fail("此变体有其他修改或请求编号重复，请先在原站点核实")
		}
		if tx.Commit(ctx) != nil {
			return unknown
		}
		if a.Kind == "upload" {
			pictureID, status, err := s.uploadPicture(ctx, token, mime, file)
			if status != 0 {
				return reject(fmt.Sprintf("平台拒绝图片（HTTP %d）", status))
			}
			if errors.Is(err, ErrPublicationNotReady) {
				return reject("图片请求无效")
			}
			if err != nil {
				return unknown
			}
			receiptCtx, cancelReceipt := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancelReceipt()
			tag, err := s.db.Exec(receiptCtx, `UPDATE app.meli_listing_actions SET state='verified',message=$2 WHERE request_id=$1 AND state='pending'`, a.Request, pictureID)
			if err != nil || tag.RowsAffected() != 1 {
				return unknown
			}
			return ListingActionResult{State: "verified", Message: pictureID}
		}
		// Recheck after reserving the variant, in case another update completed
		// between the initial detail read and this reservation.
		if a.Kind == "pictures" || (a.Kind == "stock" && a.Logistic != "cross_docking") {
			current, err := fetch()
			if err != nil {
				return reject("提交前无法再次确认平台变体，未更新")
			}
			current.SitelessID = &up
			if a.Kind == "pictures" {
				ids, ok := actionPictures(current)
				if !ok {
					return reject("无法确认平台当前图集，未更新")
				}
				if slices.Equal(ids, a.Pictures) {
					return s.commitListingAction(ctx, owner, store, row, scope, current, a, "", false)
				}
				if !slices.Equal(ids, a.Original) {
					return reject("平台图集已变化，未更新。请刷新后重新编辑")
				}
			} else {
				nodes, err := s.listingStockNodes(ctx, token, current)
				qty, found := a.stockAt(nodes)
				if err != nil || !found {
					return reject("无法确认此站点变体的指定库存节点，未更新")
				}
				if strconv.Itoa(qty) == a.Value {
					return s.commitListingAction(ctx, owner, store, row, scope, current, a, "", false)
				}
			}
		}
		// Consume a one-time durable dispatch permit immediately before any PUT.
		// A concurrent verifier may safely close only the still-prepared receipt.
		tag, err = s.db.Exec(ctx, `UPDATE app.meli_listing_actions
 SET input=jsonb_set(input,'{dispatch_phase}','"registered"'::jsonb)
 WHERE request_id=$1 AND owner_user_id=$2 AND store_id=$3 AND parent_seller=$4 AND seller=$5 AND site_id=$6 AND logistic_type=$7 AND listing_id=$8 AND up_id=$9
 AND state='pending' AND task_id='' AND input=($10::jsonb||jsonb_build_object('site_up_id',$11::text,'dispatch_phase','prepared'))`,
			a.Request, owner, store, row.sellerID, seller, a.Site, a.Logistic, id, up, data, siteUPID)
		if err != nil || tag.RowsAffected() != 1 {
			unknown.Message = "未确认派发许可，停止提交，请核实原请求。原请求编号：" + a.Request
			return unknown
		}
		var refusal string
		var acknowledged bool
		task, refusal, acknowledged = s.sendListingAction(ctx, token, up, id, a, payload)
		if refusal != "" {
			return reject(refusal)
		}
		if !acknowledged {
			// The provider might still receive/apply the old PUT after a timeout or
			// disconnected response. A matching local read-back is not completion.
			unknown.Message = "平台派发回执不明确，保持待核实，不会再次提交。原请求编号：" + a.Request
			receiptCtx, cancelReceipt := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			_, _ = s.db.Exec(receiptCtx, `UPDATE app.meli_listing_actions SET message=$2,input=jsonb_set(input,'{dispatch_phase}','"unknown"'::jsonb)
 WHERE request_id=$1 AND state='pending' AND input->>'dispatch_phase'='registered'`, a.Request, unknown.Message)
			cancelReceipt()
			return unknown
		}
		// Record the scoped platform receipt and task identity in the same CAS.
		// This does not certify field changes; those still require read-back.
		receiptCtx, cancelReceipt := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		tag, err = s.db.Exec(receiptCtx, `UPDATE app.meli_listing_actions
 SET task_id=$2,input=jsonb_set(input,'{dispatch_phase}','"acknowledged"'::jsonb)
 WHERE request_id=$1 AND state='pending' AND input->>'dispatch_phase'='registered'`, a.Request, task)
		cancelReceipt()
		if err != nil || tag.RowsAffected() != 1 {
			return unknown
		}
	}
	var warning string
	if task != "" {
		if !actionIdentifier.MatchString(task) {
			return unknown
		}
		var result struct {
			Task     string `json:"task_id"`
			Status   string
			Products []listingActionTaskProduct `json:"user_products"`
		}
		code, err := s.listingGET(ctx, token, "/user-products-families/tasks/"+task, &result, nil)
		if err != nil || code != 200 || result.Task != task || result.Status != "finished" || len(result.Products) == 0 {
			return unknown
		}
		var refusal string
		var known bool
		warning, refusal, known = listingActionTaskOutcome(result.Products, up, siteUPID, a)
		if !known {
			if warning != "" {
				unknown.Message = warning + "，保持待核实，不会再次提交。原请求编号：" + a.Request
			}
			return unknown
		}
		if refusal != "" {
			return reject(refusal)
		}
	}
	d, err := fetch()
	if err != nil {
		return unknown
	}
	d.SitelessID = &up
	match := false
	switch a.Kind {
	case "pause":
		match = *d.Status == "paused"
	case "resume":
		match = *d.Status == "active"
	case "delete":
		var subs []string
		match = json.Unmarshal(d.SubStatus, &subs) == nil && slices.Contains(subs, "deleted")
	case "net":
		if d.NetProceeds != nil && d.NetProceeds.Currency == "USD" {
			want, _ := strconv.ParseFloat(a.Value, 64)
			got, e := d.NetProceeds.Amount.Float64()
			match = e == nil && got == want
		}
	case "stock":
		if a.Logistic == "cross_docking" {
			match = string(d.Stock) == a.Value
		} else {
			nodes, err := s.listingStockNodes(ctx, token, d)
			qty, found := a.stockAt(nodes)
			if err != nil || !found {
				unknown.Message = "暂时无法读取此变体的指定库存节点，修改结果待核实"
				return unknown
			}
			match = strconv.Itoa(qty) == a.Value
		}
	case "pictures":
		ids, ok := actionPictures(d)
		match = ok && slices.Equal(ids, a.Pictures)
	case "title":
		match = d.Family != nil && a.Confirm == "family:"+d.Family.String() && d.FamilyName != nil && *d.FamilyName == a.Value
	case "description":
		text, e := s.GetPublishedDescription(ctx, owner, store, scope, id)
		match = e == nil && strings.TrimSpace(text) == strings.TrimSpace(a.Value)
	case "package":
		var attrs []publication.Attribute
		if json.Unmarshal(d.Attributes, &attrs) != nil {
			return unknown
		}
		match = true
		for key, value := range a.Package {
			found := 0
			for _, attr := range attrs {
				if attr.ID != packKeys[key] {
					continue
				}
				v := attr.ValueName
				if len(attr.Values) == 1 {
					v = attr.Values[0].Name
				}
				got, e := importPackageMetric(importProductAttribute{ID: attr.ID, Value: v})
				want, _ := strconv.ParseFloat(value, 64)
				actual, _ := strconv.ParseFloat(got, 64)
				if e == nil && actual == want {
					found++
				}
			}
			if found != 1 {
				match = false
			}
		}
	}
	if !match {
		return unknown
	}
	return s.commitListingAction(ctx, owner, store, row, scope, d, a, warning, true)
}

func (s *Service) commitListingAction(ctx context.Context, owner, store string, row tokenSnapshot, scope ListingScope, d listingDetail, a ListingAction, warning string, changed bool) ListingActionResult {
	pending := ListingActionResult{State: "pending", Message: "平台已回读，ERP 保存待核实，请点击核实结果"}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return pending
	}
	defer tx.Rollback(ctx)
	if lockListingTaskScope(ctx, tx, owner, store, row) != nil || checkLockedStoreOperations(ctx, tx, owner, store) != nil {
		return pending
	}
	tag, err := tx.Exec(ctx, `UPDATE app.meli_listing_actions SET state='verified',message=$2 WHERE request_id=$1 AND state='pending'`, a.Request, warning)
	if err != nil || tag.RowsAffected() != 1 {
		return pending
	}
	// A later notification may already have advanced the local item.
	// Do not project stale packaging into the product library.
	var current bool
	err = tx.QueryRow(ctx, `SELECT CASE
        WHEN NOT COALESCE(pg_input_is_valid(details->>'last_updated','timestamptz'),false) THEN true
        WHEN pg_input_is_valid($6::text,'timestamptz') THEN $6::text::timestamptz >= (details->>'last_updated')::timestamptz
        ELSE false END
        FROM app.meli_published_listings WHERE store_id=$1 AND site_id=$2 AND logistic_type=$3
        AND listing_id=$4 AND details->>'seller_id'=$5 FOR UPDATE`, store, scope.Site, scope.Logistic, d.ID, d.Seller.String(), d.LastUpdated).Scan(&current)
	if err != nil || !current {
		return pending
	}
	if saveListingDetail(ctx, tx, store, scope, &d) != nil {
		return pending
	}
	if a.Kind == "package" {
		var product, key, sku string
		err = tx.QueryRow(ctx, `SELECT p.own_product_id::text,i.variant_key,i.seller_sku
    FROM app.cbt_publication_identities i JOIN app.cbt_publication_attempts p USING(store_id,request_id)
    WHERE p.store_id=$1 AND p.owner_user_id=$2 AND p.parent_seller_id=$3 AND p.site_seller_id=$4 AND p.site_id=$5 AND p.logistic_type=$6
    AND i.verified_listing->>'ItemID'=$7 AND i.verified_listing->>'SitelessUPID'=$8 AND i.verified_listing->>'SiteUPID'=$9`,
			store, owner, row.sellerID, d.Seller.String(), a.Site, a.Logistic, d.ID, *d.SitelessID, *d.UserProduct).Scan(&product, &key, &sku)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return pending
		}
		if err == nil {
			patch, err := json.Marshal(a.Package)
			if err != nil {
				return pending
			}
			tag, err = tx.Exec(ctx, `UPDATE app.own_products SET listing_fields=CASE WHEN $3='single' THEN listing_fields||$5::jsonb
     ELSE jsonb_set(listing_fields,'{variants}',(SELECT jsonb_agg(CASE WHEN v->>'variant_id'=$3 THEN v||$5::jsonb ELSE v END ORDER BY pos)
      FROM jsonb_array_elements(listing_fields->'variants') WITH ORDINALITY AS t(v,pos))) END,revision=revision+1,updated_at=now()
     WHERE owner_user_id=$1 AND id=$2 AND archived_at IS NULL AND updated_at<=(SELECT created_at FROM app.meli_listing_actions WHERE request_id=$6)
     AND CASE WHEN $3='single' THEN listing_fields->>'seller_sku'=$4 AND COALESCE(jsonb_array_length(listing_fields->'variants'),0)=0
     ELSE (SELECT count(*)=1 AND bool_and(v->>'seller_sku'=$4) FROM jsonb_array_elements(listing_fields->'variants') v WHERE v->>'variant_id'=$3) END`,
				owner, product, key, sku, patch, a.Request)
			if err != nil {
				return pending
			}
			if tag.RowsAffected() != 1 {
				msg := "平台包装已更新，关联产品或变体已变化，请核对产品库，未覆盖原资料"
				if _, err = tx.Exec(ctx, `UPDATE app.meli_listing_actions SET message=$2 WHERE request_id=$1`, a.Request, msg); err != nil {
					return pending
				}
				pending = ListingActionResult{State: "verified", Message: msg}
			}
		}
	}
	if changed && (a.Confirm == "shared" || a.Kind == "title") {
		// Schedule sibling reads only. Never copy one marketplace's values into another.
		_, err = tx.Exec(ctx, `INSERT INTO app.meli_order_listing_backfills AS b
   (store_id,owner_user_id,parent_seller_id,site_id,logistic_type,seller_id,listing_id,refresh_after)
   SELECT l.store_id,$2,$3,l.site_id,l.logistic_type,l.details->>'seller_id',l.listing_id,(SELECT created_at FROM app.meli_listing_actions WHERE request_id=$10)
   FROM app.meli_published_listings l WHERE l.store_id=$1 AND l.listing_id<>$4
   AND EXISTS(SELECT FROM jsonb_array_elements($5::jsonb) m WHERE m->>'site_id'=l.site_id AND m->>'logistic_type'=l.logistic_type AND m->>'user_id'=l.details->>'seller_id')
   AND (CASE WHEN $6='title' THEN l.site_id=$7 AND l.details->>'family_id'=$8 ELSE l.details->>'siteless_user_product_id'=$9 END)
   ON CONFLICT(store_id,owner_user_id,parent_seller_id,site_id,logistic_type,seller_id,listing_id) DO UPDATE
   SET refresh_after=EXCLUDED.refresh_after,state='queued',failures=0,error_code='',lease_token=NULL,lease_until=NULL,finished_at=NULL,updated_at=now(),next_due_at=now()
   WHERE b.refresh_after IS NULL OR b.refresh_after<EXCLUDED.refresh_after`, store, owner, row.sellerID, d.ID, row.marketsJSON, a.Kind, a.Site, d.Family, *d.SitelessID, a.Request)
		if err != nil {
			return pending
		}
	}
	if tx.Commit(ctx) != nil {
		return pending
	}
	if pending.State == "verified" {
		return pending
	}
	return ListingActionResult{State: "verified", Message: warning}
}

func (s *Service) uploadPicture(ctx context.Context, token, mime string, file bytes.Buffer) (string, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.apiURL+"/pictures/items/upload", &file)
	if err != nil {
		return "", 0, ErrPublicationNotReady
	}
	req.Header.Set("Content-Type", mime)
	req.Header.Set("Authorization", "Bearer "+token)
	req.GetBody = nil
	client := *s.client
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return "", 0, ErrPublicationReadback
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 && resp.StatusCode < 500 && resp.StatusCode != 408 {
		return "", resp.StatusCode, ErrPublicationNotReady
	}
	var pic struct{ ID string }
	raw, e := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if e != nil || (resp.StatusCode != 200 && resp.StatusCode != 201) || json.Unmarshal(raw, &pic) != nil || !actionIdentifier.MatchString(pic.ID) {
		return "", 0, ErrPublicationReadback
	}
	return pic.ID, 0, nil
}
