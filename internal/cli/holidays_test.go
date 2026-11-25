package cli

import (
	"strings"
	"testing"
)

func TestParseHolidays(t *testing.T) {
	tests := []struct {
		name    string
		file    string
		data    string
		want    []string
		wantErr string
	}{
		{name: "plain", file: "h.csv", data: "2026-01-01,Synthetic New Year\n2026-12-25,Synthetic Winter Day\n",
			want: []string{"2026-01-01=Synthetic New Year", "2026-12-25=Synthetic Winter Day"}},
		{name: "header", file: "h.csv", data: "date,name\n2026-01-01,Synthetic New Year\n",
			want: []string{"2026-01-01=Synthetic New Year"}},
		{name: "bom and crlf", file: "h.csv", data: "\ufeffdate,name\r\n2026-01-01,Synthetic New Year\r\n",
			want: []string{"2026-01-01=Synthetic New Year"}},
		{name: "blank lines, no trailing newline", file: "h.csv", data: "\n2026-01-01,Synthetic New Year\n\n2026-12-25,Synthetic Winter Day",
			want: []string{"2026-01-01=Synthetic New Year", "2026-12-25=Synthetic Winter Day"}},
		{name: "quoted name", file: "h.csv", data: "2026-12-26,\"Synthetic Day, observed\"\n",
			want: []string{"2026-12-26=Synthetic Day, observed"}},
		{name: "spaces after comma", file: "h.csv", data: "2026-01-01, Synthetic New Year\n",
			want: []string{"2026-01-01=Synthetic New Year"}},
		{name: "json", file: "h.json", data: `[{"date":"2026-01-01","name":"Synthetic New Year"}]`,
			want: []string{"2026-01-01=Synthetic New Year"}},
		{name: "trailing empty column", file: "h.csv", data: "date,name,\r\n2026-01-01,Synthetic New Year,\r\n2026-12-25,Synthetic Winter Day,,\r\n",
			want: []string{"2026-01-01=Synthetic New Year", "2026-12-25=Synthetic Winter Day"}},
		{name: "empty file", file: "h.csv", data: "", want: nil},
		{name: "third column with text", file: "h.csv", data: "2026-01-01,Synthetic New Year,extra\n",
			wantErr: "line 1: expected 2 fields (date,name), got 3"},
		{name: "bad date", file: "h.csv", data: "date,name\n2026-01-01,Synthetic New Year\n2026-02-30,Synthetic Day\n",
			wantErr: `line 3: invalid date "2026-02-30"`},
		{name: "wrong field count", file: "h.csv", data: "2026-01-01,Synthetic New Year\n2026-01-02\n",
			wantErr: "line 2: expected 2 fields"},
		{name: "bad json", file: "h.json", data: `{"date":"2026-01-01"}`, wantErr: "JSON array"},
		{name: "json bad date", file: "h.json", data: `[{"date":"2026-1-1","name":"x"}]`, wantErr: `entry 1: invalid date "2026-1-1"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseHolidays(tt.file, []byte(tt.data))
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want it to contain %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var flat []string
			for _, h := range got {
				flat = append(flat, h.GetDate()+"="+h.GetName())
			}
			if strings.Join(flat, "|") != strings.Join(tt.want, "|") {
				t.Fatalf("got %v, want %v", flat, tt.want)
			}
		})
	}
}

// A malformed CSV line is reported with its line number once.
func TestParseHolidaysCSVErrorNamesLineOnce(t *testing.T) {
	_, err := parseHolidays("h.csv", []byte("2026-01-01,Synthetic New Year\n2026-01-02,Synthetic \"Day\n"))
	if err == nil {
		t.Fatal("want an error")
	}
	if n := strings.Count(err.Error(), "line 2"); n != 1 {
		t.Fatalf("err = %q: names line 2 %d times, want once", err, n)
	}
}
