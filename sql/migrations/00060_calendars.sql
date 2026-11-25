-- +goose Up
-- Business calendars: which weekdays are weekends, and the holidays a team
-- enters. Schedules name a calendar to run on business days only.
-- weekend_days holds ISO weekdays (1 = Monday ... 7 = Sunday); at least one
-- day of the week must be a business day. holidays_through is the last date
-- the team says the holiday list is complete for; NULL means not entered.
CREATE TABLE calendars (
    id               uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
    namespace_id     uuid        NOT NULL REFERENCES namespaces (id) ON DELETE RESTRICT,
    name             text        NOT NULL CHECK (name ~ '^[a-z][a-z0-9-]{0,62}$'),
    weekend_days     smallint[]  NOT NULL DEFAULT '{6,7}'
                     CHECK (weekend_days <@ '{1,2,3,4,5,6,7}'::smallint[]
                            AND NOT '{1,2,3,4,5,6,7}'::smallint[] <@ weekend_days),
    holidays_through date,
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now(),
    UNIQUE (namespace_id, name),
    UNIQUE (namespace_id, id)
);

CREATE TABLE calendar_holidays (
    namespace_id uuid NOT NULL,
    calendar_id  uuid NOT NULL,
    date         date NOT NULL,
    name         text NOT NULL CHECK (length(name) BETWEEN 1 AND 100),
    PRIMARY KEY (calendar_id, date),
    FOREIGN KEY (namespace_id, calendar_id) REFERENCES calendars (namespace_id, id) ON DELETE CASCADE
);

-- +goose Down
DROP TABLE calendar_holidays;
DROP TABLE calendars;
