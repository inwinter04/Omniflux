-- +goose Up
-- +goose StatementBegin
ALTER TABLE usage_records DROP CONSTRAINT IF EXISTS usage_records_protocol_check;
ALTER TABLE usage_records ADD CONSTRAINT usage_records_protocol_check CHECK (protocol IN (
    'openai_chat', 'openai_responses', 'anthropic_messages', 'gemini_native', 'openai_embeddings',
    'openai_rerank', 'openai_speech', 'openai_transcriptions', 'openai_images',
    'openai_files', 'openai_batches'
));
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE usage_records DROP CONSTRAINT IF EXISTS usage_records_protocol_check;
ALTER TABLE usage_records ADD CONSTRAINT usage_records_protocol_check CHECK (protocol IN (
    'openai_chat', 'openai_responses', 'anthropic_messages', 'gemini_native', 'openai_embeddings'
));
-- +goose StatementEnd
