package cli

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/calendar"
)

// parseHolidays reads a holiday file: a JSON array of {"date", "name"} when
// the file name ends in .json, else CSV with the fields date,name and an
// optional header row. Spreadsheet exports load as they are: a UTF-8 byte
// order mark, CRLF line ends, blank lines and empty trailing columns are
// fine. Dates are checked
// here so a bad line is reported by its number.
func parseHolidays(file string, data []byte) ([]*ajsv1.Holiday, error) {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	if strings.EqualFold(filepath.Ext(file), ".json") {
		return parseHolidaysJSON(data)
	}
	return parseHolidaysCSV(data)
}

func parseHolidaysJSON(data []byte) ([]*ajsv1.Holiday, error) {
	var entries []struct {
		Date string `json:"date"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal(data, &entries); err != nil {
		return nil, fmt.Errorf("want a JSON array of {\"date\": \"YYYY-MM-DD\", \"name\": \"...\"}: %w", err)
	}
	out := make([]*ajsv1.Holiday, 0, len(entries))
	for i, e := range entries {
		if _, err := calendar.ParseDate(e.Date); err != nil {
			return nil, fmt.Errorf("entry %d: %w", i+1, err)
		}
		out = append(out, &ajsv1.Holiday{Date: e.Date, Name: e.Name})
	}
	return out, nil
}

func parseHolidaysCSV(data []byte) ([]*ajsv1.Holiday, error) {
	r := csv.NewReader(bytes.NewReader(data))
	r.FieldsPerRecord = -1
	r.TrimLeadingSpace = true
	var out []*ajsv1.Holiday
	for first := true; ; first = false {
		rec, err := r.Read()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			// A csv.ParseError already names its line.
			return nil, err
		}
		line, _ := r.FieldPos(0)
		for len(rec) > 2 && rec[len(rec)-1] == "" {
			rec = rec[:len(rec)-1]
		}
		if len(rec) != 2 {
			return nil, fmt.Errorf("line %d: expected 2 fields (date,name), got %d", line, len(rec))
		}
		if first && strings.EqualFold(rec[0], "date") && strings.EqualFold(rec[1], "name") {
			continue
		}
		if _, err := calendar.ParseDate(rec[0]); err != nil {
			return nil, fmt.Errorf("line %d: %w", line, err)
		}
		out = append(out, &ajsv1.Holiday{Date: rec[0], Name: rec[1]})
	}
}
