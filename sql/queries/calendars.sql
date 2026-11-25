-- name: InsertCalendar :one
INSERT INTO calendars (namespace_id, name, weekend_days)
VALUES (@namespace_id, @name, @weekend_days)
RETURNING *;

-- name: GetCalendarByName :one
SELECT * FROM calendars
WHERE namespace_id = @namespace_id AND name = @name;

-- name: ListCalendars :many
SELECT * FROM calendars
WHERE namespace_id = @namespace_id AND name > @after_name::text
ORDER BY name
LIMIT @row_limit;

-- name: UpdateCalendarWeekend :one
UPDATE calendars SET weekend_days = @weekend_days, updated_at = now()
WHERE namespace_id = @namespace_id AND id = @id
RETURNING *;

-- name: SetCalendarHolidaysThrough :one
UPDATE calendars SET holidays_through = @holidays_through, updated_at = now()
WHERE namespace_id = @namespace_id AND id = @id
RETURNING *;

-- name: DeleteCalendar :execrows
DELETE FROM calendars
WHERE namespace_id = @namespace_id AND id = @id;

-- name: ListCalendarHolidays :many
SELECT * FROM calendar_holidays
WHERE namespace_id = @namespace_id AND calendar_id = @calendar_id
  AND date BETWEEN @from_date AND @to_date
ORDER BY date;

-- name: DeleteCalendarHolidaysInRange :exec
DELETE FROM calendar_holidays
WHERE namespace_id = @namespace_id AND calendar_id = @calendar_id
  AND date BETWEEN @from_date AND @to_date;

-- name: InsertCalendarHoliday :exec
INSERT INTO calendar_holidays (namespace_id, calendar_id, date, name)
VALUES (@namespace_id, @calendar_id, @date, @name);

-- name: LockCalendar :one
-- Locks a calendar row for the rest of the transaction, so changes to its
-- holidays never interleave and a concurrent delete is seen. NO KEY UPDATE
-- is enough (the key never changes) and, unlike UPDATE, doesn't block the
-- KEY SHARE lock a deploy's foreign key check takes, so deploys naming the
-- calendar don't wait for a holiday update to finish.
SELECT * FROM calendars
WHERE namespace_id = @namespace_id AND id = @id
FOR NO KEY UPDATE;

-- name: GetCalendarByID :one
SELECT * FROM calendars
WHERE namespace_id = @namespace_id AND id = @id;

-- name: ShareCalendarByName :one
-- A deploy naming the calendar holds this until it commits: it waits for a
-- weekend or holiday change in progress (which holds NO KEY UPDATE), so the
-- deploy's first sync reads the changed calendar; that change's bump can't
-- see a row the deploy hasn't committed. A delete in progress makes it see
-- no calendar.
SELECT * FROM calendars
WHERE namespace_id = @namespace_id AND name = @name
FOR SHARE;
