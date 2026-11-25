-- +goose Up
-- A schedule may name a calendar: with cron it runs only on business days;
-- with business_day_n/at it runs on the Nth business day of each month at
-- a time of day, and cron is empty. The foreign key keeps a calendar from
-- being deleted while a current schedule names it; a tombstone clears
-- calendar_id. horizon_until is the end of the run times last applied to
-- Temporal; the reconciler re-applies the row before it runs out.
ALTER TABLE job_schedules
    DROP CONSTRAINT job_schedules_cron_check,
    ADD CONSTRAINT job_schedules_cron_check CHECK (length(cron) <= 200),
    ADD COLUMN calendar_id uuid,
    ADD COLUMN business_day_n smallint CHECK (business_day_n BETWEEN -23 AND 23 AND business_day_n <> 0),
    ADD COLUMN business_day_at text CHECK (business_day_at ~ '^([01][0-9]|2[0-3]):[0-5][0-9]$'),
    ADD COLUMN horizon_until timestamptz,
    ADD CONSTRAINT job_schedules_rule_check CHECK ((cron <> '') <> (business_day_n IS NOT NULL)),
    ADD CONSTRAINT job_schedules_business_day_check CHECK ((business_day_n IS NULL) = (business_day_at IS NULL)),
    ADD CONSTRAINT job_schedules_calendar_fkey
        FOREIGN KEY (namespace_id, calendar_id) REFERENCES calendars (namespace_id, id) ON DELETE RESTRICT;

CREATE INDEX job_schedules_calendar_idx ON job_schedules (namespace_id, calendar_id) WHERE calendar_id IS NOT NULL;

-- +goose Down
DROP INDEX job_schedules_calendar_idx;
ALTER TABLE job_schedules
    DROP CONSTRAINT job_schedules_calendar_fkey,
    DROP CONSTRAINT job_schedules_business_day_check,
    DROP CONSTRAINT job_schedules_rule_check,
    DROP COLUMN horizon_until,
    DROP COLUMN business_day_at,
    DROP COLUMN business_day_n,
    DROP COLUMN calendar_id,
    DROP CONSTRAINT job_schedules_cron_check,
    ADD CONSTRAINT job_schedules_cron_check CHECK (length(cron) BETWEEN 1 AND 200);
