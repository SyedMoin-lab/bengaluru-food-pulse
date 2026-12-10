-- +goose Up
-- LLM layer (phase 3).
--   llm_ledger.status gains 'released': a reservation given back because the
--   call failed before the provider billed anything (spend limit, transport
--   error, batch request errored/canceled). 'expired' stays for the sweeper.
--   llm_batch_pending: items waiting for the Claude tier through the Batch API.
--   llm_batches: submitted Message Batches and their counts.
ALTER TABLE llm_ledger DROP CONSTRAINT IF EXISTS llm_ledger_status_check;
ALTER TABLE llm_ledger ADD CONSTRAINT llm_ledger_status_check
    CHECK (status IN ('reserved','settled','expired','released'));

CREATE TABLE llm_batches (
    id                 text PRIMARY KEY,
    status             text NOT NULL DEFAULT 'in_progress'
                       CHECK (status IN ('in_progress','canceling','ended','applied','failed')),
    request_count      integer NOT NULL DEFAULT 0,
    succeeded          integer NOT NULL DEFAULT 0,
    errored            integer NOT NULL DEFAULT 0,
    canceled           integer NOT NULL DEFAULT 0,
    expired            integer NOT NULL DEFAULT 0,
    created_at         timestamptz NOT NULL DEFAULT now(),
    ended_at           timestamptz,
    applied_at         timestamptz,
    last_polled_at     timestamptz,
    error              text
);
CREATE INDEX llm_batches_open_idx ON llm_batches (created_at) WHERE status IN ('in_progress','canceling','ended');

CREATE TABLE llm_batch_pending (
    item_id      bigint NOT NULL REFERENCES items(id) ON DELETE CASCADE,
    version      integer NOT NULL,
    run_id       bigint REFERENCES crawl_runs(id) ON DELETE SET NULL,
    job_id       bigint,
    enqueued_at  timestamptz NOT NULL DEFAULT now(),
    batch_id     text REFERENCES llm_batches(id) ON DELETE SET NULL,
    custom_id    text,
    ledger_id    bigint,
    attempts     integer NOT NULL DEFAULT 0,
    PRIMARY KEY (item_id, version)
);
CREATE INDEX llm_batch_pending_unsent_idx ON llm_batch_pending (enqueued_at) WHERE batch_id IS NULL;
CREATE INDEX llm_batch_pending_batch_idx ON llm_batch_pending (batch_id) WHERE batch_id IS NOT NULL;

-- +goose Down
DROP TABLE IF EXISTS llm_batch_pending;
DROP TABLE IF EXISTS llm_batches;
UPDATE llm_ledger SET status = 'expired' WHERE status = 'released';
ALTER TABLE llm_ledger DROP CONSTRAINT IF EXISTS llm_ledger_status_check;
ALTER TABLE llm_ledger ADD CONSTRAINT llm_ledger_status_check
    CHECK (status IN ('reserved','settled','expired'));
