-- +goose Up
CREATE INDEX IF NOT EXISTS budget_reservations_reserved_idx ON budget_reservations (created_at) WHERE state = 'reserved';

-- +goose Down
DROP INDEX IF EXISTS budget_reservations_reserved_idx;
