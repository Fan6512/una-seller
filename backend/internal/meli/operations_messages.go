package meli

import "context"

// A count describes observed pending work, never a provider-wide unread
// count. Nil means there is not sufficient evidence for a numeric display.
type OperationsMessageMetric struct {
	Pending        *int `json:"pending"`
	ObservedScopes int  `json:"observed_scopes"`
	Uncertain      int  `json:"uncertain,omitempty"`
}

type OperationsMessages struct {
	ScopeCount int                     `json:"scope_count"`
	Questions  OperationsMessageMetric `json:"questions"`
	Messages   OperationsMessageMetric `json:"messages"`
	Claims     OperationsMessageMetric `json:"claims"`
}

func observedMessageMetric(pending, observed, scopes, uncertain int) OperationsMessageMetric {
	out := OperationsMessageMetric{ObservedScopes: observed, Uncertain: uncertain}
	// A positive number can describe known pending work. Do not turn missing
	// scope observations or unclassified claim states into an all-clear zero.
	if pending > 0 || (scopes > 0 && observed == scopes && uncertain == 0) {
		out.Pending = &pending
	}
	return out
}

// Reuse the verified customer projections and exact conversation grouping.
// Counts are independent of the 30-row activity/todo display limit. An open
// claim alone does not prove new buyer activity or mandatory seller action;
// only a stored mandatory deadline is affirmative action evidence. No new
// claim-message or read/ack state is inferred.
func (s *Service) operationsMessages(ctx context.Context, owner, store, site string, summary OperationsSummary) (OperationsMessages, error) {
	var out OperationsMessages
	if !salesScopeAvailable(summary, store, site) {
		return out, nil
	}
	var qPending, qObserved, mPending, mObserved, cPending, cObserved, cUncertain int
	err := s.db.QueryRow(ctx, `WITH markets AS (
		SELECT DISTINCT c.id,c.owner_user_id,c.seller_id AS parent_id,
		  m.value->>'site_id' AS site,m.value->>'user_id' AS child
		FROM app.meli_store_connections c CROSS JOIN LATERAL jsonb_array_elements(c.marketplaces) m(value)
		WHERE c.owner_user_id=$1::uuid AND c.status='connected' AND c.marketplaces_status='verified'
		  AND ($2='' OR c.id::text=$2) AND ($3='' OR m.value->>'site_id'=$3)
		  AND m.value->>'site_id' ~ '^[A-Z]{3,8}$' AND m.value->>'site_id'<>'CBT'
		  AND m.value->>'user_id' ~ '^[1-9][0-9]{0,29}$'
	), observed AS (
		SELECT m.id,m.site,m.child,'question' AS kind,n.status='UNANSWERED' AS pending,false AS uncertain
		FROM markets m JOIN app.meli_customer_notifications n ON n.store_id=m.id
		  AND n.owner_user_id=m.owner_user_id AND n.parent_seller_id=m.parent_id
		  AND n.site_id=m.site AND n.seller_id=m.child
		WHERE n.topic='marketplace_questions' AND n.status IN ('UNANSWERED','ANSWERED','CLOSED_UNANSWERED')
		UNION ALL
		SELECT m.id,m.site,m.child,'message',`+operationsMessagePendingSQL+`,false
		FROM markets m JOIN (`+operationsMessageConversationsSQL+`) n ON n.store_id=m.id
		  AND n.owner_user_id=m.owner_user_id AND n.parent_seller_id=m.parent_id
		  AND n.site_id=m.site AND n.seller_id=m.child
		UNION ALL
		SELECT m.id,m.site,m.child,'claim',n.status='opened' AND n.due_at IS NOT NULL,
		  n.status<>'closed' AND (n.status<>'opened' OR n.due_at IS NULL)
		FROM markets m JOIN app.meli_claim_notifications n ON n.store_id=m.id
		  AND n.owner_user_id=m.owner_user_id AND n.parent_seller_id=m.parent_id
		  AND n.site_id=m.site AND n.seller_id=m.child
	)
	SELECT (SELECT count(*) FROM markets),
	  count(*) FILTER (WHERE kind='question' AND pending),
	  count(DISTINCT (id,site,child)) FILTER (WHERE kind='question'),
	  count(*) FILTER (WHERE kind='message' AND pending),
	  count(DISTINCT (id,site,child)) FILTER (WHERE kind='message'),
	  count(*) FILTER (WHERE kind='claim' AND pending),
	  count(DISTINCT (id,site,child)) FILTER (WHERE kind='claim'),
	  count(*) FILTER (WHERE kind='claim' AND uncertain)
	FROM observed`, owner, store, site).Scan(&out.ScopeCount, &qPending, &qObserved,
		&mPending, &mObserved, &cPending, &cObserved, &cUncertain)
	if err != nil {
		return out, err
	}
	out.Questions = observedMessageMetric(qPending, qObserved, out.ScopeCount, 0)
	out.Messages = observedMessageMetric(mPending, mObserved, out.ScopeCount, 0)
	out.Claims = observedMessageMetric(cPending, cObserved, out.ScopeCount, cUncertain)
	return out, nil
}
