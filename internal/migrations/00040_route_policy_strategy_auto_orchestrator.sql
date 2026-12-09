-- +goose Up
ALTER TABLE route_policies DROP CONSTRAINT IF EXISTS route_policies_strategy_check;
ALTER TABLE route_policies
    ADD CONSTRAINT route_policies_strategy_check CHECK (
        strategy IN (
            'balanced', 'cost_first', 'quality_first',
            'latency_first', 'reliability_first',
            'weighted', 'round_robin', 'strict_failover', 'custom',
            'auto_orchestrator'
        )
    );

-- +goose Down
UPDATE route_policies SET strategy = 'balanced' WHERE strategy NOT IN (
    'balanced', 'cost_first', 'quality_first',
    'latency_first', 'reliability_first',
    'weighted', 'round_robin', 'strict_failover', 'custom'
);
ALTER TABLE route_policies DROP CONSTRAINT IF EXISTS route_policies_strategy_check;
ALTER TABLE route_policies ADD CONSTRAINT route_policies_strategy_check CHECK (
    strategy IN (
        'balanced', 'cost_first', 'quality_first',
        'latency_first', 'reliability_first',
        'weighted', 'round_robin', 'strict_failover', 'custom'
    )
);
