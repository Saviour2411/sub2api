-- 仅增加 8K 档位，保留迁移 172 的视频豁免和 NOT VALID，避免扫描历史用量。
LOCK TABLE usage_logs IN ACCESS EXCLUSIVE MODE NOWAIT;

ALTER TABLE usage_logs
    DROP CONSTRAINT IF EXISTS usage_logs_image_billing_size_check,
    ADD CONSTRAINT usage_logs_image_billing_size_check
    CHECK (
        image_count <= 0
        OR billing_mode = 'video'
        OR COALESCE(video_count, 0) > 0
        OR (
            image_size IS NOT NULL
            AND image_size IN ('1K', '2K', '4K', '8K', 'mixed')
        )
    ) NOT VALID;
