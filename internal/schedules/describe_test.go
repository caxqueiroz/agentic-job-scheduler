package schedules

import "testing"

func TestCronText(t *testing.T) {
	tests := []struct{ in, want string }{
		{"* * * * *", "Every minute"},
		{"*/5 * * * *", "Every 5 minutes"},
		{"0 * * * *", "Every hour"},
		{"30 * * * *", "Every hour at minute 30"},
		{"0 */2 * * *", "Every 2 hours"},
		{"0 9 * * *", "Every day at 09:00"},
		{"30 6,18 * * *", "Every day at 06:30 and 18:30"},
		{"0 9 * * MON-FRI", "Weekdays at 09:00"},
		{"0 9 * * 1-5", "Weekdays at 09:00"},
		{"0 10 * * SAT,SUN", "Weekends at 10:00"},
		{"0 9 * * 1", "Every Monday at 09:00"},
		{"0 9 * * 1,3", "Every Monday and Wednesday at 09:00"},
		{"0 0 * * 7", "Every Sunday at 00:00"},
		{"0 0 * * 0", "Every Sunday at 00:00"},
		{"0 9 1 * *", "Every month on the 1st at 09:00"},
		{"0 9 1,15 * *", "Every month on the 1st and 15th at 09:00"},
		{"0 0 1 1 *", "Every year on January 1 at 00:00"},
		{"0 9 * 1-3 *", "Every day from January to March at 09:00"},
		{"*/15 9-17 * * MON-FRI", "Every 15 minutes from 09:00 to 17:59 on weekdays"},
		{"5 4 * * *", "Every day at 04:05"},
		{"0 9 1 * MON", "At 09:00 on the 1st when it is a Monday"},
		// Odd shapes use the generic sentence, never the raw expression.
		{"7 3,15 1-7 * *", "At minute 7 past hours 3 and 15, on days 1–7 of the month"},
		{"*/10 * 1 * *", "Every 10 minutes on the 1st of the month"},
		{"0 9 * 1,6 *", "Every day in January and June at 09:00"},
		{"0 9 15 6 1", "At 09:00 on the 15th when it is a Monday, in June"},
		{"0,30 * * * *", "Every hour at minutes 0 and 30"},
		{"0-30/10 * * * *", "Every hour at minutes 0, 10, 20 and 30"},
		{"0 9-17 * * MON-FRI", "Every hour from 09:00 to 17:00 on weekdays"},
		{"0 9 * * 5-7", "Every Friday, Saturday and Sunday at 09:00"},
		{"0 9 * * 1-4", "Every Monday to Thursday at 09:00"},
		{"0 9 * * 0,1", "Every Monday and Sunday at 09:00"},
		{"*/10 8-18 * * *", "Every 10 minutes from 08:00 to 18:59"},
		{"0,30 */2 * * *", "Every 2 hours at minutes 0 and 30"},
		{"0 9 * * mon-fri", "Weekdays at 09:00"},
		{"0 0 1 Jan *", "Every year on January 1 at 00:00"},
		{"0 9 * * 5-7 ", "Every Friday, Saturday and Sunday at 09:00"},
		{"0 9 1,15 1,6 *", "At minute 0 past hour 9, on days 1 and 15 of the month, in January and June"},
		{"not a cron", "On a custom schedule"},
		{"1-5 0-23/6 * * *", "At minutes 1–5 past hours 0, 6, 12 and 18"},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			if got := CronText(tt.in); got != tt.want {
				t.Errorf("CronText(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}
