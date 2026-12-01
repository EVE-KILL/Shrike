-- +goose NO TRANSACTION
-- +goose Up
-- Seek directly to a corporation's losses in one ship group, including when
-- paging backwards from a killmail ID or when fewer than a page exist.
CREATE INDEX CONCURRENTLY IF NOT EXISTS killmails_victim_corp_ship_group_id_idx
    ON killmails (victim_corporation_id, victim_ship_group_id, killmail_id DESC)
    WHERE victim_corporation_id IS NOT NULL AND victim_ship_group_id IS NOT NULL;

-- A cancelled concurrent build can leave an invalid index with the same name.
-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_index
        WHERE indexrelid = 'killmails_victim_corp_ship_group_id_idx'::regclass
          AND indisvalid AND indisready
    ) THEN
        RAISE EXCEPTION 'killmails_victim_corp_ship_group_id_idx is invalid; remove the failed index before retrying';
    END IF;
END;
$$;
-- +goose StatementEnd

-- +goose Down
DROP INDEX CONCURRENTLY IF EXISTS killmails_victim_corp_ship_group_id_idx;
