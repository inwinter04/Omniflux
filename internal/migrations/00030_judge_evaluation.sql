-- +goose Up
-- +goose StatementBegin
ALTER TABLE prompt_evaluation_cases DROP CONSTRAINT prompt_evaluation_cases_match_type_check;
ALTER TABLE prompt_evaluation_cases
    ADD CONSTRAINT prompt_evaluation_cases_match_type_check
    CHECK (match_type IN ('exact','contains','regex','judge'));

ALTER TABLE prompt_runs
    ADD CONSTRAINT prompt_runs_score_check CHECK (score IS NULL OR (score >= 0 AND score <= 5)),
    ADD COLUMN judge_reason text,
    ADD COLUMN judge_error text,
    ADD COLUMN judge_run_id uuid REFERENCES prompt_runs(id);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE prompt_runs
    DROP CONSTRAINT IF EXISTS prompt_runs_score_check,
    DROP COLUMN IF EXISTS judge_reason,
    DROP COLUMN IF EXISTS judge_error,
    DROP COLUMN IF EXISTS judge_run_id;

ALTER TABLE prompt_evaluation_cases DROP CONSTRAINT IF EXISTS prompt_evaluation_cases_match_type_check;
ALTER TABLE prompt_evaluation_cases
    ADD CONSTRAINT prompt_evaluation_cases_match_type_check
    CHECK (match_type IN ('exact','contains','regex'));
-- +goose StatementEnd
