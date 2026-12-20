-- Skip completed deliveries and unsent jobs when leasing pending receipt checks.
CREATE INDEX IF NOT EXISTS notification_pending_receipt_idx
    ON notification_deliveries (next_attempt_at NULLS FIRST, updated_at, id)
    WHERE dispatch_status = 'accepted' AND delivery_status = 'pending' AND provider_message_id IS NOT NULL;
