-- +goose Up
ALTER TABLE alert_rules
    ADD COLUMN cost_anomaly_enabled BOOLEAN NOT NULL DEFAULT false,
    ADD COLUMN cost_anomaly_multiplier NUMERIC(12,2) NOT NULL DEFAULT 3.0 CHECK (cost_anomaly_multiplier >= 1.1 AND cost_anomaly_multiplier <= 100),
    ADD COLUMN cost_anomaly_min_amount NUMERIC(20,8) NOT NULL DEFAULT 1 CHECK (cost_anomaly_min_amount >= 0),
    ADD COLUMN budget_forecast_enabled BOOLEAN NOT NULL DEFAULT true,
    ADD COLUMN budget_forecast_percent INT NOT NULL DEFAULT 100 CHECK (budget_forecast_percent >= 50 AND budget_forecast_percent <= 200);

-- +goose Down
ALTER TABLE alert_rules
    DROP COLUMN IF EXISTS budget_forecast_percent,
    DROP COLUMN IF EXISTS budget_forecast_enabled,
    DROP COLUMN IF EXISTS cost_anomaly_min_amount,
    DROP COLUMN IF EXISTS cost_anomaly_multiplier,
    DROP COLUMN IF EXISTS cost_anomaly_enabled;