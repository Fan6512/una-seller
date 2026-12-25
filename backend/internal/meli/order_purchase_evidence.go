package meli

import (
	"encoding/json"
	"net/url"
	"regexp"
	"strings"
)

// PurchaseProduct is a read-time projection of a verified cached listing.
// It is never an order snapshot, a publication payload or an official write.
type OrderPurchaseProduct struct {
	Title       string                    `json:"title,omitempty"`
	FamilyName  string                    `json:"family_name,omitempty"`
	CategoryID  string                    `json:"category_id,omitempty"`
	SKU         string                    `json:"sku,omitempty"`
	Attributes  []OrderVariationAttribute `json:"attributes,omitempty"`
	Pictures    []string                  `json:"pictures,omitempty"`
	Description string                    `json:"description,omitempty"`
	LastUpdated string                    `json:"last_updated,omitempty"`
}

var orderPictureDimensions = regexp.MustCompile(`^[1-9][0-9]{0,4}x[1-9][0-9]{0,4}$`)

func orderEvidenceString(raw json.RawMessage, limit int) string {
	var value string
	if json.Unmarshal(raw, &value) != nil || len(value) > limit {
		return ""
	}
	return strings.TrimSpace(value)
}
func orderEvidenceObject(raw json.RawMessage) map[string]json.RawMessage {
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) != nil {
		return nil
	}
	return obj
}
func orderEvidenceArray(raw json.RawMessage, limit int) []json.RawMessage {
	var rows []json.RawMessage
	if json.Unmarshal(raw, &rows) != nil || len(rows) > limit {
		return nil
	}
	return rows
}
func strictOrderImage(raw string) bool {
	if !orderImageURLAllowed(raw) {
		return false
	}
	u, err := url.Parse(raw)
	return err == nil && u.Port() == ""
}
func verifiedOrderOriginalPicture(raw json.RawMessage, thumbnail string) string {
	picture := orderEvidenceObject(raw)
	link := orderEvidenceString(picture["secure_url"], 2048)
	size := orderEvidenceString(picture["size"], 20)
	maxSize := orderEvidenceString(picture["max_size"], 20)
	// Do not reconstruct an -O URL from a thumbnail or claim unknown size.
	if !strictOrderImage(link) || link == thumbnail || size != maxSize || !orderPictureDimensions.MatchString(size) {
		return ""
	}
	return link
}
func orderEvidenceAttributes(raw json.RawMessage, complete bool) []OrderVariationAttribute {
	rows := orderEvidenceArray(raw, 100)
	var result []OrderVariationAttribute
	for _, entry := range rows {
		obj := orderEvidenceObject(entry)
		name := orderEvidenceString(obj["name"], 300)
		value := orderEvidenceString(obj["value_name"], 1000)
		if name == "" || value == "" {
			if complete {
				return nil
			}
			continue
		}
		result = append(result, OrderVariationAttribute{Name: name, ValueName: value})
	}
	return result
}
func orderEvidenceVariant(raw json.RawMessage, id string) map[string]json.RawMessage {
	if !orderNumber(id) {
		return nil
	}
	obj := orderEvidenceObject(raw)
	if obj == nil {
		return nil
	}
	// json.Number avoids binary floating point for large official IDs.
	value := orderEvidenceString(obj["id"], 30)
	if value == "" {
		var n json.Number
		if json.Unmarshal(obj["id"], &n) == nil {
			value = n.String()
		}
	}
	if value != id {
		return nil
	}
	return obj
}
func verifiedOrderCachedVariation(raw json.RawMessage, id string) []OrderVariationAttribute {
	variant := orderEvidenceVariant(raw, id)
	// Only actual variant combinations, never infer from item-level attributes.
	return orderEvidenceAttributes(variant["attribute_combinations"], true)
}
func orderEvidenceSKU(obj map[string]json.RawMessage) string {
	if sku := orderEvidenceString(obj["seller_custom_field"], 300); sku != "" {
		return sku
	}
	var found string
	for _, raw := range orderEvidenceArray(obj["attributes"], 100) {
		a := orderEvidenceObject(raw)
		if orderEvidenceString(a["id"], 100) != "SELLER_SKU" {
			continue
		}
		sku := orderEvidenceString(a["value_name"], 300)
		if sku == "" || found != "" && found != sku {
			return ""
		}
		found = sku
	}
	return found
}
func projectOrderPurchaseProduct(raw, variantRaw json.RawMessage, variantID string) *OrderPurchaseProduct {
	obj := orderEvidenceObject(raw)
	if obj == nil {
		return nil
	}
	product := &OrderPurchaseProduct{
		Title: orderEvidenceString(obj["title"], 1000), FamilyName: orderEvidenceString(obj["family_name"], 1000),
		CategoryID: orderEvidenceString(obj["category_id"], 100), Description: orderEvidenceString(obj["description"], 20000),
		LastUpdated: orderEvidenceString(obj["last_updated"], 100),
		Attributes:  orderEvidenceAttributes(obj["attributes"], false),
	}
	if variantID != "" {
		product.SKU = orderEvidenceSKU(orderEvidenceVariant(variantRaw, variantID))
	} else {
		product.SKU = orderEvidenceSKU(obj)
	}
	if product.SKU == product.Title {
		product.SKU = ""
	}
	for _, rawPicture := range orderEvidenceArray(obj["pictures"], 60) {
		picture := orderEvidenceObject(rawPicture)
		link := orderEvidenceString(picture["secure_url"], 2048)
		if strictOrderImage(link) && len(product.Pictures) < 12 {
			product.Pictures = append(product.Pictures, link)
		}
	}
	return product
}
