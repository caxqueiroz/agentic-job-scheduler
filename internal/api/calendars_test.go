package api_test

import (
	"context"
	"slices"
	"testing"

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
