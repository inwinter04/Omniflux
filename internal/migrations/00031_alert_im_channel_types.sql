-- +goose Up
-- 放宽渠道类型约束以接入钉钉、飞书、企业微信和 Slack 机器人。
ALTER TABLE alert_channels
    DROP CONSTRAINT alert_channels_channel_type_check;
ALTER TABLE alert_channels
    ADD CONSTRAINT alert_channels_channel_type_check
    CHECK (channel_type IN ('email', 'webhook', 'dingtalk', 'feishu', 'wecom', 'slack'));

-- +goose Down
-- Down 恢复旧约束前必须删除已存在的新类型渠道,否则约束恢复会因存量数据失败。
DELETE FROM alert_channels
WHERE channel_type IN ('dingtalk', 'feishu', 'wecom', 'slack');
ALTER TABLE alert_channels
    DROP CONSTRAINT alert_channels_channel_type_check;
ALTER TABLE alert_channels
    ADD CONSTRAINT alert_channels_channel_type_check
    CHECK (channel_type IN ('email', 'webhook'));