package meli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Fan6512/una-seller/backend/internal/collections"
	"github.com/Fan6512/una-seller/backend/internal/publication"
)

type ChartRequest struct {
	Store    string      `json:"store_id"`
	Revision int64       `json:"expected_revision"`
	Brand    *string     `json:"brand_override"`
	Sites    []string    `json:"sites"`
	Create   *ChartDraft `json:"create"`
}
type ChartDraft struct {
	Name    string                      `json:"name"`
	Main    string                      `json:"main"`
	Measure string                      `json:"measure"`
	Rows    []map[string]chartDraftCell `json:"rows"`
}

// A list cell may carry several option IDs. Older clients send scalar cells.
type chartDraftCell []string

func (c *chartDraftCell) UnmarshalJSON(data []byte) error {
	if len(data) > 0 && data[0] == '"' {
		var value string
		if err := json.Unmarshal(data, &value); err != nil {
			return err
		}
		*c = chartDraftCell{value}
		return nil
	}
	return json.Unmarshal(data, (*[]string)(c))
}

type ChartSelection struct {
	ID   string            `json:"id"`
	Rows map[string]string `json:"rows"`
}
type chartValue struct {
	ID     string `json:"id,omitempty"`
	Name   string `json:"name"`
	Struct *struct {
		Number float64 `json:"number"`
		Unit   string  `json:"unit"`
	} `json:"struct,omitempty"`
}
type chartAttr struct {
	ID     string       `json:"id"`
	Values []chartValue `json:"values"`
}
type chartRow struct {
	ID         string      `json:"id,omitempty"`
	Sites      []string    `json:"sites,omitempty"`
	Attributes []chartAttr `json:"attributes"`
}
type sizeChart struct {
	ID         string            `json:"id"`
	Names      map[string]string `json:"names"`
	Seller     json.Number       `json:"seller_id,omitempty"`
	Site       string            `json:"site_id"`
	Domain     string            `json:"domain_id"`
	Type       string            `json:"type"`
	Main       string            `json:"main_attribute_id"`
	Measure    string            `json:"measure_type"`
	Attributes []chartAttr       `json:"attributes"`
	Rows       []chartRow        `json:"rows"`
}
type chartField struct {
	ID     string       `json:"id"`
	Name   string       `json:"name"`
	Type   string       `json:"value_type"`
	Tags   []string     `json:"tags"`
	Values []chartValue `json:"values"`
	Unit   string       `json:"default_unit_id"`
	Max    int          `json:"value_max_length"`
}
type chartSpec struct {
	Input      *chartSpec   `json:"input"`
	Groups     []chartSpec  `json:"groups"`
	Components []chartSpec  `json:"components"`
	Attributes []chartField `json:"attributes"`
	UI         struct {
		Max int `json:"max_allowed"`
	} `json:"ui_config"`
	Component string `json:"component"`
}

func (s chartSpec) walk(fn func(chartSpec)) {
	fn(s)
	if s.Input != nil {
		s.Input.walk(fn)
	}
	for _, v := range s.Groups {
		v.walk(fn)
	}
	for _, v := range s.Components {
		v.walk(fn)
	}
}

type ChartCatalog struct {
	Domain        string       `json:"domain"`
	CreationIssue string       `json:"creation_issue,omitempty"`
	Headers       []chartAttr  `json:"headers"`
	Fields        []chartField `json:"fields"`
	Charts        []sizeChart  `json:"charts"`
	Limit         int          `json:"limit"`
	Created       string       `json:"created,omitempty"`
}

func chartError(format string, args ...any) error {
	return PublicationInputError{fmt.Errorf(format, args...)}
}

var chartDomain = regexp.MustCompile("^CBT-[A-Z0-9_]+$")
var chartDecimal = regexp.MustCompile("^[0-9]+([.][0-9]+)?$")

// Only server-built paths and payloads. Never replay a chart creation.
func (s *Service) chartPost(ctx context.Context, token, path string, body any, out any) (int, error) {
	data, err := json.Marshal(body)
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.apiURL+path, bytes.NewReader(data))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.GetBody = nil
	client := *s.client
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	if e := s.checkStoreReadPermit(ctx); e != nil {
		return 0, e
	}
	res, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer res.Body.Close()
	data, err = io.ReadAll(io.LimitReader(res.Body, (8<<20)+1))
	if err != nil || len(data) > 8<<20 {
		return res.StatusCode, ErrListingResponse
	}
	if res.StatusCode != 200 && res.StatusCode != 201 {
		return res.StatusCode, ErrListingResponse
	}
	return res.StatusCode, json.Unmarshal(data, out)
}
func chartProductAttr(f collections.ListingFields, id string) chartValue {
	if f.CategoryAttributes != nil {
		for _, a := range *f.CategoryAttributes {
			if a.CategoryID == f.CategoryID && a.ID == id {
				return chartValue{ID: a.ValueID, Name: strings.TrimSpace(a.Value)}
			}
		}
	}
	return chartValue{}
}
func chartCell(attrs []chartAttr, id string) chartValue {
	values := chartCellValues(attrs, id)
	if len(values) != 1 {
		return chartValue{}
	}
	return values[0]
}

func chartCellValues(attrs []chartAttr, id string) []chartValue {
	var found []chartValue
	seen := false
	for _, a := range attrs {
		if a.ID == id {
			if seen {
				return nil
			}
			seen = true
			found = a.Values
		}
	}
	return found
}

func (s *Service) chartCatalog(ctx context.Context, auth AuthorizedStore, f collections.ListingFields, editing bool) (ChartCatalog, error) {
	c := ChartCatalog{Charts: []sizeChart{}, Fields: []chartField{}}
	if !cbtCategoryID.MatchString(f.CategoryID) {
		return c, chartError("请先保存 CBT 类目")
	}
	get := func(path string, out any) bool {
		status, e := s.listingGET(ctx, auth.AccessToken, path, out, nil)
		return status == 200 && e == nil
	}
	var category struct {
		ID       string `json:"id"`
		Settings struct {
			Domain string `json:"catalog_domain"`
		} `json:"settings"`
	}
	if !get("/categories/"+f.CategoryID, &category) || category.ID != f.CategoryID || !chartDomain.MatchString(category.Settings.Domain) {
		return c, chartError("无法确认商品类目的官方领域")
	}
	domain := category.Settings.Domain
	c.Domain = strings.TrimPrefix(domain, "CBT-")
	var active struct {
		Domains []struct {
			ID string `json:"domain_id"`
		} `json:"domains"`
	}
	if !get("/catalog/charts/CBT/configurations/active_domains", &active) {
		return c, chartError("无法读取尺码表适用领域")
	}
	supported := false
	for _, d := range active.Domains {
		if d.ID == domain {
			supported = true
		}
	}
	if !supported {
		return c, chartError("当前商品领域 %s 未开放尺码表", domain)
	}
	path := "/domains/" + domain + "/technical_specs"
	var spec chartSpec
	if !get(path, &spec) {
		return c, chartError("无法获取领域技术规格")
	}
	var filters []chartAttr
	var issue error
	spec.walk(func(node chartSpec) {
		for _, a := range node.Attributes {
			if !slices.Contains(a.Tags, "grid_template_required") {
				continue
			}
			v := chartProductAttr(f, a.ID)
			if v.ID == "" {
				issue = chartError("请先在商品详情保存官方属性 %s 的选项", a.ID)
				return
			}
			if len(a.Values) > 0 {
				idx := slices.IndexFunc(a.Values, func(x chartValue) bool { return x.ID == v.ID })
				if idx < 0 {
					issue = chartError("商品属性 %s 与官方规格不符", a.ID)
					return
				}
				v = a.Values[idx]
			}
			filters = append(filters, chartAttr{a.ID, []chartValue{v}})
		}
	})
	if issue != nil {
		return c, issue
	}
	if len(filters) == 0 {
		return c, chartError("未取得尺码表的必填筛选属性")
	}
	c.Headers = slices.Clone(filters)
	brand := chartProductAttr(f, "BRAND")
	if brand.Name == "" {
		brand.Name = strings.TrimSpace(f.Brand)
	}
	if brand.Name != "" && chartCell(c.Headers, "BRAND").Name == "" {
		c.Headers = append(c.Headers, chartAttr{"BRAND", []chartValue{brand}})
	}
	if editing {
		var grid chartSpec
		if _, e := s.chartPost(ctx, auth.AccessToken, path+"?section=grids", map[string]any{"type": "SPECIFIC", "attributes": filters}, &grid); e != nil {
			c.CreationIssue = "无法获取店铺自定义尺码表规格，可查看已有表，请重新同步后再新建"
		}
		seen := map[string]bool{}
		grid.walk(func(n chartSpec) {
			if n.Component == "GRID" && n.UI.Max > 0 {
				c.Limit = n.UI.Max
			}
			for _, a := range n.Attributes {
				if seen[a.ID] {
					continue
				}
				seen[a.ID] = true
				if a.ID == "GENDER" || a.ID == "BRAND" || slices.Contains(a.Tags, "grid_filter") || slices.Contains(a.Tags, "grid_template_required") {
					if chartCell(c.Headers, a.ID) == (chartValue{}) {
						v := chartProductAttr(f, a.ID)
						if v.Name != "" || v.ID != "" {
							c.Headers = append(c.Headers, chartAttr{a.ID, []chartValue{v}})
						} else if slices.Contains(a.Tags, "required") {
							c.CreationIssue = fmt.Sprintf("请先填写尺码表公共属性 %s", a.ID)
						}
					}
					continue
				}
				c.Fields = append(c.Fields, a)
			}
		})
		if len(c.Fields) == 0 && c.CreationIssue == "" {
			c.CreationIssue = "未取得尺码表列定义，暂不能新建"
		}
	}
	var query []map[string]any
	for _, a := range filters {
		v := a.Values[0]
		query = append(query, map[string]any{"id": a.ID, "values": []map[string]string{{"id": v.ID, "value": v.Name}}})
	}
	search := map[string]any{"domain_id": c.Domain, "site_id": "CBT", "seller_id": json.Number(auth.SellerID), "attributes": query}
	seenIDs := map[string]bool{}
	for offset := 0; ; {
		var page struct {
			Paging struct{ Total, Offset int } `json:"paging"`
			Charts []sizeChart                 `json:"charts"`
		}
		endpoint := "/catalog/charts/search"
		if offset > 0 {
			endpoint += fmt.Sprintf("?offset=%d", offset)
		}
		if _, e := s.chartPost(ctx, auth.AccessToken, endpoint, search, &page); e != nil || page.Charts == nil || page.Paging.Offset != offset {
			return c, chartError("尺码表同步不完整，请重新同步")
		}
		for _, t := range page.Charts {
			if !publicationNumericID.MatchString(t.ID) || seenIDs[t.ID] || t.Domain != c.Domain || t.Site != "CBT" || t.Type != "BRAND" && (t.Type != "SPECIFIC" || t.Seller.String() != auth.SellerID) {
				continue
			}
			match := true
			for _, a := range filters {
				if chartCell(t.Attributes, a.ID).ID != a.Values[0].ID {
					match = false
				}
			}
			if !match {
				continue
			}
			seenIDs[t.ID] = true
			c.Charts = append(c.Charts, t)
		}
		offset += len(page.Charts)
		if offset >= page.Paging.Total {
			break
		}
		if len(page.Charts) == 0 {
			return c, chartError("尺码表分页不完整")
		}
	}
	return c, nil
}

func (c ChartCatalog) payload(d ChartDraft, sites []string) (map[string]any, error) {
	if c.CreationIssue != "" {
		return nil, chartError("%s", c.CreationIssue)
	}
	name := strings.TrimSpace(d.Name)
	if name == "" || utf8.RuneCountInString(name) > 60 || strings.IndexFunc(name, func(r rune) bool { return r != ' ' && !unicode.IsLetter(r) && !unicode.IsDigit(r) }) >= 0 {
		return nil, chartError("尺码表名称仅允许字母、数字和空格，最多 60 个字符")
	}
	for _, t := range c.Charts {
		for _, n := range t.Names {
			if strings.EqualFold(n, name) {
				return nil, chartError("尺码表名称已存在，请更名")
			}
		}
	}
	if len(sites) == 0 || len(d.Rows) == 0 || c.Limit > 0 && len(d.Rows) > c.Limit {
		return nil, chartError("请选择站点，并按官方行数限制填写尺码")
	}
	if chartCell(c.Headers, "BRAND").Name == "" || chartCell(c.Headers, "GENDER").ID == "" {
		return nil, chartError("尺码表需要真实品牌和官方性别属性")
	}
	if d.Measure != "BODY_MEASURE" && d.Measure != "CLOTHING_MEASURE" && d.Measure != "MIXED_MEASURE" {
		return nil, chartError("请选择测量方式")
	}
	columns := map[string]chartField{}
	measures := map[string]bool{}
	for _, a := range c.Fields {
		skip := false
		for _, tag := range []string{"BODY_MEASURE", "CLOTHING_MEASURE"} {
			if slices.Contains(a.Tags, tag) {
				measures[tag] = true
				if d.Measure != tag && d.Measure != "MIXED_MEASURE" {
					skip = true
				}
			}
		}
		if !skip {
			columns[a.ID] = a
		}
	}
	if (d.Measure == "MIXED_MEASURE" && len(measures) != 2) || (d.Measure != "MIXED_MEASURE" && len(measures) > 0 && !measures[d.Measure]) || len(measures) == 0 && d.Measure != "BODY_MEASURE" {
		return nil, chartError("当前领域不支持该测量方式")
	}
	if !slices.Contains(columns[d.Main].Tags, "main_attribute_candidate") {
		return nil, chartError("请选择官方允许的主尺码列")
	}
	names := map[string]string{}
	var mains []map[string]string
	targets := append([]string{"CBT"}, sites...)
	for _, site := range targets {
		if _, ok := names[site]; ok {
			return nil, chartError("站点重复")
		}
		names[site] = name
		mains = append(mains, map[string]string{"id": d.Main, "site_id": site})
	}
	var rows []chartRow
	seen := map[string]bool{}
	unique := map[string]map[string]bool{}
	for i, raw := range d.Rows {
		row := chartRow{Sites: targets}
		for key, v := range raw {
			if _, ok := columns[key]; !ok && len(v) > 0 && (len(v) != 1 || v[0] != "") {
				return nil, chartError("不支持的列 %s", key)
			}
		}
		for _, a := range c.Fields {
			if _, ok := columns[a.ID]; !ok {
				continue
			}
			cell := raw[a.ID]
			if len(cell) == 0 || len(cell) == 1 && strings.TrimSpace(cell[0]) == "" {
				if a.ID == "SIZE" && d.Main != "SIZE" {
					continue
				}
				if a.ID == d.Main || slices.Contains(a.Tags, "required") {
					return nil, chartError("第 %d 行缺少 %s", i+1, a.ID)
				}
				continue
			}
			if len(cell) > 1 && (a.Type != "list" || !slices.Contains(a.Tags, "multivalued") || a.ID == d.Main || a.ID == "SIZE") {
				return nil, chartError("第 %d 行 %s 只允许一个值", i+1, a.ID)
			}
			if a.Type == "list" {
				values := make([]chartValue, 0, len(cell))
				chosen := map[string]bool{}
				if unique[a.ID] == nil && slices.Contains(a.Tags, "unique") {
					unique[a.ID] = map[string]bool{}
				}
				for _, id := range cell {
					index := slices.IndexFunc(a.Values, func(v chartValue) bool { return id != "" && v.ID == id })
					if index < 0 {
						return nil, chartError("第 %d 行请使用 %s 官方选项", i+1, a.ID)
					}
					if chosen[id] || unique[a.ID][id] {
						return nil, chartError("第 %d 行 %s 的选项重复", i+1, a.ID)
					}
					chosen[id] = true
					if unique[a.ID] != nil {
						unique[a.ID][id] = true
					}
					values = append(values, a.Values[index])
				}
				row.Attributes = append(row.Attributes, chartAttr{a.ID, values})
				continue
			}
			val := strings.TrimSpace(cell[0])
			if strings.IndexFunc(val, unicode.IsControl) >= 0 || a.Max > 0 && utf8.RuneCountInString(val) > a.Max {
				return nil, chartError("第 %d 行 %s 格式不符合要求", i+1, a.ID)
			}
			v := chartValue{Name: val}
			switch a.Type {
			case "number_unit", "number":
				n, err := strconv.ParseFloat(val, 64)
				if err != nil || !chartDecimal.MatchString(val) || a.Type == "number_unit" && a.Unit == "" {
					return nil, chartError("第 %d 行 %s 数值或单位无效", i+1, a.ID)
				}
				if a.ID == "FOOT_LENGTH" || a.ID == "FOOT_LENGTH_TO" {
					if a.Unit != "cm" || n < 5 || n > 40 {
						return nil, chartError("第 %d 行脚长须为 5 至 40 cm", i+1)
					}
				}
				v.Name = strconv.FormatFloat(n, 'f', -1, 64)
				if a.Type == "number_unit" {
					v.Struct = &struct {
						Number float64 `json:"number"`
						Unit   string  `json:"unit"`
					}{n, a.Unit}
					v.Name += " " + a.Unit
				}
			case "string":
			default:
				return nil, chartError("暂不支持 %s 的字段类型", a.ID)
			}
			row.Attributes = append(row.Attributes, chartAttr{a.ID, []chartValue{v}})
		}
		main := chartCell(row.Attributes, d.Main).Name
		if main == "" || seen[main] {
			return nil, chartError("第 %d 行主尺码缺失或重复", i+1)
		}
		seen[main] = true
		if d.Main != "SIZE" {
			size := chartCell(row.Attributes, "SIZE").Name
			if size == "" {
				row.Attributes = append(row.Attributes, chartAttr{"SIZE", []chartValue{{Name: main}}})
			} else if size != main {
				return nil, chartError("第 %d 行 SIZE 与主尺码不一致", i+1)
			}
		}
		rows = append(rows, row)
	}
	return map[string]any{"domain_id": c.Domain, "type": "SPECIFIC", "measure_type": d.Measure, "site_id": "CBT", "names": names, "main_attribute": map[string]any{"attributes": mains}, "attributes": c.Headers, "rows": rows}, nil
}

func (s *Service) ProductCharts(ctx context.Context, owner string, p collections.OwnProduct, in ChartRequest) (ChartCatalog, error) {
	var empty ChartCatalog
	if p.Archived || in.Revision != p.Revision || !validUUID(in.Store) {
		return empty, ErrPublicationConflict
	}
	action := storeSafeRead
	if in.Create != nil {
		action = storePublish
	}
	if err := s.requireStoreAction(ctx, owner, in.Store, action, false); err != nil {
		return empty, err
	}
	ctx = withStoreActionScope(ctx, owner, in.Store, action, false)
	auth, err := s.RequireStoreConnection(ctx, owner, in.Store)
	if err != nil || !auth.Verified {
		return empty, ErrSiteNotAuthorized
	}
	for _, site := range in.Sites {
		if !slices.ContainsFunc(auth.Markets, func(m Marketplace) bool { return m.SiteID == site && m.LogisticType == "remote" }) {
			return empty, ErrSiteNotAuthorized
		}
	}
	f, err := (PublicationCopyRules{}).apply(p.ListingFields, PublicationConfirmation{Brand: in.Brand})
	if err != nil {
		return empty, err
	}
	c, err := s.chartCatalog(ctx, auth, f, true)
	if err != nil || in.Create == nil {
		return c, err
	}
	payload, err := c.payload(*in.Create, in.Sites)
	if err != nil {
		return empty, err
	}
	name := strings.TrimSpace(in.Create.Name)
	// Lock store policy, seller identity and the product revision only until reservation.
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return empty, err
	}
	defer tx.Rollback(ctx)
	if err = checkLockedStoreAction(ctx, tx, owner, in.Store, storePublish, false); err != nil {
		return empty, err
	}
	tag, err := tx.Exec(ctx, `INSERT INTO app.size_chart_uploads(owner_user_id,store_id,name)
 SELECT c.owner_user_id,c.id,lower($3) FROM app.meli_store_connections c JOIN app.own_products p ON p.owner_user_id=c.owner_user_id
 WHERE c.id=$2 AND c.owner_user_id=$1 AND c.status='connected' AND c.seller_id=$4 AND c.marketplaces_status='verified'
 AND c.marketplaces=$5::jsonb AND c.access_token_ciphertext=$6 AND c.access_token_expires_at>now()
 AND p.id=$7 AND p.revision=$8 AND p.archived_at IS NULL FOR SHARE OF p ON CONFLICT DO NOTHING`,
		owner, in.Store, name, auth.SellerID, string(auth.marketsJSON), auth.accessCipher, p.ID, p.Revision)
	if err != nil {
		return empty, err
	}
	if tag.RowsAffected() != 1 {
		return empty, chartError("授权或商品已变化，或同名上传待核实，请同步后检查，勿重复上传")
	}
	if err = tx.Commit(ctx); err != nil {
		return empty, err
	}
	var created struct {
		ID string `json:"id"`
	}
	status, err := s.chartPost(ctx, auth.AccessToken, "/catalog/charts", payload, &created)
	if err != nil || !publicationNumericID.MatchString(created.ID) {
		if status == 400 || status == 422 || status == 401 || status == 403 || status == 429 {
			if _, e := s.db.Exec(ctx, "DELETE FROM app.size_chart_uploads WHERE owner_user_id=$1 AND store_id=$2 AND name=lower($3)", owner, in.Store, name); e != nil {
				return empty, e
			}
			if status == 429 {
				return empty, chartError("平台限频（HTTP 429），请稍后手动提交尺码表")
			}
			if status == 401 || status == 403 {
				return empty, chartError("平台拒绝尺码表上传（HTTP %d），请检查店铺授权和权限", status)
			}
			return empty, chartError("平台拒绝尺码表（HTTP %d），请检查表名、尺码和测量值", status)
		}
		return empty, ErrPublicationReadback
	}
	c.Created = created.ID
	return c, nil
}

func (c ChartCatalog) bind(f collections.ListingFields, site string, selection ChartSelection) (map[string]string, error) {
	index := slices.IndexFunc(c.Charts, func(t sizeChart) bool { return t.ID == selection.ID })
	if index < 0 {
		return nil, chartError("尺码表与当前店铺、领域或性别不符，请重新同步")
	}
	t := c.Charts[index]
	if t.Main == "" {
		return nil, chartError("尺码表缺少主尺码定义，请重新同步")
	}
	if b := chartCell(t.Attributes, "BRAND"); b.Name != "" && !strings.EqualFold(b.Name, chartCell(c.Headers, "BRAND").Name) {
		return nil, chartError("尺码表品牌与商品不符")
	}
	sizes := map[string]string{}
	bind := func(key, sku string, attrs *[]collections.ListingCategoryAttribute) error {
		id := selection.Rows[key]
		if !strings.HasPrefix(id, t.ID+":") || !publicationNumericID.MatchString(strings.TrimPrefix(id, t.ID+":")) {
			return chartError("%s 缺少有效尺码行", sku)
		}
		for _, row := range t.Rows {
			if row.ID != id {
				continue
			}
			if len(row.Sites) > 0 && !slices.Contains(row.Sites, site) {
				return chartError("%s 的尺码行不适用于 %s", sku, site)
			}
			size := chartCell(row.Attributes, "SIZE").Name
			if size == "" || chartCell(row.Attributes, t.Main).Name != size || sizes[key] != "" {
				return chartError("%s 的尺码行无效或重复", sku)
			}
			if attrs != nil {
				for _, a := range *attrs {
					if a.CategoryID != f.CategoryID {
						continue
					}
					if a.ID == "SIZE" && a.Value != size {
						return chartError("%s 的商品尺码与所选行不符", sku)
					}
					if a.ID == "SIZE" {
						continue
					}
					for _, cell := range row.Attributes {
						if cell.ID != a.ID {
							continue
						}
						values := chartCellValues(row.Attributes, a.ID)
						if !slices.ContainsFunc(values, func(v chartValue) bool {
							if v.ID != "" && a.ValueID != "" {
								return v.ID == a.ValueID
							}
							return v.Name != "" && v.Name == a.Value
						}) {
							return chartError("%s 的 %s 与所选行不符", sku, a.ID)
						}
						break
					}
				}
			}
			sizes[key] = size
		}
		if sizes[key] == "" {
			return chartError("%s 的尺码行已失效", sku)
		}
		return nil
	}
	if f.Variants == nil || len(*f.Variants) == 0 {
		if e := bind(publication.SingleKey, f.SellerSKU, f.CategoryAttributes); e != nil {
			return nil, e
		}
	} else {
		for _, v := range *f.Variants {
			if e := bind(v.VariantID, v.SellerSKU, v.CategoryAttributes); e != nil {
				return nil, e
			}
			if saved := strings.TrimSpace(v.Attributes["SIZE"]); saved != "" && saved != sizes[v.VariantID] {
				return nil, chartError("%s 的变体尺码与所选行不符", v.SellerSKU)
			}
		}
	}
	if len(selection.Rows) != len(sizes) {
		return nil, chartError("商品变体已变化，请重选尺码行")
	}
	return sizes, nil
}

// Only a source row is fixed by the request. Mercado Libre resolves destination rows independently.
type chartBinding struct{ grid, row, size string }

func readChartBinding(attrs []publication.Attribute) (chartBinding, bool) {
	var b chartBinding
	for _, a := range attrs {
		var dst *string
		switch a.ID {
		case "SIZE_GRID_ID":
			dst = &b.grid
		case "SIZE_GRID_ROW_ID":
			dst = &b.row
		case "SIZE":
			dst = &b.size
		default:
			continue
		}
		if *dst != "" || len(a.Values) > 1 {
			return b, false
		}
		name, id := a.ValueName, a.ValueID
		if len(a.Values) == 1 {
			v := a.Values[0]
			if name != "" && v.Name != "" && name != v.Name || id != "" && v.ID != "" && id != v.ID {
				return b, false
			}
			if name == "" {
				name = v.Name
			}
			if id == "" {
				id = v.ID
			}
		}
		if a.ID != "SIZE" && id != "" {
			if name != "" && id != name {
				return b, false
			}
			name = id
		}
		if name == "" {
			return b, false
		}
		*dst = name
	}
	return b, b.size != "" && publicationNumericID.MatchString(b.grid) && strings.HasPrefix(b.row, b.grid+":") && publicationNumericID.MatchString(strings.TrimPrefix(b.row, b.grid+":"))
}

func requestedChartBindings(body []byte) (map[string]chartBinding, error) {
	if !bytes.Contains(body, []byte(`"SIZE_GRID_ID"`)) {
		return nil, nil
	}
	if body[0] != '[' {
		body = append(append([]byte{'['}, body...), ']')
	}
	var items []publicationUP
	if json.Unmarshal(body, &items) != nil || len(items) == 0 {
		return nil, ErrPublicationReadback
	}
	if !slices.ContainsFunc(items, func(item publicationUP) bool {
		return slices.ContainsFunc(item.Attributes, func(a publication.Attribute) bool { return a.ID == "SIZE_GRID_ID" })
	}) {
		return nil, nil
	}
	bySKU := map[string]chartBinding{}
	for _, item := range items {
		sku := ""
		for _, a := range item.Attributes {
			if a.ID == "SELLER_SKU" {
				sku = a.ValueName
			}
		}
		binding, ok := readChartBinding(item.Attributes)
		if !ok || sku == "" || bySKU[sku].grid != "" {
			return nil, ErrPublicationReadback
		}
		bySKU[sku] = binding
	}
	return bySKU, nil
}
