package notifications

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// Observe only the synthetic distinct-receipt workload on an independent
// connection, in one statement snapshot. Absence does not prove that an
// unresolved COMMIT could never become visible later.
func distinctACKReceiptSnapshot(ctx context.Context, p PostgresInbox, ids []string) ([]bool, error) {
	keys := make([]string, len(ids))
	for i, id := range ids {
		e, err := parse(strings.NewReader(eventBody(testOrder, "999", testChildA, id)), testApp)
		if err != nil {
			return nil, err
		}
		keys[i] = e.Key
	}
	conn, err := pgx.ConnectConfig(ctx, p.DB.Config().ConnConfig.Copy())
	if err != nil {
		return nil, err
	}
	defer conn.Close(ctx)
	rows, err := conn.Query(ctx, `SELECT EXISTS (
		SELECT 1 FROM app.meli_notification_inbox i
		WHERE i.owner_user_id=$1 AND i.store_id=$2 AND i.parent_seller_id=$3
		AND i.application_id=$4 AND i.notification_user_id=$5 AND i.topic=$6
		AND i.resource_id='999' AND i.source='webhook' AND i.event_key=k.key
	) FROM unnest($7::text[]) WITH ORDINALITY k(key,ordinal) ORDER BY k.ordinal`,
		testOwnerA, testStoreA, testParentA, testApp, testChildA, testOrder, keys)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[bool])
}

func TestDistinctACKReceiptSnapshot(t *testing.T) {
	ctx, p := testDatabase(t)
	seedStores(t, ctx, p)
	defer cleanStores(t, ctx, p)
	h := testReceiver(t, p)
	assertACK(t, h, 200, testOrder, "999", testChildA, "observed")
	assertACK(t, h, 200, testOrder, "999", testChildB, "other-store-only")
	assertACK(t, h, 200, testOrder, "998", testChildA, "other-resource-only")
	got, err := distinctACKReceiptSnapshot(ctx, p, []string{"other-store-only", "observed", "missing", "other-resource-only"})
	if err != nil || len(got) != 4 || got[0] || !got[1] || got[2] || got[3] {
		t.Fatalf("scoped ordered receipt snapshot=%v err=%v", got, err)
	}
}
