-- +goose NO TRANSACTION
-- +goose Up
-- Rare attacker factions may have fewer than one page of kills across the
-- entire history. Seek by faction and read matching IDs in cursor order.
CREATE INDEX CONCURRENTLY IF NOT EXISTS killmail_attackers_faction_id_killmail_idx
    ON killmail_attackers (faction_id, killmail_id DESC)
    WHERE faction_id IS NOT NULL;

-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_index
        WHERE indexrelid = 'killmail_attackers_faction_id_killmail_idx'::regclass
          AND indisvalid AND indisready
    ) THEN
        RAISE EXCEPTION 'killmail_attackers_faction_id_killmail_idx is invalid; remove the failed index before retrying';
    END IF;
END;
$$;
-- +goose StatementEnd

-- +goose Down
DROP INDEX CONCURRENTLY IF EXISTS killmail_attackers_faction_id_killmail_idx;
