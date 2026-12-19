package meli

// Display metadata only. These modes never grant publication, order, pricing
// or fulfillment permissions. publication_mode remains the existing C0 route.
const storeModeUnknown = "undetermined"

func operationModeForBusinessModel(model string) string {
	switch model {
	case "CBT CN International Drop Shipping":
		// The official enum does not independently identify FTI.
		return "ids_or_fti"
	case "CBT CN Fulfillment":
		// The official model is known; the Chinese semi-managed label
		// still requires real account evidence.
		return "cn_fulfillment"
	case "CBT CN Fulfillment Managed":
		return "fully_managed"
	case "CBT US International Drop Shipping":
		return "self_shipping"
	case "CBT Local Fulfillment":
		return "local_fulfillment"
	case "CBT US Fulfillment":
		return "us_fulfillment"
	case "CBT Local Cross Dock":
		return "cross_dock"
	default:
		return storeModeUnknown
	}
}

func listingModeForUserProduct(up string) string {
	switch up {
	case "enabled":
		return "up"
	case "disabled":
		return "legacy_candidate"
	default:
		return storeModeUnknown
	}
}

// Unknown or incomplete child evidence must not be promoted to a known
// account-wide type. Distinct, completely evidenced child types remain mixed.
func aggregateStoreModes(modes []string) string {
	if len(modes) == 0 {
		return storeModeUnknown
	}
	result := modes[0]
	for _, mode := range modes {
		if mode == storeModeUnknown {
			return storeModeUnknown
		}
		if mode != result {
			result = "mixed"
		}
	}
	return result
}

func applyStoreModes(store *Store) {
	store.OperationMode, store.ListingMode = storeModeUnknown, storeModeUnknown
	if store.Status != "connected" || store.MarketsStatus != "verified" || len(store.Marketplaces) == 0 {
		return
	}
	operation := make([]string, 0, len(store.Marketplaces))
	listing := make([]string, 0, len(store.Marketplaces))
	// The existing owner-scoped manual/automatic C0 probe verifies every
	// child against the authorized mapping; prefer it over the grant snapshot.
	if proof := store.PublicationEvidence; proof != nil {
		if len(proof.Sites) != len(store.Marketplaces) {
			return
		}
		for _, site := range proof.Sites {
			operation = append(operation, operationModeForBusinessModel(site.BusinessModel))
			listing = append(listing, listingModeForUserProduct(site.UserProduct))
		}
	} else {
		// Binding already reads the marketplace mapping. These optional
		// fields survive independently even when the subsequent C0 probe fails.
		for _, site := range store.Marketplaces {
			operation = append(operation, operationModeForBusinessModel(site.BusinessModel))
			listing = append(listing, listingModeForUserProduct(publicationCapability(site.UserProduct)))
		}
	}
	store.OperationMode = aggregateStoreModes(operation)
	store.ListingMode = aggregateStoreModes(listing)
}
