-- Sourcing can precede a purchase. Only meli_order_purchases owns effective cost.
CREATE TABLE IF NOT EXISTS app.order_manual_sourcing (
    store_id uuid NOT NULL,
    site_id text NOT NULL,
    logistic_type text NOT NULL,
    seller_id text NOT NULL,
    order_id text NOT NULL,
    supplier text NOT NULL CHECK (char_length(supplier) <= 120 AND supplier !~ '[[:cntrl:]]'),
    offer_url text NOT NULL CHECK (offer_url = '' OR offer_url ~ '^https://detail[.]1688[.]com/offer/[1-9][0-9]{0,29}[.]html$'),
    freight_cny numeric(14,2) CHECK (freight_cny >= 0 AND freight_cny < 'NaN'::numeric),
    dispatched boolean NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (store_id,site_id,logistic_type,seller_id,order_id),
    FOREIGN KEY (store_id,site_id,logistic_type,seller_id,order_id)
      REFERENCES app.meli_orders(store_id,site_id,logistic_type,seller_id,order_id) ON DELETE CASCADE
);
ALTER TABLE app.order_manual_sourcing ENABLE ROW LEVEL SECURITY;
REVOKE ALL ON app.order_manual_sourcing FROM PUBLIC;
