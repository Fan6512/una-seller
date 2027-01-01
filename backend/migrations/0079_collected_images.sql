-- Opt-in is permanent even when the operator removes the last slot.
ALTER TABLE app.own_products ADD COLUMN IF NOT EXISTS collected_images_managed boolean NOT NULL DEFAULT false;
