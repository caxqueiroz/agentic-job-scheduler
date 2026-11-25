package api_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/auth"
)

var (
	satSun = []ajsv1.Weekday{ajsv1.Weekday_WEEKDAY_SATURDAY, ajsv1.Weekday_WEEKDAY_SUNDAY}
	friSat = []ajsv1.Weekday{ajsv1.Weekday_WEEKDAY_FRIDAY, ajsv1.Weekday_WEEKDAY_SATURDAY}
)

func createCalendar(t *testing.T, c clients, name string, weekend ...ajsv1.Weekday) *ajsv1.Calendar {
	t.Helper()
	resp, err := c.calendars.CreateCalendar(context.Background(), connect.NewRequest(&ajsv1.CreateCalendarRequest{Name: name, WeekendDays: weekend}))
	if err != nil {
		t.Fatalf("create calendar %s: %v", name, err)
	}
	return resp.Msg.GetCalendar()
}

func getCalendar(c clients, name string, year int32) (*ajsv1.Calendar, error) {
	resp, err := c.calendars.GetCalendar(context.Background(), connect.NewRequest(&ajsv1.GetCalendarRequest{Name: name, Year: year}))
	if err != nil {
		return nil, err
	}
	return resp.Msg.GetCalendar(), nil
}

func TestCreateCalendar(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	admin := h.clients(h.token("team-a", auth.ScopeAdmin))

	cal := createCalendar(t, admin, "br")
	if cal.GetName() != "br" || !slices.Equal(cal.GetWeekendDays(), satSun) || cal.GetHolidaysThrough() != "" {
		t.Fatalf("created %v, want br with Sat+Sun and no holidays_through", cal)
	}
	if cal.GetCreatedAt() == nil || cal.GetUpdatedAt() == nil {
		t.Fatalf("timestamps missing: %v", cal)
	}

	tests := []struct {
		name    string
		req     *ajsv1.CreateCalendarRequest
		wantErr connect.Code
	}{
		{name: "duplicate", req: &ajsv1.CreateCalendarRequest{Name: "br"}, wantErr: connect.CodeAlreadyExists},
		{name: "upper case", req: &ajsv1.CreateCalendarRequest{Name: "BR"}, wantErr: connect.CodeInvalidArgument},
		{name: "starts with digit", req: &ajsv1.CreateCalendarRequest{Name: "1br"}, wantErr: connect.CodeInvalidArgument},
		{name: "empty", req: &ajsv1.CreateCalendarRequest{}, wantErr: connect.CodeInvalidArgument},
		{name: "all weekend", req: &ajsv1.CreateCalendarRequest{Name: "all", WeekendDays: []ajsv1.Weekday{1, 2, 3, 4, 5, 6, 7}}, wantErr: connect.CodeInvalidArgument},
		{name: "unspecified weekday", req: &ajsv1.CreateCalendarRequest{Name: "x", WeekendDays: []ajsv1.Weekday{ajsv1.Weekday_WEEKDAY_UNSPECIFIED}}, wantErr: connect.CodeInvalidArgument},
		{name: "unknown weekday", req: &ajsv1.CreateCalendarRequest{Name: "y", WeekendDays: []ajsv1.Weekday{8}}, wantErr: connect.CodeInvalidArgument},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := admin.calendars.CreateCalendar(ctx, connect.NewRequest(tt.req))
			wantCode(t, err, tt.wantErr)
		})
	}

	t.Run("weekend sorted and deduplicated", func(t *testing.T) {
		cal := createCalendar(t, admin, "gulf", ajsv1.Weekday_WEEKDAY_SATURDAY, ajsv1.Weekday_WEEKDAY_FRIDAY, ajsv1.Weekday_WEEKDAY_SATURDAY)
		if !slices.Equal(cal.GetWeekendDays(), friSat) {
			t.Fatalf("weekend = %v, want %v", cal.GetWeekendDays(), friSat)
		}
	})
}

func TestCalendarNamespaces(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	a := h.clients(h.token("team-a", auth.ScopeAdmin))
	b := h.clients(h.token("team-b", auth.ScopeAdmin))

	createCalendar(t, a, "br")
	createCalendar(t, a, "only-a")
	createCalendar(t, b, "br")

	if _, err := b.calendars.UpdateCalendar(ctx, connect.NewRequest(&ajsv1.UpdateCalendarRequest{Name: "br", WeekendDays: friSat})); err != nil {
		t.Fatalf("update b: %v", err)
	}
	got, err := getCalendar(a, "br", 0)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.GetWeekendDays(), satSun) {
		t.Fatalf("team-a br weekend = %v, changed by team-b", got.GetWeekendDays())
	}
	_, err = getCalendar(b, "only-a", 0)
	wantCode(t, err, connect.CodeNotFound)
	_, err = b.calendars.DeleteCalendar(ctx, connect.NewRequest(&ajsv1.DeleteCalendarRequest{Name: "only-a"}))
	wantCode(t, err, connect.CodeNotFound)

	list, err := b.calendars.ListCalendars(ctx, connect.NewRequest(&ajsv1.ListCalendarsRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if n := len(list.Msg.GetCalendars()); n != 1 {
		t.Fatalf("team-b lists %d calendars, want 1", n)
	}
}

func TestListCalendars(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	admin := h.clients(h.token("team-a", auth.ScopeAdmin))
	reader := h.clients(h.token("team-a", auth.ScopeRead))
	for _, n := range []string{"c-three", "a-one", "b-two"} {
		createCalendar(t, admin, n)
	}

	first, err := reader.calendars.ListCalendars(ctx, connect.NewRequest(&ajsv1.ListCalendarsRequest{PageSize: 2}))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, c := range first.Msg.GetCalendars() {
		names = append(names, c.GetName())
	}
	if !slices.Equal(names, []string{"a-one", "b-two"}) || first.Msg.GetNextPageToken() == "" {
		t.Fatalf("first page = %v, next %q", names, first.Msg.GetNextPageToken())
	}
	second, err := reader.calendars.ListCalendars(ctx, connect.NewRequest(&ajsv1.ListCalendarsRequest{PageSize: 2, PageToken: first.Msg.GetNextPageToken()}))
	if err != nil {
		t.Fatal(err)
	}
	if len(second.Msg.GetCalendars()) != 1 || second.Msg.GetCalendars()[0].GetName() != "c-three" || second.Msg.GetNextPageToken() != "" {
		t.Fatalf("second page = %v", second.Msg)
	}
}

func TestUpdateAndDeleteCalendar(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	admin := h.clients(h.token("team-a", auth.ScopeAdmin))
	created := createCalendar(t, admin, "br")

	resp, err := admin.calendars.UpdateCalendar(ctx, connect.NewRequest(&ajsv1.UpdateCalendarRequest{Name: "br", WeekendDays: friSat}))
	if err != nil {
		t.Fatal(err)
	}
	upd := resp.Msg.GetCalendar()
	if !slices.Equal(upd.GetWeekendDays(), friSat) {
		t.Fatalf("weekend = %v", upd.GetWeekendDays())
	}
	if !upd.GetUpdatedAt().AsTime().After(created.GetUpdatedAt().AsTime()) {
		t.Fatalf("updated_at %v not after %v", upd.GetUpdatedAt().AsTime(), created.GetUpdatedAt().AsTime())
	}
	_, err = admin.calendars.UpdateCalendar(ctx, connect.NewRequest(&ajsv1.UpdateCalendarRequest{Name: "br", WeekendDays: []ajsv1.Weekday{1, 2, 3, 4, 5, 6, 7}}))
	wantCode(t, err, connect.CodeInvalidArgument)
	_, err = admin.calendars.UpdateCalendar(ctx, connect.NewRequest(&ajsv1.UpdateCalendarRequest{Name: "missing"}))
	wantCode(t, err, connect.CodeNotFound)

	if _, err := admin.calendars.DeleteCalendar(ctx, connect.NewRequest(&ajsv1.DeleteCalendarRequest{Name: "br"})); err != nil {
		t.Fatal(err)
	}
	_, err = getCalendar(admin, "br", 0)
	wantCode(t, err, connect.CodeNotFound)
	_, err = admin.calendars.DeleteCalendar(ctx, connect.NewRequest(&ajsv1.DeleteCalendarRequest{Name: "br"}))
	wantCode(t, err, connect.CodeNotFound)
}

func setHolidays(c clients, req *ajsv1.SetHolidaysRequest) (*ajsv1.Calendar, error) {
	resp, err := c.calendars.SetHolidays(context.Background(), connect.NewRequest(req))
	if err != nil {
		return nil, err
	}
	return resp.Msg.GetCalendar(), nil
}

func holidayDates(c *ajsv1.Calendar) []string {
	var out []string
	for _, h := range c.GetHolidays() {
		out = append(out, h.GetDate()+" "+h.GetName())
	}
	return out
}

func year2026() *ajsv1.SetHolidaysRequest {
	return &ajsv1.SetHolidaysRequest{
		Name: "br", From: "2026-01-01", To: "2026-12-31", HolidaysThrough: "2026-12-31",
		Holidays: []*ajsv1.Holiday{
			{Date: "2026-12-25", Name: "Synthetic Winter Day"},
			{Date: "2026-01-01", Name: "Synthetic New Year"},
		},
	}
}

func TestSetHolidays(t *testing.T) {
	h := newHarness(t)
	admin := h.clients(h.token("team-a", auth.ScopeAdmin))
	createCalendar(t, admin, "br")

	got, err := setHolidays(admin, year2026())
	if err != nil {
		t.Fatal(err)
	}
	want2026 := []string{"2026-01-01 Synthetic New Year", "2026-12-25 Synthetic Winter Day"}
	if !slices.Equal(holidayDates(got), want2026) || got.GetHolidaysThrough() != "2026-12-31" {
		t.Fatalf("after 2026: %v through %q", holidayDates(got), got.GetHolidaysThrough())
	}

	if _, err := setHolidays(admin, &ajsv1.SetHolidaysRequest{
		Name: "br", From: "2027-01-01", To: "2027-12-31", HolidaysThrough: "2027-12-31",
		Holidays: []*ajsv1.Holiday{{Date: "2027-01-01", Name: "Synthetic New Year"}},
	}); err != nil {
		t.Fatal(err)
	}
	only2026, err := getCalendar(admin, "br", 2026)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(holidayDates(only2026), want2026) || only2026.GetHolidaysThrough() != "2027-12-31" {
		t.Fatalf("year 2026: %v through %q", holidayDates(only2026), only2026.GetHolidaysThrough())
	}
	only2027, err := getCalendar(admin, "br", 2027)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(holidayDates(only2027), []string{"2027-01-01 Synthetic New Year"}) {
		t.Fatalf("year 2027: %v", holidayDates(only2027))
	}

	// The yearly update run twice gives the same calendar.
	if _, err := setHolidays(admin, year2026()); err != nil {
		t.Fatal(err)
	}
	all, err := getCalendar(admin, "br", 0)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(all.GetHolidays()); n != 3 {
		t.Fatalf("after re-running 2026: %d holidays, want 3: %v", n, holidayDates(all))
	}
}

func TestSetHolidaysReplacesRange(t *testing.T) {
	h := newHarness(t)
	admin := h.clients(h.token("team-a", auth.ScopeAdmin))
	createCalendar(t, admin, "br")
	req := func(date string) *ajsv1.SetHolidaysRequest {
		return &ajsv1.SetHolidaysRequest{Name: "br", From: "2026-01-01", To: "2026-12-31", HolidaysThrough: "2026-12-31",
			Holidays: []*ajsv1.Holiday{{Date: date, Name: "Synthetic Day"}}}
	}
	if _, err := setHolidays(admin, req("2026-05-01")); err != nil {
		t.Fatal(err)
	}
	got, err := setHolidays(admin, req("2026-06-01"))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(holidayDates(got), []string{"2026-06-01 Synthetic Day"}) {
		t.Fatalf("holidays = %v, want only June", holidayDates(got))
	}
}

func TestSetHolidaysInvalid(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	admin := h.clients(h.token("team-a", auth.ScopeAdmin))
	createCalendar(t, admin, "br")
	before, err := setHolidays(admin, year2026())
	if err != nil {
		t.Fatal(err)
	}

	many := make([]*ajsv1.Holiday, 401)
	for i := range many {
		many[i] = &ajsv1.Holiday{Date: time.Date(2026, 1, 1+i, 0, 0, 0, 0, time.UTC).Format(time.DateOnly), Name: "Synthetic Day"}
	}
	edit := func(f func(r *ajsv1.SetHolidaysRequest)) *ajsv1.SetHolidaysRequest {
		r := year2026()
		f(r)
		return r
	}
	tests := []struct {
		name string
		req  *ajsv1.SetHolidaysRequest
	}{
		{"date outside range", edit(func(r *ajsv1.SetHolidaysRequest) { r.Holidays[0].Date = "2027-01-04" })},
		{"from after to", edit(func(r *ajsv1.SetHolidaysRequest) { r.From, r.To = "2026-12-31", "2026-01-01" })},
		{"duplicate date", edit(func(r *ajsv1.SetHolidaysRequest) { r.Holidays[1].Date = r.Holidays[0].Date })},
		{"bad date", edit(func(r *ajsv1.SetHolidaysRequest) { r.Holidays[0].Date = "2026-13-01" })},
		{"bad from", edit(func(r *ajsv1.SetHolidaysRequest) { r.From = "2026/01/01" })},
		{"missing through", edit(func(r *ajsv1.SetHolidaysRequest) { r.HolidaysThrough = "" })},
		{"empty name", edit(func(r *ajsv1.SetHolidaysRequest) { r.Holidays[0].Name = "" })},
		{"name with newline", edit(func(r *ajsv1.SetHolidaysRequest) { r.Holidays[0].Name = "Synthetic\nDay" })},
		{"name too long", edit(func(r *ajsv1.SetHolidaysRequest) { r.Holidays[0].Name = strings.Repeat("x", 101) })},
		{"too many", edit(func(r *ajsv1.SetHolidaysRequest) { r.To = "2027-12-31"; r.Holidays = many })},
		{"range too long", edit(func(r *ajsv1.SetHolidaysRequest) { r.From, r.To = "2000-01-01", "2010-01-09" })},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := admin.calendars.SetHolidays(ctx, connect.NewRequest(tt.req))
			wantCode(t, err, connect.CodeInvalidArgument)
			after, err := getCalendar(admin, "br", 0)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(holidayDates(after), holidayDates(before)) || after.GetHolidaysThrough() != before.GetHolidaysThrough() {
				t.Fatalf("calendar changed: %v", holidayDates(after))
			}
		})
	}
	_, err = setHolidays(admin, edit(func(r *ajsv1.SetHolidaysRequest) { r.Name = "missing" }))
	wantCode(t, err, connect.CodeNotFound)
}

func TestSetHolidaysOnWeekend(t *testing.T) {
	h := newHarness(t)
	admin := h.clients(h.token("team-a", auth.ScopeAdmin))
	createCalendar(t, admin, "br")
	got, err := setHolidays(admin, &ajsv1.SetHolidaysRequest{Name: "br", From: "2026-02-01", To: "2026-02-28", HolidaysThrough: "2026-12-31",
		Holidays: []*ajsv1.Holiday{{Date: "2026-02-07", Name: "Synthetic Saturday Holiday"}}})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(holidayDates(got), []string{"2026-02-07 Synthetic Saturday Holiday"}) {
		t.Fatalf("holidays = %v", holidayDates(got))
	}
}

// Concurrent replacements of the same range all succeed, one after another.
func TestSetHolidaysConcurrent(t *testing.T) {
	h := newHarness(t)
	admin := h.clients(h.token("team-a", auth.ScopeAdmin))
	createCalendar(t, admin, "br")
	const n = 10
	errs := make(chan error, n)
	for range n {
		go func() {
			_, err := setHolidays(admin, year2026())
			errs <- err
		}()
	}
	for range n {
		if err := <-errs; err != nil {
			t.Errorf("concurrent SetHolidays: %v", err)
		}
	}
	got, err := getCalendar(admin, "br", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.GetHolidays()) != 2 {
		t.Fatalf("holidays = %v", holidayDates(got))
	}
}

// A calendar deleted while its holidays are being set answers not_found.
func TestSetHolidaysRacingDelete(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	admin := h.clients(h.token("team-a", auth.ScopeAdmin))
	for i := range 10 {
		name := fmt.Sprintf("br-%d", i)
		createCalendar(t, admin, name)
		req := year2026()
		req.Name = name
		done := make(chan error, 1)
		go func() {
			_, err := admin.calendars.DeleteCalendar(ctx, connect.NewRequest(&ajsv1.DeleteCalendarRequest{Name: name}))
			done <- err
		}()
		_, err := setHolidays(admin, req)
		if err != nil && connect.CodeOf(err) != connect.CodeNotFound {
			t.Fatalf("SetHolidays racing a delete: %v (code %v), want success or not_found", err, connect.CodeOf(err))
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
}
