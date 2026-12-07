package meli

import (
	"encoding/json"
	"net/url"
	"slices"
	"strings"
)

// Only source URL and local row/slot coordinate cross the asset handoff.
// No official Picture ID is inherited. Empty URL is unresolved, not ready.
type importImageSlot struct {
	Variant  int // -1 product gallery
	Position int // first image is main, following images additional
	URL      string
}

type importPicture struct {
	ID        string `json:"id"`
	SecureURL string `json:"secure_url"`
	URL       string `json:"url"`
}

func importPictureURL(p importPicture) string {
	for _, raw := range []string{p.SecureURL, p.URL} {
		u, err := url.Parse(raw)
		if err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil &&
			u.Port() == "" && u.Fragment == "" && len(raw) <= 4096 {
			// This is syntax validation ONLY. #197 must verify remote host,
			// DNS/IP, redirects and actual bytes before downloading.
			return raw
		}
	}
	return ""
}

func decodeImportPictures(raw json.RawMessage) ([]importPicture, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var pictures []importPicture
	if err := json.Unmarshal(raw, &pictures); err != nil {
		return nil, ErrImportConversionReview
	}
	return pictures, nil
}

func planImportImages(source ImportSource, chosen ImportSourceAlias, ids []string) ([]importImageSlot, []importConversionIssue, error) {
	slots, review := []importImageSlot{}, []importConversionIssue{}
	add := func(variant, limit int, pictures []importPicture) error {
		if len(pictures) > limit {
			return ErrImportConversionReview
		}
		if len(pictures) == 0 {
			review = append(review, importConversionIssue{Code: "images_missing", Field: "pictures", Variant: variant})
		}
		for i, picture := range pictures {
			u := importPictureURL(picture)
			slots = append(slots, importImageSlot{Variant: variant, Position: i, URL: u})
			if u == "" {
				review = append(review, importConversionIssue{Code: "image_url_missing", Field: "pictures", Variant: variant})
			}
		}
		return nil
	}
	if source.Key.Model == "legacy" {
		gallery, err := decodeImportPictures(source.Legacy.Pictures)
		if err != nil {
			return nil, nil, err
		}
		// Parent order is authoritative. An alias can supply a URL for the
		// exact same ID, but cannot substitute an unrelated picture.
		alias, err := decodeImportPictures(chosen.Item.Pictures)
		if err != nil {
			return nil, nil, err
		}
		if len(gallery) == 0 {
			gallery = alias
		}
		byID := map[string]importPicture{}
		for i, picture := range gallery {
			if picture.ID != "" {
				if _, exists := byID[picture.ID]; exists {
					return nil, nil, ErrImportConversionReview
				}
				if importPictureURL(picture) == "" {
					for _, a := range alias {
						if a.ID == picture.ID && importPictureURL(a) != "" {
							picture = a
							break
						}
					}
					gallery[i] = picture
				}
				byID[picture.ID] = picture
			}
		}
		if err := add(-1, 60, gallery); err != nil {
			return nil, nil, err
		}
		var rows []struct {
			ID         json.Number `json:"id"`
			PictureIDs []string    `json:"picture_ids"`
		}
		if err := json.Unmarshal(source.Legacy.Variations, &rows); err != nil {
			return nil, nil, ErrImportConversionReview
		}
		for _, row := range rows {
			index := slices.Index(ids, row.ID.String())
			if index < 0 {
				return nil, nil, ErrImportConversionReview
			}
			pictures := []importPicture{}
			seen := map[string]bool{}
			for _, id := range row.PictureIDs {
				if strings.TrimSpace(id) == "" || seen[id] {
					return nil, nil, ErrImportConversionReview
				}
				seen[id] = true
				pictures = append(pictures, byID[id])
			}
			if err := add(index, 30, pictures); err != nil {
				return nil, nil, err
			}
		}
	} else {
		var gallery []importPicture
		for _, variant := range source.Variants {
			index := slices.Index(ids, variant.UP.ID)
			if index < 0 {
				return nil, nil, ErrImportConversionReview
			}
			pictures, err := decodeImportPictures(variant.UP.Pictures)
			if err != nil {
				return nil, nil, err
			}
			// Fill ID-only UP pictures from this SKU's verified parents or
			// aliases; never match pictures from another SKU by position.
			evidence := map[string]importPicture{}
			var fallback []importPicture
			for _, item := range variant.Parents {
				p, err := decodeImportPictures(item.Pictures)
				if err != nil {
					return nil, nil, err
				}
				if len(fallback) == 0 {
					fallback = p
				}
				for _, pic := range p {
					if pic.ID != "" && importPictureURL(pic) != "" {
						evidence[pic.ID] = pic
					}
				}
			}
			for _, alias := range variant.Aliases {
				p, err := decodeImportPictures(alias.Item.Pictures)
				if err != nil {
					return nil, nil, err
				}
				if len(fallback) == 0 {
					fallback = p
				}
				for _, pic := range p {
					if pic.ID != "" && importPictureURL(pic) != "" {
						evidence[pic.ID] = pic
					}
				}
			}
			if len(pictures) == 0 {
				pictures = fallback
			}
			for i, pic := range pictures {
				if importPictureURL(pic) == "" && pic.ID != "" {
					if replacement, ok := evidence[pic.ID]; ok {
						pictures[i] = replacement
					}
				}
			}
			if err := add(index, 30, pictures); err != nil {
				return nil, nil, err
			}
			if slices.ContainsFunc(variant.Aliases, func(a ImportSourceAlias) bool { return a.Item.ID == chosen.Item.ID }) {
				gallery = pictures
			}
		}
		if err := add(-1, 60, gallery); err != nil {
			return nil, nil, err
		}
	}
	slices.SortFunc(slots, func(a, b importImageSlot) int {
		if a.Variant != b.Variant {
			return a.Variant - b.Variant
		}
		return a.Position - b.Position
	})
	slices.SortFunc(review, func(a, b importConversionIssue) int {
		if a.Variant != b.Variant {
			return a.Variant - b.Variant
		}
		return strings.Compare(a.Code, b.Code)
	})
	return slots, review, nil
}
